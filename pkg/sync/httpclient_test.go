package sync

import (
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParseRetryAfter(t *testing.T) {
	tests := []struct {
		name string
		val  string
		want time.Duration
	}{
		{name: "empty defaults to 1s", val: "", want: time.Second},
		{name: "zero defaults to 1s", val: "0", want: time.Second},
		{name: "negative defaults to 1s", val: "-10", want: time.Second},
		{name: "invalid defaults to 1s", val: "not-a-number", want: time.Second},
		{name: "valid small seconds", val: "5", want: 5 * time.Second},
		{name: "valid with spaces", val: " 15 ", want: 15 * time.Second},
		{name: "exact cap 60s", val: "60", want: maxRetryAfter},
		{name: "above cap clamped to 60s", val: "3600", want: maxRetryAfter},
		{name: "duration overflow int64 clamped to 60s", val: "9999999999999", want: maxRetryAfter},
		{name: "atoi range overflow clamped to 60s", val: "99999999999999999999999999", want: maxRetryAfter},
		{name: "negative range overflow defaults to 1s", val: "-99999999999999999999999999", want: time.Second},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseRetryAfter(tc.val); got != tc.want {
				t.Errorf("parseRetryAfter(%q) = %v, want %v", tc.val, got, tc.want)
			}
		})
	}

	// Future HTTP-date far in the future should be capped at maxRetryAfter.
	farFuture := time.Now().Add(2 * time.Hour).UTC().Format(http.TimeFormat)
	if got := parseRetryAfter(farFuture); got != maxRetryAfter {
		t.Errorf("parseRetryAfter(%q) = %v, want %v", farFuture, got, maxRetryAfter)
	}

	// Past HTTP-date should default to 1s.
	past := time.Now().Add(-10 * time.Minute).UTC().Format(http.TimeFormat)
	if got := parseRetryAfter(past); got != time.Second {
		t.Errorf("parseRetryAfter(%q) = %v, want %v", past, got, time.Second)
	}
}

type staticRoundTripper func(*http.Request) (*http.Response, error)

func (f staticRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestRateLimitedClient_RetryAfterHonorsContextCancellation(t *testing.T) {
	base := &http.Client{
		Transport: staticRoundTripper(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusTooManyRequests,
				Header:     http.Header{"Retry-After": []string{"86400"}},
				Body:       io.NopCloser(strings.NewReader("rate limited")),
			}, nil
		}),
	}
	rl := newRateLimitedClient(base, 0)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.com", nil)
	if err != nil {
		t.Fatal(err)
	}

	_, err = rl.Do(req)
	if err == nil {
		t.Fatal("expected context deadline exceeded error, got nil")
	}
}

func TestRateLimitedClient_ConcurrentSlotReservation(t *testing.T) {
	const (
		numCallers = 8
		reqsPerSec = 25.0 // 40ms minInterval
		minGap     = 40 * time.Millisecond
		latency    = 25 * time.Millisecond
		tolerance  = 8 * time.Millisecond
	)

	var (
		mu         sync.Mutex
		startTimes []time.Time
	)

	base := &http.Client{
		Transport: staticRoundTripper(func(r *http.Request) (*http.Response, error) {
			mu.Lock()
			startTimes = append(startTimes, time.Now())
			mu.Unlock()
			time.Sleep(latency)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{},
				Body:       io.NopCloser(strings.NewReader("ok")),
			}, nil
		}),
	}
	rl := newRateLimitedClient(base, reqsPerSec)

	startBarrier := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, numCallers)
	for range numCallers {
		wg.Go(func() {
			<-startBarrier
			req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://example.com", nil)
			if err != nil {
				errs <- err
				return
			}
			resp, err := rl.Do(req)
			if err != nil {
				errs <- err
				return
			}
			_ = resp.Body.Close()
		})
	}

	begin := time.Now()
	close(startBarrier)
	wg.Wait()
	elapsed := time.Since(begin)
	close(errs)

	for err := range errs {
		t.Fatalf("unexpected request error: %v", err)
	}

	if len(startTimes) != numCallers {
		t.Fatalf("expected %d recorded requests, got %d", numCallers, len(startTimes))
	}

	slices.SortFunc(startTimes, func(a, b time.Time) int {
		return a.Compare(b)
	})

	// Verify consecutive request dispatches are spaced by at least minInterval (no bursts).
	for i := 1; i < len(startTimes); i++ {
		gap := startTimes[i].Sub(startTimes[i-1])
		if gap < minGap-tolerance {
			t.Errorf("request %d dispatched only %v after request %d (minInterval=%v, tolerance=%v)", i, gap, i-1, minGap, tolerance)
		}
	}

	// Total elapsed time must enforce pacing across all callers, while overlapping network latency
	// (sequential would take >= numCallers*(minGap+latency) = 520ms; overlapped is ~((numCallers-1)*minGap + latency) = 305ms).
	minExpectedTotal := time.Duration(numCallers-1)*minGap - tolerance
	if elapsed < minExpectedTotal {
		t.Errorf("total elapsed %v is shorter than expected paced minimum %v", elapsed, minExpectedTotal)
	}
	sequentialFloor := time.Duration(numCallers-1) * (minGap + latency)
	if elapsed >= sequentialFloor {
		t.Errorf("expected concurrent callers to overlap network latency (elapsed=%v, sequentialFloor=%v)", elapsed, sequentialFloor)
	}
}

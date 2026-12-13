package sync

import (
	"context"
	"io"
	"net/http"
	"strings"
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

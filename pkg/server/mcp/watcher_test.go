package mcp

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func writeConceptFile(tb testing.TB, path, title, desc, body string) {
	tb.Helper()
	content := fmt.Sprintf("---\ntype: \"Metric\"\ntitle: %q\ndescription: %q\ntags: [\"finance\", \"kpi\"]\n---\n\n%s\n", title, desc, body)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		tb.Fatalf("write concept file %s: %v", path, err)
	}
}

func waitForCondition(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out after %v waiting for %s", timeout, desc)
}

func TestStartWatcher_CoalescedBurstReloads(t *testing.T) {
	dir := t.TempDir()
	writeConceptFile(t, filepath.Join(dir, "initial.md"), "Initial Concept", "Seed concept", "Initial body")

	srv, err := NewMCPServer(dir)
	if err != nil {
		t.Fatalf("NewMCPServer failed: %v", err)
	}
	srv.watchDebounce = 60 * time.Millisecond

	var reloadCount atomic.Int64
	srv.reloadHook = func() {
		reloadCount.Add(1)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := srv.StartWatcher(ctx); err != nil {
		t.Fatalf("StartWatcher failed: %v", err)
	}

	const burstCount = 20
	burstStart := time.Now()
	for i := 0; i < burstCount; i++ {
		name := fmt.Sprintf("burst_%02d.md", i)
		writeConceptFile(
			t,
			filepath.Join(dir, name),
			fmt.Sprintf("Burst Concept %02d", i),
			fmt.Sprintf("Burst description %02d", i),
			fmt.Sprintf("Final burst body content %02d", i),
		)
	}
	if elapsed := time.Since(burstStart); elapsed > 20*time.Millisecond {
		t.Logf("note: 20 file writes took %v", elapsed)
	}

	waitForCondition(t, 3*time.Second, "all 20 burst concepts to be served", func() bool {
		_, res, err := srv.handleListConcepts(context.Background(), nil, ListConceptsArgs{})
		return err == nil && len(res.Concepts) == burstCount+1
	})

	// Allow an extra debounce window to ensure no trailing spurious reloads occur.
	time.Sleep(2 * srv.watchDebounce)

	gotReloads := reloadCount.Load()
	if gotReloads < 1 || gotReloads > 2 {
		t.Fatalf("expected 1-2 coalesced reloads for %d rapid writes, got %d", burstCount, gotReloads)
	}

	for i := 0; i < burstCount; i++ {
		id := fmt.Sprintf("burst_%02d", i)
		_, got, err := srv.handleGetConcept(context.Background(), nil, GetConceptArgs{ID: id})
		if err != nil {
			t.Fatalf("handleGetConcept(%q) failed: %v", id, err)
		}
		wantBody := fmt.Sprintf("Final burst body content %02d", i)
		if !strings.Contains(got.Body, wantBody) {
			t.Errorf("concept %q body = %q, want substring %q", id, got.Body, wantBody)
		}
	}
}

func TestStartWatcher_MidReloadEditCapture(t *testing.T) {
	dir := t.TempDir()
	docPath := filepath.Join(dir, "doc.md")
	writeConceptFile(t, docPath, "Doc v0", "Initial doc", "version-0")

	srv, err := NewMCPServer(dir)
	if err != nil {
		t.Fatalf("NewMCPServer failed: %v", err)
	}
	srv.watchDebounce = 30 * time.Millisecond

	var reloadCount atomic.Int64
	srv.reloadHook = func() {
		n := reloadCount.Add(1)
		if n == 1 {
			// Reload #1 has already parsed version-1 and is about to store it.
			// Write version-2 now and wait longer than the debounce window so the
			// watcher enqueues a follow-up reload while reload #1 is still in progress.
			writeConceptFile(t, docPath, "Doc v2", "Updated doc", "version-2")
			time.Sleep(3 * srv.watchDebounce)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := srv.StartWatcher(ctx); err != nil {
		t.Fatalf("StartWatcher failed: %v", err)
	}

	// Trigger reload #1.
	writeConceptFile(t, docPath, "Doc v1", "First edit", "version-1")

	waitForCondition(t, 3*time.Second, "mid-reload edit version-2 to be published", func() bool {
		_, got, err := srv.handleGetConcept(context.Background(), nil, GetConceptArgs{ID: "doc"})
		return err == nil && strings.Contains(got.Body, "version-2")
	})

	if got := reloadCount.Load(); got < 2 {
		t.Errorf("expected at least 2 reloads (initial + follow-up), got %d", got)
	}
}

func TestStartWatcher_CleanShutdown(t *testing.T) {
	dir := t.TempDir()
	seedPath := filepath.Join(dir, "seed.md")
	writeConceptFile(t, seedPath, "Seed", "Seed desc", "seed-v0")

	srv, err := NewMCPServer(dir)
	if err != nil {
		t.Fatalf("NewMCPServer failed: %v", err)
	}
	// Use a long debounce window so the timer is still active when ctx is canceled.
	srv.watchDebounce = 500 * time.Millisecond

	runtime.GC()
	time.Sleep(20 * time.Millisecond)
	baselineGoroutines := runtime.NumGoroutine()

	ctx, cancel := context.WithCancel(context.Background())
	if err := srv.StartWatcher(ctx); err != nil {
		cancel()
		t.Fatalf("StartWatcher failed: %v", err)
	}

	// Trigger an event to arm the debounce timer before cancellation.
	writeConceptFile(t, seedPath, "Seed", "Seed desc", "seed-v1")
	time.Sleep(20 * time.Millisecond)

	cancel()

	waitForCondition(t, 2*time.Second, "watcher goroutines to exit cleanly", func() bool {
		return runtime.NumGoroutine() <= baselineGoroutines
	})
}

func TestReloadBundle_PreservesSnapshotOnError(t *testing.T) {
	dir := t.TempDir()
	writeConceptFile(t, filepath.Join(dir, "stable.md"), "Stable Concept", "Should survive reload errors", "stable-body")

	srv, err := NewMCPServer(dir)
	if err != nil {
		t.Fatalf("NewMCPServer failed: %v", err)
	}

	// Remove the bundle directory so parser.ParseBundle returns an error.
	if err := os.RemoveAll(dir); err != nil {
		t.Fatalf("RemoveAll failed: %v", err)
	}

	srv.reloadBundle()

	_, got, err := srv.handleGetConcept(context.Background(), nil, GetConceptArgs{ID: "stable"})
	if err != nil {
		t.Fatalf("expected last valid snapshot to remain active after failed reload, got error: %v", err)
	}
	if !strings.Contains(got.Body, "stable-body") {
		t.Errorf("unexpected concept body after failed reload: %q", got.Body)
	}
}

func createSyntheticBundle(tb testing.TB, count int) string {
	tb.Helper()
	dir := tb.TempDir()
	for i := 0; i < count; i++ {
		next := (i + 1) % count
		body := fmt.Sprintf(
			"# Concept %03d\n\nSynthetic concept %03d linking to [Concept %03d](concept_%03d.md) for revenue analytics and latency testing.",
			i, i, next, next,
		)
		writeConceptFile(
			tb,
			filepath.Join(dir, fmt.Sprintf("concept_%03d.md", i)),
			fmt.Sprintf("Concept %03d", i),
			fmt.Sprintf("Synthetic concept description %03d", i),
			body,
		)
	}
	return dir
}

func BenchmarkConcurrentReadDuringReload(b *testing.B) {
	dir := createSyntheticBundle(b, 200)
	srv, err := NewMCPServer(dir)
	if err != nil {
		b.Fatalf("NewMCPServer failed: %v", err)
	}

	runWithReloader := func(b *testing.B, readFn func() error) {
		b.Helper()
		stopCh := make(chan struct{})
		doneCh := make(chan struct{})
		startedCh := make(chan struct{}, 1)

		go func() {
			defer close(doneCh)
			first := true
			for {
				select {
				case <-stopCh:
					return
				default:
				}
				srv.reloadBundle()
				if first {
					first = false
					startedCh <- struct{}{}
				}
			}
		}()

		<-startedCh

		latencies := make([]time.Duration, 0, b.N)
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			start := time.Now()
			if err := readFn(); err != nil {
				b.Fatalf("read failed: %v", err)
			}
			latencies = append(latencies, time.Since(start))
		}
		b.StopTimer()

		close(stopCh)
		<-doneCh

		if len(latencies) > 0 {
			sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
			idx := int(float64(len(latencies)-1) * 0.99)
			p99 := latencies[idx]
			b.ReportMetric(float64(p99.Nanoseconds())/1e3, "p99-us")
		}
	}

	b.Run("handleSearchConcepts", func(b *testing.B) {
		ctx := context.Background()
		args := SearchConceptsArgs{Query: "revenue analytics"}
		runWithReloader(b, func() error {
			_, _, err := srv.handleSearchConcepts(ctx, nil, args)
			return err
		})
	})

	b.Run("handleGetBundleGraph", func(b *testing.B) {
		ctx := context.Background()
		args := GetBundleGraphArgs{}
		runWithReloader(b, func() error {
			_, _, err := srv.handleGetBundleGraph(ctx, nil, args)
			return err
		})
	})
}

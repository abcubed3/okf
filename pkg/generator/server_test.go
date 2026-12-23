package generator

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPreviewServer_HTTPServingAndRootRouting(t *testing.T) {
	samplePath := filepath.Join("..", "..", "testdata", "bundles", "sample")
	if _, err := os.Stat(samplePath); os.IsNotExist(err) {
		t.Skipf("sample bundle %q not found", samplePath)
	}

	outDir := t.TempDir()
	srv, err := NewPreviewServer(PreviewOptions{
		BundlePath: samplePath,
		OutputPath: outDir,
		Watch:      true,
		OutWriter:  io.Discard,
		LogWriter:  io.Discard,
	})
	if err != nil {
		t.Fatalf("NewPreviewServer() failed: %v", err)
	}
	defer srv.Close()

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. GET / serves viz.html with injected live-reload script
	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET / failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Errorf("GET / Content-Type = %q, want text/html", ct)
	}
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read / body: %v", err)
	}
	body := string(bodyBytes)
	if !strings.Contains(body, "GA4 Sample Merchandise Store Knowledge Catalog") {
		t.Errorf("expected / to contain bundle title")
	}
	if !strings.Contains(body, sseEventsPath) {
		t.Errorf("expected / in watch mode to contain live-reload script referencing %q", sseEventsPath)
	}

	// 2. Static viz.html on disk must NOT contain the live-reload script
	diskViz, err := os.ReadFile(filepath.Join(outDir, "viz.html"))
	if err != nil {
		t.Fatalf("read disk viz.html: %v", err)
	}
	if strings.Contains(string(diskViz), sseEventsPath) {
		t.Errorf("expected static viz.html on disk NOT to contain %q", sseEventsPath)
	}

	// 3. GET /concepts/tables/users.json returns 200 with full concept JSON
	cResp, err := http.Get(ts.URL + "/concepts/tables/users.json")
	if err != nil {
		t.Fatalf("GET /concepts/tables/users.json failed: %v", err)
	}
	defer cResp.Body.Close()
	if cResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /concepts/tables/users.json status = %d, want 200", cResp.StatusCode)
	}
	var concept ConceptJSON
	if err := json.NewDecoder(cResp.Body).Decode(&concept); err != nil {
		t.Fatalf("decode users.json: %v", err)
	}
	if concept.ID != "tables/users" {
		t.Errorf("concept.ID = %q, want %q", concept.ID, "tables/users")
	}
	if strings.TrimSpace(concept.Body) == "" {
		t.Errorf("expected non-empty concept body for tables/users")
	}

	// 4. Watch: false serves viz.html without live-reload script
	outDirNoWatch := t.TempDir()
	srvNoWatch, err := NewPreviewServer(PreviewOptions{
		BundlePath: samplePath,
		OutputPath: outDirNoWatch,
		Watch:      false,
		OutWriter:  io.Discard,
		LogWriter:  io.Discard,
	})
	if err != nil {
		t.Fatalf("NewPreviewServer(Watch:false) failed: %v", err)
	}
	defer srvNoWatch.Close()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	srvNoWatch.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / (no-watch) status = %d, want 200", rec.Code)
	}
	if strings.Contains(rec.Body.String(), sseEventsPath) {
		t.Errorf("expected / with Watch:false NOT to inject live-reload script")
	}
}

func TestPreviewServer_SecurityNoDirListingNoTraversal(t *testing.T) {
	baseDir := t.TempDir()
	bundleDir := filepath.Join(baseDir, "bundle")
	outDir := filepath.Join(baseDir, "out")
	outsideSecret := filepath.Join(baseDir, "secret.txt")

	if err := os.MkdirAll(filepath.Join(bundleDir, "tables"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundleDir, "tables", "users.md"), []byte("---\ntype: Table\ntitle: Users\n---\nHello users\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outsideSecret, []byte("TOP_SECRET_DATA"), 0o644); err != nil {
		t.Fatal(err)
	}

	srv, err := NewPreviewServer(PreviewOptions{
		BundlePath: bundleDir,
		OutputPath: outDir,
		Watch:      false,
		OutWriter:  io.Discard,
		LogWriter:  io.Discard,
	})
	if err != nil {
		t.Fatalf("NewPreviewServer() failed: %v", err)
	}
	defer srv.Close()

	// Create an escaping symlink inside outDir to verify os.Root containment
	if err := os.Symlink(outsideSecret, filepath.Join(outDir, "escaped.txt")); err != nil {
		t.Logf("symlink skipped: %v", err)
	}

	handler := srv.Handler()

	// Directory listing must be disabled
	for _, p := range []string{"/concepts/", "/concepts", "/concepts/tables/"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, p, nil)
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s status = %d, want 404 (directory listing must be disabled)", p, rec.Code)
		}
	}

	// Path traversal and escaping symlink must not serve outside files
	for _, p := range []string{"/../secret.txt", "/concepts/../../secret.txt", "/escaped.txt"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, p, nil)
		handler.ServeHTTP(rec, req)
		if rec.Code == http.StatusOK || strings.Contains(rec.Body.String(), "TOP_SECRET_DATA") {
			t.Errorf("GET %s leaked outside file (status=%d)", p, rec.Code)
		}
	}

	// Non-GET/HEAD method rejected
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST / status = %d, want 405", rec.Code)
	}
}

func TestPreviewServer_SSELiveReloadOnMarkdownEdit(t *testing.T) {
	bundleDir := t.TempDir()
	outDir := t.TempDir()

	tablesDir := filepath.Join(bundleDir, "tables")
	if err := os.MkdirAll(tablesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	conceptFile := filepath.Join(tablesDir, "users.md")
	initialMD := "---\ntype: Table\ntitle: Users\n---\nINITIAL_BODY_CONTENT\n"
	if err := os.WriteFile(conceptFile, []byte(initialMD), 0o644); err != nil {
		t.Fatal(err)
	}

	var outBuf, logBuf syncBuffer
	srv, err := NewPreviewServer(PreviewOptions{
		BundlePath:    bundleDir,
		OutputPath:    outDir,
		Host:          "127.0.0.1",
		Port:          0,
		Watch:         true,
		WatchDebounce: 30 * time.Millisecond,
		OpenBrowser:   false,
		OutWriter:     &outBuf,
		LogWriter:     &logBuf,
	})
	if err != nil {
		t.Fatalf("NewPreviewServer() failed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	serveDone := make(chan error, 1)
	go func() {
		serveDone <- srv.Serve(ctx)
	}()

	// Wait for the server to print its URL
	var baseURL string
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		outStr := outBuf.String()
		if idx := strings.Index(outStr, "http://127.0.0.1:"); idx != -1 {
			line := outStr[idx:]
			if before, _, ok := strings.Cut(line, "\n"); ok {
				baseURL = strings.TrimRight(strings.TrimSpace(before), "/")
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	if baseURL == "" {
		t.Fatalf("server did not print preview URL; output=%q log=%q", outBuf.String(), logBuf.String())
	}

	// Connect SSE client
	sseCtx, sseCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer sseCancel()
	sseReq, err := http.NewRequestWithContext(sseCtx, http.MethodGet, baseURL+sseEventsPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("SSE connect failed: %v", err)
	}
	defer sseResp.Body.Close()

	if sseResp.StatusCode != http.StatusOK {
		t.Fatalf("SSE status = %d, want 200", sseResp.StatusCode)
	}
	if ct := sseResp.Header.Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("SSE Content-Type = %q, want text/event-stream", ct)
	}

	reader := bufio.NewReader(sseResp.Body)
	firstLine, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("failed reading initial SSE comment: %v", err)
	}
	if !strings.HasPrefix(firstLine, ": connected") {
		t.Fatalf("expected ': connected' line, got %q", firstLine)
	}

	// Read reload event in a goroutine
	reloadReceived := make(chan bool, 1)
	go func() {
		for {
			line, readErr := reader.ReadString('\n')
			if readErr != nil {
				return
			}
			if strings.TrimSpace(line) == "event: reload" {
				reloadReceived <- true
				return
			}
		}
	}()

	// Modify the markdown file in the watched bundle
	updatedMD := "---\ntype: Table\ntitle: Users\n---\nUPDATED_LIVE_RELOAD_BODY\n"
	if err := os.WriteFile(conceptFile, []byte(updatedMD), 0o644); err != nil {
		t.Fatalf("failed to update markdown file: %v", err)
	}

	select {
	case <-reloadReceived:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for SSE reload event; out=%q log=%q", outBuf.String(), logBuf.String())
	}

	// Confirm the rebuilt concept JSON reflects the updated markdown
	cResp, err := http.Get(baseURL + "/concepts/tables/users.json")
	if err != nil {
		t.Fatalf("GET updated users.json failed: %v", err)
	}
	defer cResp.Body.Close()
	cBytes, err := io.ReadAll(cResp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(cBytes), "UPDATED_LIVE_RELOAD_BODY") {
		t.Errorf("expected rebuilt concept JSON to contain updated body, got: %s", string(cBytes))
	}

	// Shutdown cleanly even while SSE client is still open
	cancel()
	select {
	case err := <-serveDone:
		if err != nil {
			t.Fatalf("Serve() returned unexpected error on shutdown: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Serve() did not shut down cleanly within 3s")
	}
}

func TestPreviewServer_RebuildErrorDoesNotCrash(t *testing.T) {
	bundleDir := t.TempDir()
	outDir := t.TempDir()

	if err := os.WriteFile(filepath.Join(bundleDir, "index.md"), []byte("# Hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var logBuf syncBuffer
	srv, err := NewPreviewServer(PreviewOptions{
		BundlePath: bundleDir,
		OutputPath: outDir,
		Watch:      false,
		OutWriter:  io.Discard,
		LogWriter:  &logBuf,
	})
	if err != nil {
		t.Fatalf("NewPreviewServer() failed: %v", err)
	}
	defer srv.Close()

	// Remove bundleDir to force Generate to fail during rebuild
	if err := os.RemoveAll(bundleDir); err != nil {
		t.Fatal(err)
	}

	srv.rebuild()
	if !strings.Contains(logBuf.String(), "Rebuild failed:") {
		t.Errorf("expected rebuild error logged to stderr, got %q", logBuf.String())
	}
}

func TestPreviewServer_PortConflictReturnsClearError(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen failed: %v", err)
	}
	defer ln.Close()
	busyPort := ln.Addr().(*net.TCPAddr).Port

	bundleDir := t.TempDir()
	outDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(bundleDir, "index.md"), []byte("# Test\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	srv, err := NewPreviewServer(PreviewOptions{
		BundlePath: bundleDir,
		OutputPath: outDir,
		Host:       "127.0.0.1",
		Port:       busyPort,
		Watch:      false,
		OutWriter:  io.Discard,
		LogWriter:  io.Discard,
	})
	if err != nil {
		t.Fatalf("NewPreviewServer() failed: %v", err)
	}
	defer srv.Close()

	err = srv.Serve(context.Background())
	if err == nil {
		t.Fatal("expected error when port is already in use, got nil")
	}
	if !strings.Contains(err.Error(), "--port") {
		t.Errorf("expected helpful error mentioning --port, got: %v", err)
	}
}

func TestPreviewServer_OpenBrowserFailureIsNonFatal(t *testing.T) {
	bundleDir := t.TempDir()
	outDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(bundleDir, "index.md"), []byte("# Test\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var logBuf syncBuffer
	opened := make(chan string, 1)
	srv, err := NewPreviewServer(PreviewOptions{
		BundlePath:  bundleDir,
		OutputPath:  outDir,
		Host:        "127.0.0.1",
		Port:        0,
		Watch:       false,
		OpenBrowser: true,
		OutWriter:   io.Discard,
		LogWriter:   &logBuf,
		openBrowserFunc: func(u string) error {
			opened <- u
			return errors.New("no display available")
		},
	})
	if err != nil {
		t.Fatalf("NewPreviewServer() failed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- srv.Serve(ctx)
	}()

	select {
	case u := <-opened:
		if !strings.HasPrefix(u, "http://127.0.0.1:") {
			t.Errorf("unexpected preview URL passed to browser opener: %q", u)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for browser opener invocation")
	}

	// Wait briefly for log message
	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) && !strings.Contains(logBuf.String(), "no display available") {
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(logBuf.String(), "no display available") {
		t.Errorf("expected browser failure to be logged, got %q", logBuf.String())
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve() returned error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Serve() did not shut down within 3s")
	}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestInjectLiveReloadScript(t *testing.T) {
	html := []byte("<html><body><h1>Hi</h1></body></html>")
	got := string(injectLiveReloadScript(html))
	want := fmt.Sprintf("<html><body><h1>Hi</h1>%s\n</body></html>", liveReloadScriptTag)
	if got != want {
		t.Errorf("injectLiveReloadScript() =\n%s\nwant:\n%s", got, want)
	}
}

func TestPreviewServer_SSELiveReloadOnDirectoryOperations(t *testing.T) {
	parent := t.TempDir()
	bundleDir := filepath.Join(parent, "bundle")
	outsideDir := filepath.Join(parent, "outside")
	outDir := t.TempDir()

	if err := os.MkdirAll(filepath.Join(bundleDir, "tables"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(outsideDir, "metrics"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		filepath.Join(bundleDir, "tables", "users.md"),
		[]byte("---\ntype: Table\ntitle: Users\n---\nUSERS_BODY\n"),
		0o644,
	); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		filepath.Join(outsideDir, "metrics", "mrr.md"),
		[]byte("---\ntype: Metric\ntitle: MRR\n---\nMRR_BODY\n"),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	var outBuf, logBuf syncBuffer
	srv, err := NewPreviewServer(PreviewOptions{
		BundlePath:    bundleDir,
		OutputPath:    outDir,
		Host:          "127.0.0.1",
		Port:          0,
		Watch:         true,
		WatchDebounce: 30 * time.Millisecond,
		OpenBrowser:   false,
		OutWriter:     &outBuf,
		LogWriter:     &logBuf,
	})
	if err != nil {
		t.Fatalf("NewPreviewServer() failed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	serveDone := make(chan error, 1)
	go func() {
		serveDone <- srv.Serve(ctx)
	}()

	var baseURL string
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		outStr := outBuf.String()
		if idx := strings.Index(outStr, "http://127.0.0.1:"); idx != -1 {
			line := outStr[idx:]
			if before, _, ok := strings.Cut(line, "\n"); ok {
				baseURL = strings.TrimRight(strings.TrimSpace(before), "/")
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	if baseURL == "" {
		t.Fatalf("server did not print preview URL; output=%q log=%q", outBuf.String(), logBuf.String())
	}

	sseCtx, sseCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer sseCancel()
	sseReq, err := http.NewRequestWithContext(sseCtx, http.MethodGet, baseURL+sseEventsPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("SSE connect failed: %v", err)
	}
	defer sseResp.Body.Close()

	reader := bufio.NewReader(sseResp.Body)
	firstLine, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("failed reading initial SSE comment: %v", err)
	}
	if !strings.HasPrefix(firstLine, ": connected") {
		t.Fatalf("expected ': connected' line, got %q", firstLine)
	}

	reloadEvents := make(chan struct{}, 16)
	go func() {
		for {
			line, readErr := reader.ReadString('\n')
			if readErr != nil {
				return
			}
			if strings.TrimSpace(line) == "event: reload" {
				reloadEvents <- struct{}{}
			}
		}
	}()

	waitReload := func(step string) {
		t.Helper()
		select {
		case <-reloadEvents:
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for SSE reload event after %s; out=%q log=%q", step, outBuf.String(), logBuf.String())
		}
		// Drain any extra coalesced reload event briefly so the next step starts clean.
		for {
			select {
			case <-reloadEvents:
			default:
				return
			}
		}
	}

	getStatus := func(urlPath string) (int, string) {
		t.Helper()
		resp, reqErr := http.Get(baseURL + urlPath)
		if reqErr != nil {
			t.Fatalf("GET %s failed: %v", urlPath, reqErr)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}

	// 1. Directory rename in-place: tables -> entities.
	if err := os.Rename(filepath.Join(bundleDir, "tables"), filepath.Join(bundleDir, "entities")); err != nil {
		t.Fatalf("rename tables -> entities failed: %v", err)
	}
	waitReload("directory rename")
	if code, body := getStatus("/concepts/entities/users.json"); code != http.StatusOK || !strings.Contains(body, "USERS_BODY") {
		t.Fatalf("after rename: GET /concepts/entities/users.json = (%d, %q), want 200 with USERS_BODY", code, body)
	}
	if code, _ := getStatus("/concepts/tables/users.json"); code != http.StatusNotFound {
		t.Fatalf("after rename: GET /concepts/tables/users.json = %d, want 404", code)
	}

	// 2. Move-in of a populated directory: outside/metrics -> bundle/metrics.
	if err := os.Rename(filepath.Join(outsideDir, "metrics"), filepath.Join(bundleDir, "metrics")); err != nil {
		t.Fatalf("move-in metrics failed: %v", err)
	}
	waitReload("directory move-in")
	if code, body := getStatus("/concepts/metrics/mrr.json"); code != http.StatusOK || !strings.Contains(body, "MRR_BODY") {
		t.Fatalf("after move-in: GET /concepts/metrics/mrr.json = (%d, %q), want 200 with MRR_BODY", code, body)
	}

	// 3. Move-out of a watched directory: bundle/entities -> outside/entities.
	if err := os.Rename(filepath.Join(bundleDir, "entities"), filepath.Join(outsideDir, "entities")); err != nil {
		t.Fatalf("move-out entities failed: %v", err)
	}
	waitReload("directory move-out")
	if code, _ := getStatus("/concepts/entities/users.json"); code != http.StatusNotFound {
		t.Fatalf("after move-out: GET /concepts/entities/users.json = %d, want 404", code)
	}

	// 4. Hide a watched directory: bundle/metrics -> bundle/.metrics.
	if err := os.Rename(filepath.Join(bundleDir, "metrics"), filepath.Join(bundleDir, ".metrics")); err != nil {
		t.Fatalf("hide metrics failed: %v", err)
	}
	waitReload("directory hide")
	if code, _ := getStatus("/concepts/metrics/mrr.json"); code != http.StatusNotFound {
		t.Fatalf("after hide: GET /concepts/metrics/mrr.json = %d, want 404", code)
	}

	cancel()
	select {
	case err := <-serveDone:
		if err != nil {
			t.Fatalf("Serve() returned unexpected error on shutdown: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Serve() did not shut down cleanly within 3s")
	}
}

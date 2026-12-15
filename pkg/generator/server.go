package generator

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/abcubed3/okf/pkg/internal/links"
	"github.com/abcubed3/okf/pkg/parser"
	"github.com/fsnotify/fsnotify"
)

const (
	defaultPreviewHost     = "127.0.0.1"
	defaultPreviewPort     = 8080
	defaultWatchDebounce   = 150 * time.Millisecond
	sseEventsPath          = "/_okf/events"
	liveReloadScriptTag    = `<script>(function(){if(typeof EventSource==="undefined")return;var es=new EventSource("/_okf/events");es.addEventListener("reload",function(){window.location.reload();});})();</script>`
	defaultShutdownTimeout = 3 * time.Second
)

// PreviewOptions configures the local documentation preview server.
type PreviewOptions struct {
	// BundlePath is the directory containing the OKF Markdown bundle.
	BundlePath string
	// OutputPath is the directory where generated HTML and concept JSON files are written.
	OutputPath string
	// Host is the interface to bind to (defaults to "127.0.0.1").
	Host string
	// Port is the TCP port to listen on (0 selects an ephemeral port; defaults to 8080 when DefaultPort is used).
	Port int
	// Watch enables recursive fsnotify watching and SSE live reload.
	Watch bool
	// WatchDebounce controls how long file changes are debounced before rebuilding (defaults to 150ms).
	WatchDebounce time.Duration
	// OpenBrowser opens the preview URL in the system default browser after starting.
	OpenBrowser bool
	// ParseOptions controls bundle parsing and ignore rules (defaults to parser.DefaultParseOptions()).
	ParseOptions *parser.ParseOptions
	// OutWriter receives user-facing status output (defaults to os.Stdout).
	OutWriter io.Writer
	// LogWriter receives diagnostic and rebuild error messages (defaults to os.Stderr).
	LogWriter io.Writer
	// openBrowserFunc overrides browser launching in tests.
	openBrowserFunc func(url string) error
}

// PreviewServer compiles an OKF bundle and serves the generated documentation portal
// over HTTP with optional fsnotify file watching and SSE live reload.
type PreviewServer struct {
	opts       PreviewOptions
	parseOpts  parser.ParseOptions
	bundlePath string
	outputPath string
	outputRoot *os.Root

	rebuildMu sync.Mutex

	sseMu      sync.Mutex
	sseClients map[chan string]struct{}

	doneOnce sync.Once
	doneCh   chan struct{}

	watcherWg sync.WaitGroup
}

// NewPreviewServer validates options, runs an initial Generate pass, and returns a PreviewServer.
func NewPreviewServer(opts PreviewOptions) (*PreviewServer, error) {
	if strings.TrimSpace(opts.BundlePath) == "" {
		return nil, fmt.Errorf("bundle path is required")
	}
	if strings.TrimSpace(opts.OutputPath) == "" {
		return nil, fmt.Errorf("output path is required")
	}
	if opts.Host == "" {
		opts.Host = defaultPreviewHost
	}
	if opts.Port < 0 || opts.Port > 65535 {
		return nil, fmt.Errorf("invalid port %d: must be between 0 and 65535", opts.Port)
	}
	if opts.WatchDebounce <= 0 {
		opts.WatchDebounce = defaultWatchDebounce
	}
	if opts.OutWriter == nil {
		opts.OutWriter = os.Stdout
	}
	if opts.LogWriter == nil {
		opts.LogWriter = os.Stderr
	}
	if opts.openBrowserFunc == nil {
		opts.openBrowserFunc = openBrowser
	}

	absBundle, err := filepath.Abs(opts.BundlePath)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve bundle path: %w", err)
	}
	absOutput, err := filepath.Abs(opts.OutputPath)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve output path: %w", err)
	}

	parseOpts := parser.DefaultParseOptions()
	if opts.ParseOptions != nil {
		parseOpts = *opts.ParseOptions
	}

	// Run initial generation before opening the output root or starting HTTP.
	if err := GenerateWithOptions(absBundle, absOutput, parseOpts); err != nil {
		return nil, fmt.Errorf("documentation generation failed: %w", err)
	}

	root, err := os.OpenRoot(absOutput)
	if err != nil {
		return nil, fmt.Errorf("failed to open output directory root: %w", err)
	}

	return &PreviewServer{
		opts:       opts,
		parseOpts:  parseOpts,
		bundlePath: absBundle,
		outputPath: absOutput,
		outputRoot: root,
		sseClients: make(map[chan string]struct{}),
		doneCh:     make(chan struct{}),
	}, nil
}

// Close releases resources held by the PreviewServer (SSE clients and os.Root).
func (s *PreviewServer) Close() error {
	s.signalDone()
	s.watcherWg.Wait()
	if s.outputRoot != nil {
		return s.outputRoot.Close()
	}
	return nil
}

func (s *PreviewServer) signalDone() {
	s.doneOnce.Do(func() {
		close(s.doneCh)
	})
}

// Handler returns the HTTP handler serving viz.html at /, concept JSON and static assets
// from the output directory (without directory listings or path traversal), and SSE events at /_okf/events.
func (s *PreviewServer) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == sseEventsPath {
			s.handleSSE(w, r)
			return
		}

		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}

		cleanPath := path.Clean("/" + r.URL.Path)
		if cleanPath == "/" || cleanPath == "/viz.html" {
			s.serveVizHTML(w, r)
			return
		}

		s.serveStaticFile(w, r, strings.TrimPrefix(cleanPath, "/"))
	})
}

func (s *PreviewServer) serveVizHTML(w http.ResponseWriter, r *http.Request) {
	data, err := s.outputRoot.ReadFile("viz.html")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, "Failed to read viz.html", http.StatusInternalServerError)
		return
	}

	if s.opts.Watch {
		data = injectLiveReloadScript(data)
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

func (s *PreviewServer) serveStaticFile(w http.ResponseWriter, r *http.Request, relPath string) {
	if relPath == "" || relPath == "." || strings.Contains(relPath, "..") {
		http.NotFound(w, r)
		return
	}

	f, err := s.outputRoot.Open(relPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}

	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
}

func (s *PreviewServer) handleSSE(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	ch := s.subscribeSSE()
	defer s.unsubscribeSSE(ch)

	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.doneCh:
			return
		case msg, ok := <-ch:
			if !ok {
				return
			}
			_, _ = fmt.Fprintf(w, "event: reload\ndata: %s\n\n", msg)
			flusher.Flush()
		}
	}
}

func (s *PreviewServer) subscribeSSE() chan string {
	ch := make(chan string, 4)
	s.sseMu.Lock()
	s.sseClients[ch] = struct{}{}
	s.sseMu.Unlock()
	return ch
}

func (s *PreviewServer) unsubscribeSSE(ch chan string) {
	s.sseMu.Lock()
	delete(s.sseClients, ch)
	s.sseMu.Unlock()
}

func (s *PreviewServer) broadcastReload() {
	payload := strconv.FormatInt(time.Now().UnixMilli(), 10)
	s.sseMu.Lock()
	defer s.sseMu.Unlock()
	for ch := range s.sseClients {
		select {
		case ch <- payload:
		default:
		}
	}
}

func injectLiveReloadScript(htmlBytes []byte) []byte {
	closingBody := []byte("</body>")
	idx := bytes.LastIndex(htmlBytes, closingBody)
	if idx == -1 {
		out := make([]byte, 0, len(htmlBytes)+len(liveReloadScriptTag)+1)
		out = append(out, htmlBytes...)
		out = append(out, '\n')
		out = append(out, liveReloadScriptTag...)
		return out
	}
	out := make([]byte, 0, len(htmlBytes)+len(liveReloadScriptTag)+1)
	out = append(out, htmlBytes[:idx]...)
	out = append(out, liveReloadScriptTag...)
	out = append(out, '\n')
	out = append(out, htmlBytes[idx:]...)
	return out
}

// StartWatcher starts the recursive fsnotify watcher on the bundle directory.
// It skips hidden directories and the output directory (if nested inside the bundle).
func (s *PreviewServer) StartWatcher(ctx context.Context) error {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}

	if err := s.addWatchDirs(watcher, s.bundlePath); err != nil {
		_ = watcher.Close()
		return err
	}

	reloadCh := make(chan struct{}, 1)

	s.watcherWg.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.doneCh:
				return
			case _, ok := <-reloadCh:
				if !ok {
					return
				}
				if ctx.Err() != nil {
					return
				}
				s.rebuild()
			}
		}
	})

	s.watcherWg.Go(func() {
		var (
			timer   *time.Timer
			timerCh <-chan time.Time
		)
		defer func() {
			if timer != nil {
				timer.Stop()
			}
			_ = watcher.Close()
			close(reloadCh)
		}()

		for {
			select {
			case <-ctx.Done():
				return
			case <-s.doneCh:
				return
			case event, ok := <-watcher.Events:
				if !ok {
					return
				}
				if s.isInsideOutput(event.Name) {
					continue
				}
				// Dynamically watch newly created non-hidden subdirectories.
				if event.Has(fsnotify.Create) {
					if info, statErr := os.Stat(event.Name); statErr == nil && info.IsDir() {
						if !strings.HasPrefix(info.Name(), ".") {
							_ = s.addWatchDirs(watcher, event.Name)
						}
					}
				}
				if filepath.Ext(event.Name) == ".md" {
					if event.Has(fsnotify.Write) || event.Has(fsnotify.Create) || event.Has(fsnotify.Remove) || event.Has(fsnotify.Rename) {
						if timer == nil {
							timer = time.NewTimer(s.opts.WatchDebounce)
						} else {
							timer.Reset(s.opts.WatchDebounce)
						}
						timerCh = timer.C
					}
				}
			case <-timerCh:
				timerCh = nil
				select {
				case reloadCh <- struct{}{}:
				default:
				}
			case watchErr, ok := <-watcher.Errors:
				if !ok {
					return
				}
				fmt.Fprintf(s.opts.LogWriter, "Watcher error: %v\n", watchErr)
			}
		}
	})

	return nil
}

func (s *PreviewServer) addWatchDirs(watcher *fsnotify.Watcher, rootDir string) error {
	var ignoreMatcher *parser.IgnoreMatcher
	if bundleRoot, err := links.OpenBundleRoot(s.bundlePath); err == nil {
		defer func() { _ = bundleRoot.Close() }()
		if m, mErr := parser.NewIgnoreMatcher(bundleRoot, s.parseOpts); mErr == nil {
			ignoreMatcher = m
		}
	}

	return filepath.Walk(rootDir, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return nil
		}
		if p != s.bundlePath && (strings.HasPrefix(info.Name(), ".") || info.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if s.isInsideOutput(p) {
			return filepath.SkipDir
		}
		if ignoreMatcher != nil && p != s.bundlePath {
			if relPath, relErr := filepath.Rel(s.bundlePath, p); relErr == nil && relPath != "." {
				if ignoreMatcher.Match(relPath, true) {
					return filepath.SkipDir
				}
				_ = ignoreMatcher.LoadDir(relPath)
			}
		}
		return watcher.Add(p)
	})
}

func (s *PreviewServer) isInsideOutput(p string) bool {
	absP, err := filepath.Abs(p)
	if err != nil {
		return false
	}
	if absP == s.outputPath {
		return true
	}
	prefix := s.outputPath + string(filepath.Separator)
	return strings.HasPrefix(absP, prefix)
}

func (s *PreviewServer) rebuild() {
	s.rebuildMu.Lock()
	defer s.rebuildMu.Unlock()

	start := time.Now()
	if err := GenerateWithOptions(s.bundlePath, s.outputPath, s.parseOpts); err != nil {
		fmt.Fprintf(s.opts.LogWriter, "Rebuild failed: %v\n", err)
		return
	}
	fmt.Fprintf(s.opts.OutWriter, "Rebuilt documentation portal in %s\n", time.Since(start).Round(time.Millisecond))
	s.broadcastReload()
}

// Serve binds the HTTP listener, starts the optional file watcher, optionally opens
// the browser, and serves until ctx is cancelled or the HTTP server fails.
func (s *PreviewServer) Serve(ctx context.Context) error {
	addr := net.JoinHostPort(s.opts.Host, strconv.Itoa(s.opts.Port))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("failed to listen on %s: %w (try a different port with --port)", addr, err)
	}

	actualPort := s.opts.Port
	if tcpAddr, ok := ln.Addr().(*net.TCPAddr); ok {
		actualPort = tcpAddr.Port
	}
	previewURL := fmt.Sprintf("http://%s/", net.JoinHostPort(s.opts.Host, strconv.Itoa(actualPort)))

	if s.opts.Watch {
		if err := s.StartWatcher(ctx); err != nil {
			_ = ln.Close()
			return fmt.Errorf("failed to start file watcher: %w", err)
		}
	}

	httpServer := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	fmt.Fprintf(s.opts.OutWriter, "Serving OKF documentation at %s\n", previewURL)
	if s.opts.Watch {
		fmt.Fprintf(s.opts.OutWriter, "Watching %s for changes (live reload enabled). Press Ctrl+C to stop.\n", s.bundlePath)
	} else {
		fmt.Fprintf(s.opts.OutWriter, "Live reload disabled. Press Ctrl+C to stop.\n")
	}

	if s.opts.OpenBrowser {
		go func() {
			if err := s.opts.openBrowserFunc(previewURL); err != nil {
				fmt.Fprintf(s.opts.LogWriter, "Note: could not open browser automatically: %v\n", err)
			}
		}()
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- httpServer.Serve(ln)
	}()

	select {
	case <-ctx.Done():
		s.signalDone()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), defaultShutdownTimeout)
		defer cancel()
		_ = httpServer.Shutdown(shutdownCtx)
		_ = s.Close()
		return nil
	case err := <-errCh:
		s.signalDone()
		_ = s.Close()
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	return cmd.Start()
}

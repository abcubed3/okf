package cli

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func createCLITestBundle(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	idx := "---\nokf_version: \"0.3\"\ntitle: \"CLI Test\"\nid: \"acme/demo\"\n---\n# CLI Test\n"
	if err := os.WriteFile(filepath.Join(dir, "index.md"), []byte(idx), 0o644); err != nil {
		t.Fatal(err)
	}
	concept := "---\ntype: Concept\ntitle: \"Alpha\"\ndescription: \"Alpha desc\"\n---\n# Alpha\nSee [remote](hub://acme/core/tables/users).\n"
	if err := os.WriteFile(filepath.Join(dir, "alpha.md"), []byte(concept), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestHubCLICommands_RejectNonLoopbackHTTPBeforeDialing(t *testing.T) {
	var proxyHits atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer proxy.Close()

	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("http_proxy", proxy.URL)

	bundleDir := createCLITestBundle(t)
	token := "INERT_BEARER_TOKEN_MARKER"
	targetHost := "http://hub.example.invalid"

	cases := []struct {
		name string
		run  func() error
	}{
		{
			name: "publish",
			run: func() error {
				return RunPublish([]string{"--host", targetHost, "--api-key", token, "--id", "acme/demo", bundleDir})
			},
		},
		{
			name: "push",
			run: func() error {
				return RunPush([]string{"--host", targetHost, "--api-key", token, "--id", "acme/demo", bundleDir})
			},
		},
		{
			name: "pull",
			run: func() error {
				return RunPull([]string{"--host", targetHost, "--api-key", token, "hub://acme/demo"})
			},
		},
		{
			name: "search",
			run: func() error {
				return RunSearch([]string{"--host", targetHost, "--api-key", token, "demo"})
			},
		},
		{
			name: "lint",
			run: func() error {
				return RunLint([]string{"--host", targetHost, "--api-key", token, bundleDir})
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.run()
			if err == nil {
				t.Fatalf("%s: expected error for non-loopback http:// host, got nil", tc.name)
			}
			if !strings.Contains(err.Error(), "https://") {
				t.Errorf("%s: expected https:// validation error, got: %v", tc.name, err)
			}
			if strings.Contains(err.Error(), token) {
				t.Errorf("%s: error leaked API key: %v", tc.name, err)
			}
		})
	}

	if hits := proxyHits.Load(); hits != 0 {
		t.Fatalf("expected 0 requests captured by proxy, got %d", hits)
	}
}

func TestRunPush_LoopbackHTTPAndEnvHostResolution(t *testing.T) {
	var gotAuth string
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	// Verify OKF_HUB_HOST is honored when --host is omitted (via config.GetHost).
	t.Setenv("OKF_HUB_HOST", srv.URL)
	bundleDir := createCLITestBundle(t)

	if err := RunPush([]string{"--api-key", "push-token", "--id", "acme/demo", bundleDir}); err != nil {
		t.Fatalf("RunPush with OKF_HUB_HOST loopback server failed: %v", err)
	}
	if gotPath != "/api/bundles/push" {
		t.Errorf("expected path /api/bundles/push, got %q", gotPath)
	}
	if gotAuth != "Bearer push-token" {
		t.Errorf("expected Bearer push-token, got %q", gotAuth)
	}
}

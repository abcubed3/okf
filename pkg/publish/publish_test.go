package publish

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/abcubed3/okf/pkg/hubclient"
)

func createTestBundleDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	indexContent := "---\nokf_version: \"0.3\"\ntitle: \"Demo Bundle\"\nid: \"acme/demo\"\n---\n# Demo Bundle\n"
	if err := os.WriteFile(filepath.Join(dir, "index.md"), []byte(indexContent), 0o644); err != nil {
		t.Fatal(err)
	}
	conceptContent := "---\ntype: Concept\ntitle: \"Alpha\"\ndescription: \"Alpha concept\"\n---\n# Alpha\n"
	if err := os.WriteFile(filepath.Join(dir, "alpha.md"), []byte(conceptContent), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestPublishBundle_RejectsNonLoopbackHTTP(t *testing.T) {
	dir := createTestBundleDir(t)
	secret := "SECRET_PUBLISH_TOKEN_MARKER"

	err := PublishBundleWithID(dir, "acme/demo", "http://hub.example.invalid", secret)
	if err == nil {
		t.Fatal("expected error for non-loopback http:// host, got nil")
	}
	if !strings.Contains(err.Error(), "https://") {
		t.Errorf("expected https:// guidance in error, got: %v", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Errorf("error message leaked API key: %v", err)
	}
}

func TestPublishBundle_AcceptsLoopbackHTTP(t *testing.T) {
	dir := createTestBundleDir(t)
	var gotAuth string
	var gotPath string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	if err := PublishBundleWithID(dir, "acme/demo", srv.URL, "loopback-token"); err != nil {
		t.Fatalf("expected loopback http:// publish to succeed, got: %v", err)
	}
	if gotPath != "/api/bundles" {
		t.Errorf("expected path /api/bundles, got %q", gotPath)
	}
	if gotAuth != "Bearer loopback-token" {
		t.Errorf("expected Bearer token header, got %q", gotAuth)
	}
}

func TestPublishBundle_BoundsOversizedErrorBody(t *testing.T) {
	dir := createTestBundleDir(t)
	oversized := strings.Repeat("E", int(hubclient.MaxErrorBodyBytes)+4096)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(oversized))
	}))
	defer srv.Close()

	err := PublishBundleWithID(dir, "acme/demo", srv.URL, "loopback-token")
	if err == nil {
		t.Fatal("expected error for HTTP 502 response, got nil")
	}
	if int64(len(err.Error())) > hubclient.MaxErrorBodyBytes+128 {
		t.Errorf("expected bounded error message, got length %d", len(err.Error()))
	}
}

package pull

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/abcubed3/okf/pkg/hubclient"
)

func TestPullBundle_RejectsNonLoopbackHTTP(t *testing.T) {
	secret := "SECRET_PULL_TOKEN_MARKER"
	err := PullBundle("hub://acme/demo", "http://hub.example.invalid", secret)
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

func TestPullBundle_AcceptsLoopbackHTTP(t *testing.T) {
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origDir) }()

	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"concepts":[{"id":"intro","type":"Concept","title":"Intro","description":"Hello"}]}`))
	}))
	defer srv.Close()

	if err := PullBundle("hub://acme/demo", srv.URL, "pull-token"); err != nil {
		t.Fatalf("expected loopback http:// pull to succeed, got: %v", err)
	}
	if gotAuth != "Bearer pull-token" {
		t.Errorf("expected Bearer token header, got %q", gotAuth)
	}
	if _, err := os.Stat(filepath.Join(tmp, "acme", "demo", "intro.md")); err != nil {
		t.Errorf("expected pulled concept file to exist: %v", err)
	}
}

func TestPullBundle_RejectsOversizedResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		chunk := strings.Repeat("a", 1024*1024)
		for range 11 {
			_, _ = w.Write([]byte(chunk))
		}
	}))
	defer srv.Close()

	err := PullBundle("hub://acme/demo", srv.URL, "pull-token")
	if err == nil {
		t.Fatal("expected error for oversized response, got nil")
	}
	if !errors.Is(err, hubclient.ErrResponseTooLarge) {
		t.Errorf("expected ErrResponseTooLarge, got: %v", err)
	}
}

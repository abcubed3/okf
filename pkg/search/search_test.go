package search

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/abcubed3/okf/pkg/hubclient"
)

type mockTransport struct {
	fn func(req *http.Request) (*http.Response, error)
}

func (m *mockTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return m.fn(req)
}

func TestSearchBundles(t *testing.T) {
	mockBundles := []BundleResult{
		{
			ID:          "stripe/api",
			Name:        "Stripe API",
			Description: "Stripe integration bundle",
			Namespace:   "stripe",
			IsPrivate:   false,
			Version:     "1.0.0",
			Tags:        []string{"stripe", "payments"},
		},
	}

	data, _ := json.Marshal(mockBundles)

	client := &http.Client{
		Transport: &mockTransport{
			fn: func(req *http.Request) (*http.Response, error) {
				if req.URL.Query().Get("q") != "stripe" {
					t.Errorf("expected query 'stripe', got '%s'", req.URL.Query().Get("q"))
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader(data)),
					Header:     make(http.Header),
				}, nil
			},
		},
	}

	results, err := SearchBundlesWithClient("stripe", "", "http://localhost:8080", "test-api-key", client)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}

	if results[0].ID != "stripe/api" {
		t.Errorf("expected bundle ID 'stripe/api', got '%s'", results[0].ID)
	}
}

func TestSearchBundles_RejectsNonLoopbackHTTP(t *testing.T) {
	var called bool
	client := &http.Client{
		Transport: &mockTransport{
			fn: func(req *http.Request) (*http.Response, error) {
				called = true
				return nil, errors.New("should not dial")
			},
		},
	}

	secret := "SECRET_SEARCH_TOKEN_MARKER"
	_, err := SearchBundlesWithClient("stripe", "", "http://hub.example.invalid", secret, client)
	if err == nil {
		t.Fatal("expected error for non-loopback http:// host, got nil")
	}
	if called {
		t.Fatal("expected non-loopback http:// to be rejected before dialing")
	}
	if !strings.Contains(err.Error(), "https://") {
		t.Errorf("expected https:// guidance in error, got: %v", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Errorf("error message leaked API key: %v", err)
	}
}

func TestSearchBundles_RejectsOversizedResponse(t *testing.T) {
	oversized := strings.Repeat("a", int(hubclient.MaxResponseBytes)+1024)
	client := &http.Client{
		Transport: &mockTransport{
			fn: func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(oversized)),
					Header:     make(http.Header),
				}, nil
			},
		},
	}

	_, err := SearchBundlesWithClient("stripe", "", "http://127.0.0.1:8080", "test-api-key", client)
	if err == nil {
		t.Fatal("expected error for oversized response, got nil")
	}
	if !errors.Is(err, hubclient.ErrResponseTooLarge) {
		t.Errorf("expected ErrResponseTooLarge, got: %v", err)
	}
}

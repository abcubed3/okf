package hubclient

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestValidateHubHostURL(t *testing.T) {
	tests := []struct {
		name    string
		rawHost string
		wantErr bool
	}{
		{name: "https remote", rawHost: "https://hub.example.com", wantErr: false},
		{name: "https remote with port and path", rawHost: "https://hub.example.com:8443/v1/", wantErr: false},
		{name: "http localhost", rawHost: "http://localhost:8080", wantErr: false},
		{name: "http LOCALHOST uppercase", rawHost: "http://LOCALHOST:8080", wantErr: false},
		{name: "http 127.0.0.1", rawHost: "http://127.0.0.1:8080", wantErr: false},
		{name: "http 127.0.0.2 loopback range", rawHost: "http://127.0.0.2:8080", wantErr: false},
		{name: "http ipv6 loopback", rawHost: "http://[::1]:8080", wantErr: false},
		{name: "http remote rejected", rawHost: "http://hub.example.invalid", wantErr: true},
		{name: "http remote ip rejected", rawHost: "http://192.168.1.10:8080", wantErr: true},
		{name: "http 0.0.0.0 rejected", rawHost: "http://0.0.0.0:8080", wantErr: true},
		{name: "ftp scheme rejected", rawHost: "ftp://localhost:21", wantErr: true},
		{name: "file scheme rejected", rawHost: "file:///etc/passwd", wantErr: true},
		{name: "empty rejected", rawHost: "", wantErr: true},
		{name: "whitespace rejected", rawHost: "   ", wantErr: true},
		{name: "missing scheme rejected", rawHost: "hub.example.com", wantErr: true},
		{name: "missing hostname rejected", rawHost: "http://:8080", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			u, err := ValidateHubHostURL(tc.rawHost)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ValidateHubHostURL(%q) = %v, want error", tc.rawHost, u)
				}
				return
			}
			if err != nil {
				t.Fatalf("ValidateHubHostURL(%q) unexpected error: %v", tc.rawHost, err)
			}
			if u == nil {
				t.Fatalf("ValidateHubHostURL(%q) returned nil URL", tc.rawHost)
			}
		})
	}
}

func TestNewRequestPolicyAndNoKeyLeak(t *testing.T) {
	secret := "SUPER_SECRET_API_KEY_MARKER"

	req, err := NewRequest(context.Background(), http.MethodGet, "http://hub.example.invalid", "/api/bundles", secret, nil)
	if err == nil {
		t.Fatalf("expected error for non-loopback http:// host, got request %v", req)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error message leaked API key: %v", err)
	}

	req, err = NewRequest(context.Background(), http.MethodPost, "http://127.0.0.1:8080/", "/api/bundles", secret, strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("unexpected error for loopback http:// host: %v", err)
	}
	if req.URL.String() != "http://127.0.0.1:8080/api/bundles" {
		t.Errorf("unexpected URL: %s", req.URL.String())
	}
	if got := req.Header.Get("Authorization"); got != "Bearer "+secret {
		t.Errorf("unexpected Authorization header: %q", got)
	}

	reqNoKey, err := NewRequest(context.Background(), http.MethodGet, "https://hub.example.com", "api/bundles", "", nil)
	if err != nil {
		t.Fatalf("unexpected error for https host: %v", err)
	}
	if reqNoKey.URL.String() != "https://hub.example.com/api/bundles" {
		t.Errorf("unexpected URL: %s", reqNoKey.URL.String())
	}
	if got := reqNoKey.Header.Get("Authorization"); got != "" {
		t.Errorf("expected empty Authorization header when apiKey is empty, got %q", got)
	}
}

func TestReadBounded(t *testing.T) {
	// Under limit
	data, err := ReadBounded(bytes.NewReader([]byte("hello")), 10)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(data) != "hello" {
		t.Errorf("got %q, want %q", string(data), "hello")
	}

	// Exact limit
	data, err = ReadBounded(bytes.NewReader([]byte("12345")), 5)
	if err != nil {
		t.Fatalf("unexpected error at exact limit: %v", err)
	}
	if string(data) != "12345" {
		t.Errorf("got %q, want %q", string(data), "12345")
	}

	// Exceeds limit
	_, err = ReadBounded(bytes.NewReader([]byte("123456")), 5)
	if !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("expected ErrResponseTooLarge, got %v", err)
	}
}

func TestReadErrorBody(t *testing.T) {
	huge := strings.Repeat("x", int(MaxErrorBodyBytes)+1024)
	got := ReadErrorBody(strings.NewReader("  " + huge + "  "))
	if int64(len(got)) > MaxErrorBodyBytes {
		t.Fatalf("expected error body to be capped at %d bytes, got %d", MaxErrorBodyBytes, len(got))
	}
}

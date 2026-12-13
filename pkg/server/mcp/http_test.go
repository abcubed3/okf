package mcp

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const testInitializeBody = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test-client","version":"1.0"}}}`

func newHTTPTestServer(t *testing.T) *Server {
	t.Helper()
	srv, err := NewMCPServer("../../../testdata/bundles/sample")
	if err != nil {
		t.Fatalf("failed to create server: %v", err)
	}
	return srv
}

func newInitializeRequest(t *testing.T, target, host string) *http.Request {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, target, bytes.NewBufferString(testInitializeBody))
	req.Host = host
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	return req
}

func TestIsLoopbackHost(t *testing.T) {
	tests := []struct {
		host string
		want bool
	}{
		{"127.0.0.1", true},
		{"127.0.0.2", true},
		{"::1", true},
		{"localhost", true},
		{"LOCALHOST", true},
		{"", false},
		{"0.0.0.0", false},
		{"::", false},
		{"192.168.1.10", false},
		{"example.com", false},
		{"localhost.evil.com", false},
	}

	for _, tc := range tests {
		if got := IsLoopbackHost(tc.host); got != tc.want {
			t.Errorf("IsLoopbackHost(%q) = %v, want %v", tc.host, got, tc.want)
		}
	}
}

func TestValidateHTTPBind(t *testing.T) {
	tests := []struct {
		name         string
		addr         string
		token        string
		wantLoopback bool
		wantErr      bool
	}{
		{"ipv4 loopback without token", "127.0.0.1:8080", "", true, false},
		{"ipv6 loopback without token", "[::1]:8080", "", true, false},
		{"localhost without token", "localhost:8080", "", true, false},
		{"ipv4 loopback with token", "127.0.0.1:8080", "secret", true, false},
		{"all ipv4 without token", "0.0.0.0:8080", "", false, true},
		{"empty host without token", ":8080", "", false, true},
		{"all ipv6 without token", "[::]:8080", "", false, true},
		{"all ipv4 with whitespace token", "0.0.0.0:8080", "   ", false, true},
		{"all ipv4 with token", "0.0.0.0:8080", "secret", false, false},
		{"all ipv6 with token", "[::]:8080", "secret", false, false},
		{"lan ip with token", "10.0.0.5:8080", "secret", false, false},
		{"invalid addr", "not-a-host-port", "secret", false, true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			isLoopback, err := ValidateHTTPBind(tc.addr, tc.token)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ValidateHTTPBind(%q, %q) expected error, got nil", tc.addr, tc.token)
				}
				return
			}
			if err != nil {
				t.Fatalf("ValidateHTTPBind(%q, %q) unexpected error: %v", tc.addr, tc.token, err)
			}
			if isLoopback != tc.wantLoopback {
				t.Errorf("ValidateHTTPBind(%q, %q) isLoopback = %v, want %v", tc.addr, tc.token, isLoopback, tc.wantLoopback)
			}
		})
	}
}

func TestStartHTTP_RefusesNonLoopbackWithoutToken(t *testing.T) {
	srv := newHTTPTestServer(t)

	for _, addr := range []string{"0.0.0.0:0", ":0", "[::]:0"} {
		err := srv.StartHTTP(addr)
		if err == nil {
			t.Errorf("StartHTTP(%q) without token expected error, got nil", addr)
			continue
		}
		if !strings.Contains(err.Error(), "OKF_MCP_TOKEN") {
			t.Errorf("StartHTTP(%q) error = %q, want mention of OKF_MCP_TOKEN", addr, err.Error())
		}
	}
}

func TestHTTPHandler_LoopbackHostValidation(t *testing.T) {
	srv := newHTTPTestServer(t)
	handler := srv.httpHandler(true)

	allowedHosts := []string{
		"127.0.0.1:8080",
		"127.0.0.1",
		"localhost:8080",
		"LOCALHOST:8080",
		"localhost",
		"[::1]:8080",
		"[::1]",
	}
	for _, host := range allowedHosts {
		t.Run("allow_"+host, func(t *testing.T) {
			req := newInitializeRequest(t, "http://127.0.0.1:8080/", host)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Errorf("Host %q: got status %d, want %d (body: %s)", host, rec.Code, http.StatusOK, rec.Body.String())
			}
		})
	}

	rejectedHosts := []string{
		"",
		"evil.com:8080",
		"evil.com",
		"localhost.evil.com:8080",
		"127.0.0.1.nip.io:8080",
		"0.0.0.0:8080",
		"[::]:8080",
		"localhost:abc",
		"localhost:",
		"[localhost]:8080",
	}
	for _, host := range rejectedHosts {
		t.Run("reject_"+host, func(t *testing.T) {
			req := newInitializeRequest(t, "http://127.0.0.1:8080/", host)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Errorf("Host %q: got status %d, want %d", host, rec.Code, http.StatusForbidden)
			}
		})
	}

	t.Run("reject_options_dns_rebinding", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodOptions, "http://127.0.0.1:8080/", nil)
		req.Host = "evil.com:8080"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("OPTIONS with Host evil.com:8080: got status %d, want %d", rec.Code, http.StatusForbidden)
		}
	})
}

func TestHTTPHandler_HeaderOnlyBearerAuth(t *testing.T) {
	srv := newHTTPTestServer(t)
	srv.Token = "top-secret-token"
	handler := srv.httpHandler(false)

	t.Run("missing authorization header returns 401", func(t *testing.T) {
		req := newInitializeRequest(t, "http://mcp.internal.example.com:8080/", "mcp.internal.example.com:8080")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("got status %d, want %d", rec.Code, http.StatusUnauthorized)
		}
		if rec.Header().Get("WWW-Authenticate") == "" {
			t.Errorf("expected WWW-Authenticate header on 401 response")
		}
	})

	t.Run("query parameter token is rejected with 401", func(t *testing.T) {
		req := newInitializeRequest(t, "http://mcp.internal.example.com:8080/?token=top-secret-token", "mcp.internal.example.com:8080")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("query param ?token= should be rejected with 401, got %d", rec.Code)
		}
	})

	t.Run("wrong bearer token returns 401", func(t *testing.T) {
		req := newInitializeRequest(t, "http://mcp.internal.example.com:8080/", "mcp.internal.example.com:8080")
		req.Header.Set("Authorization", "Bearer wrong-token")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("got status %d, want %d", rec.Code, http.StatusUnauthorized)
		}
	})

	t.Run("non-bearer auth scheme returns 401", func(t *testing.T) {
		req := newInitializeRequest(t, "http://mcp.internal.example.com:8080/", "mcp.internal.example.com:8080")
		req.Header.Set("Authorization", "Basic top-secret-token")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("got status %d, want %d", rec.Code, http.StatusUnauthorized)
		}
	})

	t.Run("valid bearer header succeeds on non-loopback host", func(t *testing.T) {
		req := newInitializeRequest(t, "http://mcp.internal.example.com:8080/", "mcp.internal.example.com:8080")
		req.Header.Set("Authorization", "Bearer top-secret-token")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("got status %d, want %d (body: %s)", rec.Code, http.StatusOK, rec.Body.String())
		}
	})
}

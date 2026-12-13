package sync

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

func TestDefaultGDriveCallbackAddrIsLoopback(t *testing.T) {
	host, port, err := net.SplitHostPort(defaultGDriveCallbackAddr)
	if err != nil {
		t.Fatalf("invalid defaultGDriveCallbackAddr %q: %v", defaultGDriveCallbackAddr, err)
	}
	if host != "127.0.0.1" {
		t.Fatalf("expected loopback host 127.0.0.1, got %q", host)
	}
	if port != "8080" {
		t.Fatalf("expected port 8080, got %q", port)
	}
}

func TestGDriveCallbackHandler(t *testing.T) {
	expectedState := "expected-gdrive-state"

	t.Run("ignores non-root path like /favicon.ico with 404", func(t *testing.T) {
		codeCh := make(chan string, 1)
		h := newGDriveCallbackHandler(expectedState, codeCh)

		req := httptest.NewRequest(http.MethodGet, "/favicon.ico", nil)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)

		if rr.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for /favicon.ico, got %d", rr.Code)
		}
		if len(codeCh) != 0 {
			t.Fatalf("expected no write to codeCh for /favicon.ico")
		}
	})

	t.Run("rejects non-GET with 405 without writing codeCh", func(t *testing.T) {
		codeCh := make(chan string, 1)
		h := newGDriveCallbackHandler(expectedState, codeCh)

		req := httptest.NewRequest(http.MethodPost, "/?code=abc&state="+expectedState, nil)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)

		if rr.Code != http.StatusMethodNotAllowed {
			t.Fatalf("expected 405 for POST, got %d", rr.Code)
		}
		if len(codeCh) != 0 {
			t.Fatalf("expected no write to codeCh for POST")
		}
	})

	t.Run("rejects missing state with 403 without writing codeCh", func(t *testing.T) {
		codeCh := make(chan string, 1)
		h := newGDriveCallbackHandler(expectedState, codeCh)

		req := httptest.NewRequest(http.MethodGet, "/?code=INJECTED_CODE", nil)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)

		if rr.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for missing state, got %d", rr.Code)
		}
		if len(codeCh) != 0 {
			t.Fatalf("expected no write to codeCh for missing state")
		}
	})

	t.Run("rejects mismatched state with 403 without writing codeCh", func(t *testing.T) {
		codeCh := make(chan string, 1)
		h := newGDriveCallbackHandler(expectedState, codeCh)

		req := httptest.NewRequest(http.MethodGet, "/?code=INJECTED_CODE&state=wrong-state", nil)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)

		if rr.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for mismatched state, got %d", rr.Code)
		}
		if len(codeCh) != 0 {
			t.Fatalf("expected no write to codeCh for mismatched state")
		}
	})

	t.Run("accepts valid state and code with 200", func(t *testing.T) {
		codeCh := make(chan string, 1)
		h := newGDriveCallbackHandler(expectedState, codeCh)

		req := httptest.NewRequest(http.MethodGet, "/?code=VALID_CODE&state="+expectedState, nil)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)

		if rr.Code != http.StatusOK {
			t.Fatalf("expected 200 for valid state and code, got %d", rr.Code)
		}
		select {
		case got := <-codeCh:
			if got != "VALID_CODE" {
				t.Fatalf("expected VALID_CODE, got %q", got)
			}
		default:
			t.Fatalf("expected code on codeCh")
		}
	})
}

func TestGetTokenFromWebLoopbackCSRFAndPKCE(t *testing.T) {
	var receivedCode string
	var receivedVerifier string

	tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		receivedCode = r.FormValue("code")
		receivedVerifier = r.FormValue("code_verifier")

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "mock-access-token",
			"token_type":   "Bearer",
			"expires_in":   3600,
		})
	}))
	defer tokenServer.Close()

	cfg := &oauth2.Config{
		ClientID:     "test-client-id",
		ClientSecret: "test-client-secret",
		RedirectURL:  "http://localhost:8080/",
		Endpoint: oauth2.Endpoint{
			AuthURL:  "https://accounts.example.com/o/oauth2/auth",
			TokenURL: tokenServer.URL,
		},
	}

	type readyInfo struct {
		addr    net.Addr
		authURL string
	}
	readyCh := make(chan readyInfo, 1)

	type result struct {
		tok *oauth2.Token
		err error
	}
	resCh := make(chan result, 1)

	go func() {
		tok, err := getTokenFromWebOnAddr(cfg, "127.0.0.1:0", func(addr net.Addr, authURL string) {
			readyCh <- readyInfo{addr: addr, authURL: authURL}
		})
		resCh <- result{tok: tok, err: err}
	}()

	var ready readyInfo
	select {
	case ready = <-readyCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for OAuth callback server to start")
	}

	tcpAddr, ok := ready.addr.(*net.TCPAddr)
	if !ok {
		t.Fatalf("expected *net.TCPAddr, got %T", ready.addr)
	}
	if !tcpAddr.IP.Equal(net.ParseIP("127.0.0.1")) {
		t.Fatalf("expected listener bound to 127.0.0.1, got %v", tcpAddr.IP)
	}

	parsedAuthURL, err := url.Parse(ready.authURL)
	if err != nil {
		t.Fatalf("failed to parse authURL %q: %v", ready.authURL, err)
	}
	state := parsedAuthURL.Query().Get("state")
	if state == "" || state == "state-token" {
		t.Fatalf("expected cryptographically random state, got %q", state)
	}
	if method := parsedAuthURL.Query().Get("code_challenge_method"); method != "S256" {
		t.Fatalf("expected code_challenge_method=S256, got %q", method)
	}
	challenge := parsedAuthURL.Query().Get("code_challenge")
	if challenge == "" {
		t.Fatalf("expected non-empty PKCE code_challenge in authURL")
	}

	baseURL := fmt.Sprintf("http://%s", ready.addr.String())
	client := &http.Client{Timeout: 2 * time.Second}

	// 1. /favicon.ico must return 404 and not abort the flow.
	resp, err := client.Get(baseURL + "/favicon.ico")
	if err != nil {
		t.Fatalf("GET /favicon.ico failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for /favicon.ico, got %d", resp.StatusCode)
	}

	// 2. POST / must return 405 and not abort the flow.
	resp, err = client.Post(baseURL+"/?code=BAD&state="+url.QueryEscape(state), "text/plain", nil)
	if err != nil {
		t.Fatalf("POST / failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for POST /, got %d", resp.StatusCode)
	}

	// 3. Missing state must return 403 and not abort the flow.
	resp, err = client.Get(baseURL + "/?code=INJECTED_NO_STATE")
	if err != nil {
		t.Fatalf("GET without state failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for missing state, got %d", resp.StatusCode)
	}

	// 4. Mismatched state must return 403 and not abort the flow.
	resp, err = client.Get(baseURL + "/?code=INJECTED_BAD_STATE&state=wrong-state")
	if err != nil {
		t.Fatalf("GET with mismatched state failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for mismatched state, got %d", resp.StatusCode)
	}

	// Confirm getTokenFromWebOnAddr is still waiting.
	select {
	case res := <-resCh:
		t.Fatalf("getTokenFromWebOnAddr exited prematurely: tok=%v err=%v", res.tok, res.err)
	default:
	}

	// 5. Valid state and code must succeed and exchange with PKCE verifier.
	resp, err = client.Get(baseURL + "/?code=LEGIT_AUTH_CODE&state=" + url.QueryEscape(state))
	if err != nil {
		t.Fatalf("GET with valid state failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for valid state, got %d", resp.StatusCode)
	}

	select {
	case res := <-resCh:
		if res.err != nil {
			t.Fatalf("getTokenFromWebOnAddr returned error: %v", res.err)
		}
		if res.tok == nil || res.tok.AccessToken != "mock-access-token" {
			t.Fatalf("expected mock-access-token, got %+v", res.tok)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for getTokenFromWebOnAddr to return")
	}

	if receivedCode != "LEGIT_AUTH_CODE" {
		t.Fatalf("expected exchanged code LEGIT_AUTH_CODE, got %q", receivedCode)
	}
	if receivedVerifier == "" {
		t.Fatalf("expected PKCE code_verifier in token exchange request")
	}
	sum := sha256.Sum256([]byte(receivedVerifier))
	expectedChallenge := base64.RawURLEncoding.EncodeToString(sum[:])
	if expectedChallenge != challenge {
		t.Fatalf("PKCE S256 mismatch: expected challenge %q from verifier, got %q", expectedChallenge, challenge)
	}
}

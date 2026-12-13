package cli

import (
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestGenerateOAuthState(t *testing.T) {
	s1, err := generateOAuthState()
	if err != nil {
		t.Fatalf("generateOAuthState() returned error: %v", err)
	}
	s2, err := generateOAuthState()
	if err != nil {
		t.Fatalf("second generateOAuthState() returned error: %v", err)
	}
	if s1 == s2 {
		t.Fatalf("expected unique states across calls, got identical %q", s1)
	}

	raw, err := base64.RawURLEncoding.DecodeString(s1)
	if err != nil {
		t.Fatalf("state is not valid RawURLEncoding base64: %v", err)
	}
	if len(raw) != 32 {
		t.Fatalf("expected 32 random bytes, got %d", len(raw))
	}
}

func TestBuildAuthURL(t *testing.T) {
	state := "test-state-value"
	rawURL := buildAuthURL(authCallbackPort, state)
	parsed, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("failed to parse auth URL %q: %v", rawURL, err)
	}
	if got := parsed.Query().Get("port"); got != fmt.Sprintf("%d", authCallbackPort) {
		t.Errorf("expected port=%d, got %q", authCallbackPort, got)
	}
	if got := parsed.Query().Get("state"); got != state {
		t.Errorf("expected state=%q, got %q", state, got)
	}
}

func TestAuthCallbackHandler(t *testing.T) {
	expectedState := "expected-random-state"

	t.Run("rejects non-GET with 405 without writing channels", func(t *testing.T) {
		tokenChan := make(chan string, 1)
		errChan := make(chan error, 1)
		h := newAuthCallbackHandler(expectedState, tokenChan, errChan)

		req := httptest.NewRequest(http.MethodPost, "/callback?token=tok&state="+expectedState, nil)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)

		if rr.Code != http.StatusMethodNotAllowed {
			t.Fatalf("expected status 405, got %d", rr.Code)
		}
		if len(tokenChan) != 0 || len(errChan) != 0 {
			t.Fatalf("expected no channel writes on 405, got token=%d err=%d", len(tokenChan), len(errChan))
		}
	})

	t.Run("rejects missing state with 403 without writing channels", func(t *testing.T) {
		tokenChan := make(chan string, 1)
		errChan := make(chan error, 1)
		h := newAuthCallbackHandler(expectedState, tokenChan, errChan)

		req := httptest.NewRequest(http.MethodGet, "/callback?token=INJECTED_TOKEN", nil)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)

		if rr.Code != http.StatusForbidden {
			t.Fatalf("expected status 403, got %d", rr.Code)
		}
		if len(tokenChan) != 0 || len(errChan) != 0 {
			t.Fatalf("expected no channel writes on missing state, got token=%d err=%d", len(tokenChan), len(errChan))
		}
	})

	t.Run("rejects mismatched state with 403 without writing channels", func(t *testing.T) {
		tokenChan := make(chan string, 1)
		errChan := make(chan error, 1)
		h := newAuthCallbackHandler(expectedState, tokenChan, errChan)

		req := httptest.NewRequest(http.MethodGet, "/callback?token=INJECTED_TOKEN&state=wrong-state", nil)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)

		if rr.Code != http.StatusForbidden {
			t.Fatalf("expected status 403, got %d", rr.Code)
		}
		if len(tokenChan) != 0 || len(errChan) != 0 {
			t.Fatalf("expected no channel writes on mismatched state, got token=%d err=%d", len(tokenChan), len(errChan))
		}
	})

	t.Run("rejects empty token when state matches with 400", func(t *testing.T) {
		tokenChan := make(chan string, 1)
		errChan := make(chan error, 1)
		h := newAuthCallbackHandler(expectedState, tokenChan, errChan)

		req := httptest.NewRequest(http.MethodGet, "/callback?state="+expectedState, nil)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)

		if rr.Code != http.StatusBadRequest {
			t.Fatalf("expected status 400, got %d", rr.Code)
		}
		if len(tokenChan) != 0 {
			t.Fatalf("expected no token write when token is missing")
		}
		if len(errChan) != 1 {
			t.Fatalf("expected error on errChan when token is missing")
		}
	})

	t.Run("accepts valid state and token with 200", func(t *testing.T) {
		tokenChan := make(chan string, 1)
		errChan := make(chan error, 1)
		h := newAuthCallbackHandler(expectedState, tokenChan, errChan)

		req := httptest.NewRequest(http.MethodGet, "/callback?token=VALID_TOKEN&state="+expectedState, nil)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)

		if rr.Code != http.StatusOK {
			t.Fatalf("expected status 200, got %d", rr.Code)
		}

		gotContentType := rr.Header().Get("Content-Type")
		if gotContentType != "text/html; charset=utf-8" {
			t.Errorf("expected Content-Type %q, got %q", "text/html; charset=utf-8", gotContentType)
		}

		body := rr.Body.String()
		requiredSubstrings := []string{
			`lang="en"`,
			`<meta charset="UTF-8">`,
			`<meta name="viewport"`,
			`<main>`,
			`</main>`,
			`<h1>`,
			`</h1>`,
			`#595959`,
			`role="status"`,
			`id="close-fallback"`,
			`textContent`,
		}
		for _, sub := range requiredSubstrings {
			if !strings.Contains(body, sub) {
				t.Errorf("expected response body to contain %q", sub)
			}
		}

		forbiddenSubstrings := []string{
			`<h2>`,
			`color: gray`,
			`innerHTML`,
		}
		for _, sub := range forbiddenSubstrings {
			if strings.Contains(body, sub) {
				t.Errorf("expected response body not to contain %q", sub)
			}
		}

		select {
		case tok := <-tokenChan:
			if tok != "VALID_TOKEN" {
				t.Fatalf("expected token VALID_TOKEN, got %q", tok)
			}
		default:
			t.Fatalf("expected token to be delivered to tokenChan")
		}

		select {
		case err := <-errChan:
			t.Errorf("unexpected error on errChan: %v", err)
		default:
		}
	})
}

func TestWaitForAuthTokenLoopbackAndCSRF(t *testing.T) {
	state, err := generateOAuthState()
	if err != nil {
		t.Fatalf("generateOAuthState failed: %v", err)
	}

	addrCh := make(chan net.Addr, 1)
	type result struct {
		token string
		err   error
	}
	resCh := make(chan result, 1)

	go func() {
		tok, err := waitForAuthToken("127.0.0.1:0", state, func(a net.Addr) {
			addrCh <- a
		})
		resCh <- result{token: tok, err: err}
	}()

	var boundAddr net.Addr
	select {
	case boundAddr = <-addrCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for auth callback server to bind")
	}

	tcpAddr, ok := boundAddr.(*net.TCPAddr)
	if !ok {
		t.Fatalf("expected *net.TCPAddr, got %T", boundAddr)
	}
	if !tcpAddr.IP.Equal(net.ParseIP("127.0.0.1")) {
		t.Fatalf("expected listener bound to 127.0.0.1, got %v", tcpAddr.IP)
	}

	baseURL := fmt.Sprintf("http://%s/callback", boundAddr.String())
	client := &http.Client{Timeout: 2 * time.Second}

	// 1. POST should be rejected with 405 and keep server alive.
	resp, err := client.Post(baseURL+"?token=BAD&state="+url.QueryEscape(state), "text/plain", nil)
	if err != nil {
		t.Fatalf("POST request failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for POST, got %d", resp.StatusCode)
	}

	// 2. Missing state should be rejected with 403 and keep server alive.
	resp, err = client.Get(baseURL + "?token=INJECTED_NO_STATE")
	if err != nil {
		t.Fatalf("GET without state failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for missing state, got %d", resp.StatusCode)
	}

	// 3. Mismatched state should be rejected with 403 and keep server alive.
	resp, err = client.Get(baseURL + "?token=INJECTED_BAD_STATE&state=wrong-state")
	if err != nil {
		t.Fatalf("GET with wrong state failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for mismatched state, got %d", resp.StatusCode)
	}

	// Confirm the login wait loop has not terminated yet.
	select {
	case res := <-resCh:
		t.Fatalf("waitForAuthToken exited prematurely after invalid requests: token=%q err=%v", res.token, res.err)
	default:
	}

	// 4. Valid state and token should succeed with 200 and complete the login wait loop.
	resp, err = client.Get(baseURL + "?token=LEGIT_TOKEN&state=" + url.QueryEscape(state))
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
			t.Fatalf("waitForAuthToken returned unexpected error: %v", res.err)
		}
		if res.token != "LEGIT_TOKEN" {
			t.Fatalf("expected LEGIT_TOKEN, got %q", res.token)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for waitForAuthToken to return")
	}
}

package cli

import (
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/abcubed3/okf/pkg/config"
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
	port := 54321
	rawURL := buildAuthURL("https://hub.example.com///", port, state)
	if strings.Contains(rawURL, "//cli-auth") {
		t.Fatalf("auth URL must not contain double slash before /cli-auth: %q", rawURL)
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("failed to parse auth URL %q: %v", rawURL, err)
	}
	if parsed.Scheme != "https" || parsed.Host != "hub.example.com" || parsed.Path != "/cli-auth" {
		t.Errorf("unexpected base URL %q", rawURL)
	}
	if got := parsed.Query().Get("port"); got != fmt.Sprintf("%d", port) {
		t.Errorf("expected port=%d, got %q", port, got)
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

func TestWaitForAuthTokenMissingTokenHTTP400(t *testing.T) {
	state, err := generateOAuthState()
	if err != nil {
		t.Fatalf("generateOAuthState failed: %v", err)
	}

	addrCh := make(chan net.Addr, 1)
	errCh := make(chan error, 1)

	go func() {
		_, err := waitForAuthTokenWithContext(context.Background(), "127.0.0.1:0", state, 5*time.Second, func(a net.Addr) {
			addrCh <- a
		})
		errCh <- err
	}()

	var boundAddr net.Addr
	select {
	case boundAddr = <-addrCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for auth callback server to bind")
	}

	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(fmt.Sprintf("http://%s/callback?state=%s", boundAddr.String(), url.QueryEscape(state)))
	if err != nil {
		t.Fatalf("GET without token failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing token, got %d", resp.StatusCode)
	}

	select {
	case err := <-errCh:
		if err == nil || !strings.Contains(err.Error(), "no token") {
			t.Fatalf("expected missing token error, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for waitForAuthTokenWithContext to return error")
	}
}

func TestWaitForAuthTokenTimeout(t *testing.T) {
	state, err := generateOAuthState()
	if err != nil {
		t.Fatalf("generateOAuthState failed: %v", err)
	}

	var boundAddr net.Addr
	_, err = waitForAuthTokenWithContext(context.Background(), "127.0.0.1:0", state, 50*time.Millisecond, func(a net.Addr) {
		boundAddr = a
	})
	if err == nil {
		t.Fatal("expected timeout error, got nil")
	}
	if !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected timeout error message, got %v", err)
	}
	if boundAddr == nil {
		t.Fatal("expected onListen to be called with bound ephemeral address")
	}
}

func TestWaitForAuthTokenCancel(t *testing.T) {
	state, err := generateOAuthState()
	if err != nil {
		t.Fatalf("generateOAuthState failed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	addrCh := make(chan net.Addr, 1)
	errCh := make(chan error, 1)

	go func() {
		_, err := waitForAuthTokenWithContext(ctx, "127.0.0.1:0", state, 5*time.Second, func(a net.Addr) {
			addrCh <- a
		})
		errCh <- err
	}()

	select {
	case <-addrCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for auth callback server to bind")
	}

	cancel()

	select {
	case err := <-errCh:
		if err == nil || !strings.Contains(err.Error(), "canceled") {
			t.Fatalf("expected canceled error, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for waitForAuthTokenWithContext to exit on cancel")
	}
}

func TestRunAuthLoginTokenAndHostPersistence(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("OKF_HUB_HOST", "")
	t.Setenv("OKF_HUB_API_KEY", "")

	// Login with --token and --host (with trailing slash)
	out := captureStdout(func() {
		if err := RunAuth([]string{"login", "--token", "secret-key-1", "--host", "https://hub.example.com/"}); err != nil {
			t.Fatalf("RunAuth login failed: %v", err)
		}
	})
	if !strings.Contains(out, "Successfully logged in") {
		t.Errorf("expected login success message, got %q", out)
	}

	cfg, err := config.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	if cfg.APIKey != "secret-key-1" {
		t.Errorf("expected api_key %q, got %q", "secret-key-1", cfg.APIKey)
	}
	if cfg.HubHost != "https://hub.example.com" {
		t.Errorf("expected trimmed hub_host %q, got %q", "https://hub.example.com", cfg.HubHost)
	}

	// Re-login with --token only should preserve existing hub_host
	_ = captureStdout(func() {
		if err := RunAuth([]string{"login", "--token", "secret-key-2"}); err != nil {
			t.Fatalf("second RunAuth login failed: %v", err)
		}
	})

	cfg, err = config.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	if cfg.APIKey != "secret-key-2" {
		t.Errorf("expected api_key %q, got %q", "secret-key-2", cfg.APIKey)
	}
	if cfg.HubHost != "https://hub.example.com" {
		t.Errorf("expected existing hub_host %q to be preserved, got %q", "https://hub.example.com", cfg.HubHost)
	}
}

func TestAuthHostResolution(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("OKF_HUB_HOST", "")
	t.Setenv("OKF_HUB_API_KEY", "")

	// 1. Default host when nothing is configured
	if got := normalizeHubHost(config.GetHost("")); got != "https://okfgo.dev" {
		t.Errorf("expected default host https://okfgo.dev, got %q", got)
	}

	// 2. Config file hub_host
	if err := config.SaveConfig(&config.Config{HubHost: "https://config.hub.dev/"}); err != nil {
		t.Fatalf("SaveConfig failed: %v", err)
	}
	if got := normalizeHubHost(config.GetHost("")); got != "https://config.hub.dev" {
		t.Errorf("expected config host https://config.hub.dev, got %q", got)
	}

	// 3. OKF_HUB_HOST overrides config file
	t.Setenv("OKF_HUB_HOST", "https://env.hub.dev/")
	if got := normalizeHubHost(config.GetHost("")); got != "https://env.hub.dev" {
		t.Errorf("expected env host https://env.hub.dev, got %q", got)
	}

	// 4. --host flag overrides OKF_HUB_HOST
	if got := normalizeHubHost(config.GetHost("https://flag.hub.dev/")); got != "https://flag.hub.dev" {
		t.Errorf("expected flag host https://flag.hub.dev, got %q", got)
	}
}

func TestRunAuthStatus(t *testing.T) {
	t.Run("not logged in with missing config file", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		t.Setenv("OKF_HUB_HOST", "")
		t.Setenv("OKF_HUB_API_KEY", "")

		out := captureStdout(func() {
			if err := RunAuth([]string{"status"}); err != nil {
				t.Fatalf("RunAuth status failed: %v", err)
			}
		})

		if !strings.Contains(out, "Status: Not logged in") {
			t.Errorf("expected Not logged in status, got %q", out)
		}
		if !strings.Contains(out, "Source: none") {
			t.Errorf("expected Source: none, got %q", out)
		}
		if !strings.Contains(out, "Host:   https://okfgo.dev") {
			t.Errorf("expected default host, got %q", out)
		}
	})

	t.Run("logged in via config file without leaking secret", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		t.Setenv("OKF_HUB_HOST", "")
		t.Setenv("OKF_HUB_API_KEY", "")

		const secret = "super-secret-config-token"
		if err := config.SaveConfig(&config.Config{
			APIKey:  secret,
			HubHost: "https://custom.hub.example/",
		}); err != nil {
			t.Fatalf("SaveConfig failed: %v", err)
		}

		out := captureStdout(func() {
			if err := RunAuth([]string{"status"}); err != nil {
				t.Fatalf("RunAuth status failed: %v", err)
			}
		})

		if !strings.Contains(out, "Status: Logged in") {
			t.Errorf("expected Logged in status, got %q", out)
		}
		if !strings.Contains(out, "config.json") {
			t.Errorf("expected config.json source, got %q", out)
		}
		if !strings.Contains(out, "Host:   https://custom.hub.example") {
			t.Errorf("expected custom host without trailing slash, got %q", out)
		}
		if strings.Contains(out, secret) {
			t.Errorf("status output must not leak API key, got %q", out)
		}
	})

	t.Run("logged in via OKF_HUB_API_KEY without leaking secret", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		t.Setenv("OKF_HUB_HOST", "https://env.hub.example/")
		const secret = "super-secret-env-token"
		t.Setenv("OKF_HUB_API_KEY", secret)

		out := captureStdout(func() {
			if err := RunAuth([]string{"status"}); err != nil {
				t.Fatalf("RunAuth status failed: %v", err)
			}
		})

		if !strings.Contains(out, "Status: Logged in") {
			t.Errorf("expected Logged in status, got %q", out)
		}
		if !strings.Contains(out, "OKF_HUB_API_KEY") {
			t.Errorf("expected OKF_HUB_API_KEY source, got %q", out)
		}
		if !strings.Contains(out, "Host:   https://env.hub.example") {
			t.Errorf("expected env host without trailing slash, got %q", out)
		}
		if strings.Contains(out, secret) {
			t.Errorf("status output must not leak API key, got %q", out)
		}
	})
}

func TestRunAuthLogout(t *testing.T) {
	t.Run("clears api_key and preserves hub_host", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		t.Setenv("OKF_HUB_API_KEY", "")

		if err := config.SaveConfig(&config.Config{
			APIKey:  "saved-token",
			HubHost: "https://hub.example.com",
		}); err != nil {
			t.Fatalf("SaveConfig failed: %v", err)
		}

		out := captureStdout(func() {
			if err := RunAuth([]string{"logout"}); err != nil {
				t.Fatalf("RunAuth logout failed: %v", err)
			}
		})

		if !strings.Contains(out, "Successfully logged out") {
			t.Errorf("expected logout confirmation, got %q", out)
		}
		if strings.Contains(out, "OKF_HUB_API_KEY") {
			t.Errorf("did not expect env notice when OKF_HUB_API_KEY is unset, got %q", out)
		}

		cfg, err := config.LoadConfig()
		if err != nil {
			t.Fatalf("LoadConfig failed: %v", err)
		}
		if cfg.APIKey != "" {
			t.Errorf("expected api_key to be cleared, got %q", cfg.APIKey)
		}
		if cfg.HubHost != "https://hub.example.com" {
			t.Errorf("expected hub_host to be preserved, got %q", cfg.HubHost)
		}
	})

	t.Run("handles missing config gracefully and warns when env var is set", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		t.Setenv("OKF_HUB_API_KEY", "env-token")

		out := captureStdout(func() {
			if err := RunAuth([]string{"logout"}); err != nil {
				t.Fatalf("RunAuth logout failed: %v", err)
			}
		})

		if !strings.Contains(out, "No local credentials found") {
			t.Errorf("expected no local credentials message, got %q", out)
		}
		if !strings.Contains(out, "OKF_HUB_API_KEY") {
			t.Errorf("expected env var notice when OKF_HUB_API_KEY is set, got %q", out)
		}

		// Should not have created a config file when none existed
		configPath, err := config.GetConfigPath()
		if err != nil {
			t.Fatalf("GetConfigPath failed: %v", err)
		}
		if _, err := os.Stat(configPath); !os.IsNotExist(err) {
			t.Errorf("expected config file not to be created on logout when missing, stat err=%v", err)
		}
	})
}

func TestRunAuthSubcommandErrors(t *testing.T) {
	if err := RunAuth(nil); err == nil || !strings.Contains(err.Error(), "login") || !strings.Contains(err.Error(), "logout") || !strings.Contains(err.Error(), "status") {
		t.Fatalf("expected error listing login, logout, status; got %v", err)
	}
	if err := RunAuth([]string{"unknown"}); err == nil || !strings.Contains(err.Error(), "unknown auth subcommand") {
		t.Fatalf("expected unknown auth subcommand error, got %v", err)
	}
}

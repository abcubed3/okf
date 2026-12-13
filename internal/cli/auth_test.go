package cli

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAuthCallbackHandler_Success(t *testing.T) {
	tokenChan := make(chan string, 1)
	errChan := make(chan error, 1)

	handler := newAuthCallbackHandler(tokenChan, errChan)
	req := httptest.NewRequest(http.MethodGet, "/callback?token=test", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d", http.StatusOK, rec.Code)
	}

	gotContentType := rec.Header().Get("Content-Type")
	if gotContentType != "text/html; charset=utf-8" {
		t.Errorf("expected Content-Type %q, got %q", "text/html; charset=utf-8", gotContentType)
	}

	body := rec.Body.String()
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
	case gotToken := <-tokenChan:
		if gotToken != "test" {
			t.Errorf("expected token %q, got %q", "test", gotToken)
		}
	default:
		t.Fatal("expected token to be delivered on tokenChan")
	}

	select {
	case err := <-errChan:
		t.Errorf("unexpected error on errChan: %v", err)
	default:
	}
}

func TestAuthCallbackHandler_MissingToken(t *testing.T) {
	tokenChan := make(chan string, 1)
	errChan := make(chan error, 1)

	handler := newAuthCallbackHandler(tokenChan, errChan)
	req := httptest.NewRequest(http.MethodGet, "/callback", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected status %d, got %d", http.StatusBadRequest, rec.Code)
	}

	select {
	case err := <-errChan:
		if err == nil {
			t.Fatal("expected non-nil error on errChan")
		}
	default:
		t.Fatal("expected error to be delivered on errChan")
	}

	select {
	case gotToken := <-tokenChan:
		t.Errorf("unexpected token on tokenChan: %q", gotToken)
	default:
	}
}

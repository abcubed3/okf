package validator

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/abcubed3/okf/pkg/bundle"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestHubURIValidationAndIndexParseError(t *testing.T) {
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Query().Get("bundle") != "acme/core" {
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Body:       io.NopCloser(strings.NewReader("")),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"concepts":[{"id":"tables/users"}]}`)),
			}, nil
		}),
	}

	b := bundle.NewBundle(t.TempDir())
	b.IndexFiles["index.md"] = &bundle.Concept{
		ID:         "index",
		Path:       "index.md",
		ParseError: "unclosed frontmatter '---' fence",
	}
	b.Concepts["docs/ok"] = &bundle.Concept{
		ID:          "docs/ok",
		Path:        "docs/ok.md",
		Frontmatter: bundle.Frontmatter{Type: "Doc", Title: "OK", Desc: "Desc"},
		Body:        "See [users](hub://acme/core/tables/users.md) and [bad](hub://single) and [missing](hub://acme/core/tables/orders).",
	}

	issues := ValidateBundle(b, Options{Host: "https://hub.example.com", HTTPClient: client})
	var hasIdxErr, hasMalformedErr, hasMissingErr bool
	for _, iss := range issues {
		if iss.Path == "index.md" && iss.Severity == SeverityError && strings.Contains(iss.Message, "unclosed") {
			hasIdxErr = true
		}
		if iss.Severity == SeverityError && strings.Contains(iss.Message, "malformed hub:// URI") {
			hasMalformedErr = true
		}
		if iss.Severity == SeverityError && strings.Contains(iss.Message, "tables/orders") {
			hasMissingErr = true
		}
		if strings.Contains(iss.Message, "tables/users") {
			t.Errorf("valid nested hub:// concept should not fail: %+v", iss)
		}
	}
	if !hasIdxErr || !hasMalformedErr || !hasMissingErr {
		t.Errorf("missing expected issues: idx=%v malformed=%v missing=%v; all=%+v", hasIdxErr, hasMalformedErr, hasMissingErr, issues)
	}

	// Unreachable host should emit SeverityWarning, not SeverityError, for valid hub:// URIs
	offlineClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return nil, errors.New("connection refused")
		}),
	}
	offlineIssues := ValidateBundle(b, Options{Host: "https://hub.example.com", HTTPClient: offlineClient})
	for _, iss := range offlineIssues {
		if strings.Contains(iss.Message, "tables/users") && iss.Severity != SeverityWarning {
			t.Errorf("expected SeverityWarning when hub is unreachable, got %+v", iss)
		}
	}
}

func TestValidatorRemoteFetchPolicyAndSizeLimit(t *testing.T) {
	b := bundle.NewBundle(t.TempDir())
	b.Concepts["docs/ok"] = &bundle.Concept{
		ID:          "docs/ok",
		Path:        "docs/ok.md",
		Frontmatter: bundle.Frontmatter{Type: "Doc", Title: "OK", Desc: "Desc"},
		Body:        "See [users](hub://acme/core/tables/users.md).",
	}

	// 1. Non-loopback http:// must be rejected before calling HTTPClient.Do and must not leak APIKey.
	var called bool
	noCallClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			called = true
			return nil, errors.New("should not dial")
		}),
	}
	secret := "SECRET_VALIDATOR_TOKEN_MARKER"
	issues := ValidateBundle(b, Options{Host: "http://hub.example.invalid", APIKey: secret, HTTPClient: noCallClient})
	if called {
		t.Fatal("expected non-loopback http:// to be rejected before dialing")
	}
	var sawPolicyWarn bool
	for _, iss := range issues {
		if strings.Contains(iss.Message, secret) {
			t.Fatalf("issue message leaked API key: %s", iss.Message)
		}
		if strings.Contains(iss.Message, "https://") {
			sawPolicyWarn = true
		}
	}
	if !sawPolicyWarn {
		t.Errorf("expected https:// policy warning for non-loopback http:// host, got: %+v", issues)
	}

	// 2. Loopback http:// should be accepted.
	loopbackClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"concepts":[{"id":"tables/users"}]}`)),
			}, nil
		}),
	}
	loopbackIssues := ValidateBundle(b, Options{Host: "http://127.0.0.1:8080", HTTPClient: loopbackClient})
	for _, iss := range loopbackIssues {
		if strings.Contains(iss.Message, "tables/users") {
			t.Errorf("expected loopback http:// to resolve valid concept, got: %+v", iss)
		}
	}

	// 3. Oversized response should fail cleanly without OOM.
	oversizedClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			huge := strings.Repeat("x", int(10*1024*1024)+64)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(huge)),
			}, nil
		}),
	}
	oversizedIssues := ValidateBundle(b, Options{Host: "https://hub.example.com", HTTPClient: oversizedClient})
	var sawSizeWarn bool
	for _, iss := range oversizedIssues {
		if strings.Contains(iss.Message, "exceeds maximum allowed size") {
			sawSizeWarn = true
		}
	}
	if !sawSizeWarn {
		t.Errorf("expected oversized response warning, got: %+v", oversizedIssues)
	}
}

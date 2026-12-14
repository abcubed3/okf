package publish

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/abcubed3/okf/pkg/bundle"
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

func createMultiConceptTestBundleDir(t *testing.T, withLinks bool) string {
	t.Helper()
	dir := t.TempDir()
	indexContent := "---\nokf_version: \"0.3\"\ntitle: \"Demo Bundle\"\ndescription: \"Bundle description\"\nid: \"acme/demo\"\n---\n# Demo Bundle\n"
	if err := os.WriteFile(filepath.Join(dir, "index.md"), []byte(indexContent), 0o644); err != nil {
		t.Fatal(err)
	}

	zetaBody := "# Zeta\n"
	alphaBody := "# Alpha\n"
	if withLinks {
		zetaBody += "See [Alpha](alpha.md).\n"
		alphaBody += "See [Middle](middle.md).\n"
	}

	files := map[string]string{
		"zeta.md":   "---\ntype: Concept\ntitle: \"Zeta\"\ndescription: \"Zeta concept\"\nresource: \"res-z\"\n---\n" + zetaBody,
		"middle.md": "---\ntype: Table\ntitle: \"Middle\"\ndescription: \"Middle concept\"\n---\n# Middle\n",
		"alpha.md":  "---\ntype: Concept\ntitle: \"Alpha\"\ndescription: \"Alpha concept\"\n---\n" + alphaBody,
		"broken.md": "---\ntype: [unterminated\n---\n# Broken\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestPublishBundleWithID_PayloadOrderingAndLinks(t *testing.T) {
	dir := createMultiConceptTestBundleDir(t, true)
	var gotMethod, gotPath, gotAuth, gotContentType string
	var gotPayload PublishPayload

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotContentType = r.Header.Get("Content-Type")
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("failed to read request body: %v", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if err := json.Unmarshal(body, &gotPayload); err != nil {
			t.Errorf("failed to unmarshal payload: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	if err := PublishBundleWithID(dir, "", srv.URL, "publish-secret"); err != nil {
		t.Fatalf("PublishBundleWithID failed: %v", err)
	}

	if gotMethod != http.MethodPost {
		t.Errorf("expected POST method, got %q", gotMethod)
	}
	if gotPath != "/api/bundles" {
		t.Errorf("expected path /api/bundles, got %q", gotPath)
	}
	if gotAuth != "Bearer publish-secret" {
		t.Errorf("expected Authorization header %q, got %q", "Bearer publish-secret", gotAuth)
	}
	if gotContentType != "application/json" {
		t.Errorf("expected Content-Type application/json, got %q", gotContentType)
	}

	if gotPayload.Bundle.ID != "acme/demo" {
		t.Errorf("expected bundle ID acme/demo, got %q", gotPayload.Bundle.ID)
	}
	if gotPayload.Bundle.Name != "Demo Bundle" {
		t.Errorf("expected bundle Name %q, got %q", "Demo Bundle", gotPayload.Bundle.Name)
	}
	if gotPayload.Bundle.Description != "Bundle description" {
		t.Errorf("expected bundle Description %q, got %q", "Bundle description", gotPayload.Bundle.Description)
	}

	gotIDs := make([]string, 0, len(gotPayload.Bundle.Concepts))
	for _, c := range gotPayload.Bundle.Concepts {
		gotIDs = append(gotIDs, c.ID)
	}
	wantIDs := []string{"alpha", "middle", "zeta"}
	if !reflect.DeepEqual(gotIDs, wantIDs) {
		t.Errorf("expected sorted concept IDs %v (skipping broken), got %v", wantIDs, gotIDs)
	}

	wantLinks := []GraphEdge{
		{From: "alpha", To: "middle"},
		{From: "zeta", To: "alpha"},
	}
	if !reflect.DeepEqual(gotPayload.Bundle.Links, wantLinks) {
		t.Errorf("expected sorted links %v, got %v", wantLinks, gotPayload.Bundle.Links)
	}
}

func TestPublishBundleWithID_EmptyLinksSerializesAsEmptyArray(t *testing.T) {
	dir := createMultiConceptTestBundleDir(t, false)
	var rawBody []byte

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var err error
		rawBody, err = io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("failed to read request body: %v", err)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	if err := PublishBundleWithID(dir, "acme/demo", srv.URL, "publish-token"); err != nil {
		t.Fatalf("PublishBundleWithID failed: %v", err)
	}
	if !strings.Contains(string(rawBody), `"links":[]`) {
		t.Errorf("expected publish payload with no links to serialize as \"links\":[], got: %s", string(rawBody))
	}
}

func TestPushBundleWithID_PayloadOrderingAndNilLinks(t *testing.T) {
	dir := createMultiConceptTestBundleDir(t, true)
	var gotMethod, gotPath, gotAuth, gotContentType string
	var rawBody []byte
	var gotPayload PublishPayload

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotContentType = r.Header.Get("Content-Type")
		var err error
		rawBody, err = io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("failed to read request body: %v", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if err := json.Unmarshal(rawBody, &gotPayload); err != nil {
			t.Errorf("failed to unmarshal payload: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	if err := PushBundleWithID(dir, "", srv.URL, "push-secret"); err != nil {
		t.Fatalf("PushBundleWithID failed: %v", err)
	}

	if gotMethod != http.MethodPost {
		t.Errorf("expected POST method, got %q", gotMethod)
	}
	if gotPath != "/api/bundles/push" {
		t.Errorf("expected path /api/bundles/push, got %q", gotPath)
	}
	if gotAuth != "Bearer push-secret" {
		t.Errorf("expected Authorization header %q, got %q", "Bearer push-secret", gotAuth)
	}
	if gotContentType != "application/json" {
		t.Errorf("expected Content-Type application/json, got %q", gotContentType)
	}

	if gotPayload.Bundle.ID != "acme/demo" {
		t.Errorf("expected bundle ID acme/demo, got %q", gotPayload.Bundle.ID)
	}
	if gotPayload.Bundle.Name != "acme/demo" {
		t.Errorf("expected push bundle Name %q, got %q", "acme/demo", gotPayload.Bundle.Name)
	}
	if gotPayload.Bundle.Description != "Incremental push for: acme/demo" {
		t.Errorf("expected push bundle Description %q, got %q", "Incremental push for: acme/demo", gotPayload.Bundle.Description)
	}

	gotIDs := make([]string, 0, len(gotPayload.Bundle.Concepts))
	for _, c := range gotPayload.Bundle.Concepts {
		gotIDs = append(gotIDs, c.ID)
	}
	wantIDs := []string{"alpha", "middle", "zeta"}
	if !reflect.DeepEqual(gotIDs, wantIDs) {
		t.Errorf("expected sorted concept IDs %v (skipping broken), got %v", wantIDs, gotIDs)
	}

	if gotPayload.Bundle.Links != nil {
		t.Errorf("expected nil Links for push payload, got %v", gotPayload.Bundle.Links)
	}
	if !strings.Contains(string(rawBody), `"links":null`) {
		t.Errorf("expected push payload to serialize \"links\":null, got: %s", string(rawBody))
	}
}

func TestBuildUploadPayload_SkipsNilAndParseErrorConcepts(t *testing.T) {
	b := &bundle.Bundle{
		Title: "   ",
		Concepts: map[string]*bundle.Concept{
			"zeta":   {Frontmatter: bundle.Frontmatter{Title: "Zeta"}},
			"nilc":   nil,
			"broken": {ParseError: "yaml error"},
			"alpha":  {Frontmatter: bundle.Frontmatter{Title: "Alpha"}},
		},
	}

	for _, tc := range []struct {
		name         string
		mode         uploadMode
		wantDesc     string
		wantNilLinks bool
	}{
		{
			name:         "publish",
			mode:         publishUploadMode,
			wantDesc:     "Published OKF Bundle: acme/demo",
			wantNilLinks: false,
		},
		{
			name:         "push",
			mode:         pushUploadMode,
			wantDesc:     "Incremental push for: acme/demo",
			wantNilLinks: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := buildUploadPayload(b, "acme/demo", tc.mode)
			if payload.Bundle.Name != "acme/demo" {
				t.Errorf("expected fallback Name acme/demo, got %q", payload.Bundle.Name)
			}
			if payload.Bundle.Description != tc.wantDesc {
				t.Errorf("expected Description %q, got %q", tc.wantDesc, payload.Bundle.Description)
			}
			gotIDs := make([]string, 0, len(payload.Bundle.Concepts))
			for _, c := range payload.Bundle.Concepts {
				gotIDs = append(gotIDs, c.ID)
			}
			wantIDs := []string{"alpha", "zeta"}
			if !reflect.DeepEqual(gotIDs, wantIDs) {
				t.Errorf("expected concept IDs %v, got %v", wantIDs, gotIDs)
			}
			if tc.wantNilLinks && payload.Bundle.Links != nil {
				t.Errorf("expected nil Links, got %v", payload.Bundle.Links)
			}
			if !tc.wantNilLinks && payload.Bundle.Links == nil {
				t.Errorf("expected non-nil Links slice, got nil")
			}
		})
	}
}

func TestPushBundleWithID_RejectsNonLoopbackHTTP(t *testing.T) {
	dir := createTestBundleDir(t)
	secret := "SECRET_PUSH_TOKEN_MARKER"

	err := PushBundleWithID(dir, "acme/demo", "http://hub.example.invalid", secret)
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

func TestUploadEndpoints_Non2xxErrorFormatting(t *testing.T) {
	dir := createTestBundleDir(t)

	uploaders := []struct {
		name string
		fn   func(host string) error
	}{
		{
			name: "publish",
			fn: func(host string) error {
				return PublishBundleWithID(dir, "acme/demo", host, "token")
			},
		},
		{
			name: "push",
			fn: func(host string) error {
				return PushBundleWithID(dir, "acme/demo", host, "token")
			},
		},
	}

	responses := []struct {
		name       string
		statusCode int
		body       string
		wantErr    string
	}{
		{
			name:       "with_body",
			statusCode: http.StatusUnauthorized,
			body:       "invalid api key",
			wantErr:    "server returned error 401: invalid api key",
		},
		{
			name:       "empty_body",
			statusCode: http.StatusInternalServerError,
			body:       "",
			wantErr:    "server returned error code: 500",
		},
	}

	for _, u := range uploaders {
		for _, respCase := range responses {
			t.Run(u.name+"/"+respCase.name, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.WriteHeader(respCase.statusCode)
					if respCase.body != "" {
						_, _ = w.Write([]byte(respCase.body))
					}
				}))
				defer srv.Close()

				err := u.fn(srv.URL)
				if err == nil {
					t.Fatalf("expected error for HTTP %d, got nil", respCase.statusCode)
				}
				if err.Error() != respCase.wantErr {
					t.Errorf("expected error %q, got %q", respCase.wantErr, err.Error())
				}
			})
		}
	}
}

func TestPushBundleWithID_BoundsOversizedErrorBody(t *testing.T) {
	dir := createTestBundleDir(t)
	oversized := strings.Repeat("E", int(hubclient.MaxErrorBodyBytes)+4096)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(oversized))
	}))
	defer srv.Close()

	err := PushBundleWithID(dir, "acme/demo", srv.URL, "loopback-token")
	if err == nil {
		t.Fatal("expected error for HTTP 502 response, got nil")
	}
	if int64(len(err.Error())) > hubclient.MaxErrorBodyBytes+128 {
		t.Errorf("expected bounded error message, got length %d", len(err.Error()))
	}
}

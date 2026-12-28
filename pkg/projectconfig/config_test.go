package projectconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiscover_FindsUpToRepoRootAndStopsAtGit(t *testing.T) {
	outer := t.TempDir()
	// Place an okf.yaml above the git repo root — Discover must NOT cross .git boundary.
	if err := os.WriteFile(filepath.Join(outer, "okf.yaml"), []byte("bundle: outer\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	repo := filepath.Join(outer, "repo")
	nested := filepath.Join(repo, "a", "b")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}

	// No okf.yaml inside repo -> must stop at .git and return ""
	found, err := Discover(nested)
	if err != nil {
		t.Fatalf("Discover returned error: %v", err)
	}
	if found != "" {
		t.Fatalf("expected Discover to stop at .git boundary, but found %q", found)
	}

	// Place okf.yaml at repo root -> Discover from nested dir must find it
	repoCfg := filepath.Join(repo, "okf.yaml")
	if err := os.WriteFile(repoCfg, []byte("bundle: ./knowledge\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	found, err = Discover(nested)
	if err != nil {
		t.Fatalf("Discover returned error: %v", err)
	}
	if found != repoCfg {
		t.Fatalf("Discover(%q) = %q, want %q", nested, found, repoCfg)
	}
}

func TestDiscover_FindsUpToRepoRootAndStopsAtJJ(t *testing.T) {
	outer := t.TempDir()
	// Place an okf.yaml above the jj repo root — Discover must NOT cross .jj boundary.
	if err := os.WriteFile(filepath.Join(outer, "okf.yaml"), []byte("bundle: outer\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	repo := filepath.Join(outer, "repo")
	nested := filepath.Join(repo, "a", "b")
	if err := os.MkdirAll(filepath.Join(repo, ".jj"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}

	// No okf.yaml inside repo -> must stop at .jj and return ""
	found, err := Discover(nested)
	if err != nil {
		t.Fatalf("Discover returned error: %v", err)
	}
	if found != "" {
		t.Fatalf("expected Discover to stop at .jj boundary, but found %q", found)
	}

	// Place okf.yaml at repo root -> Discover from nested dir must find it
	repoCfg := filepath.Join(repo, "okf.yaml")
	if err := os.WriteFile(repoCfg, []byte("bundle: ./knowledge\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	found, err = Discover(nested)
	if err != nil {
		t.Fatalf("Discover returned error: %v", err)
	}
	if found != repoCfg {
		t.Fatalf("Discover(%q) = %q, want %q", nested, found, repoCfg)
	}
}

func TestLoadFile_FullSchemaAndParseOptions(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "okf.yaml")
	content := `
bundle: ./knowledge
ignore:
  use_gitignore: false
  use_okfignore: true
  patterns:
    - "vendor/"
    - "*.draft.md"
lint:
  strict: true
  host: "https://hub.example.com"
assemble:
  depth: 3
  max_tokens: 4096
  max_chars: 0
  token_encoding: cl100k_base
  direction: bidirectional
  format: markdown
  monitor: true
doc:
  output: ./build/docs
  host: 0.0.0.0
  port: 9090
  no_open: true
  no_watch: true
connectors:
  google_drive:
    type: google_drive
    folder_id: "abc"
    resolve_linked_resources: true
`
	if err := os.WriteFile(cfgPath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(dir, cfgPath)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	if cfg.Path != cfgPath {
		t.Errorf("Path = %q, want %q", cfg.Path, cfgPath)
	}
	if cfg.Bundle != "./knowledge" {
		t.Errorf("Bundle = %q, want ./knowledge", cfg.Bundle)
	}
	if got := cfg.ResolvePath(cfg.Bundle); got != filepath.Join(dir, "knowledge") {
		t.Errorf("ResolvePath(bundle) = %q, want %q", got, filepath.Join(dir, "knowledge"))
	}

	opts := cfg.ParseOptions()
	if opts.UseGitignore {
		t.Errorf("expected UseGitignore=false")
	}
	if !opts.UseOKFIgnore {
		t.Errorf("expected UseOKFIgnore=true")
	}
	if len(opts.IgnorePatterns) != 2 || opts.IgnorePatterns[0] != "vendor/" || opts.IgnorePatterns[1] != "*.draft.md" {
		t.Errorf("unexpected IgnorePatterns: %v", opts.IgnorePatterns)
	}

	if cfg.Lint.Strict == nil || !*cfg.Lint.Strict {
		t.Errorf("expected lint.strict=true")
	}
	if cfg.Lint.Host != "https://hub.example.com" {
		t.Errorf("lint.host = %q", cfg.Lint.Host)
	}

	if cfg.Assemble.Depth == nil || *cfg.Assemble.Depth != 3 {
		t.Errorf("expected assemble.depth=3")
	}
	if cfg.Assemble.MaxTokens == nil || *cfg.Assemble.MaxTokens != 4096 {
		t.Errorf("expected assemble.max_tokens=4096")
	}
	if cfg.Assemble.MaxChars == nil || *cfg.Assemble.MaxChars != 0 {
		t.Errorf("expected assemble.max_chars=0")
	}
	if cfg.Assemble.TokenEncoding != "cl100k_base" || cfg.Assemble.Direction != "bidirectional" || cfg.Assemble.Format != "markdown" {
		t.Errorf("unexpected assemble string fields: %+v", cfg.Assemble)
	}
	if cfg.Assemble.Monitor == nil || !*cfg.Assemble.Monitor {
		t.Errorf("expected assemble.monitor=true")
	}

	if cfg.Doc.Output != "./build/docs" || cfg.Doc.Host != "0.0.0.0" {
		t.Errorf("unexpected doc string fields: %+v", cfg.Doc)
	}
	if cfg.Doc.Port == nil || *cfg.Doc.Port != 9090 {
		t.Errorf("expected doc.port=9090")
	}
	if cfg.Doc.NoOpen == nil || !*cfg.Doc.NoOpen || cfg.Doc.NoWatch == nil || !*cfg.Doc.NoWatch {
		t.Errorf("expected doc.no_open=true and doc.no_watch=true")
	}
}

func TestLoadFile_InvalidYAMLAndTypeErrorsNamePath(t *testing.T) {
	dir := t.TempDir()

	badSyntax := filepath.Join(dir, "bad_syntax.yaml")
	if err := os.WriteFile(badSyntax, []byte("lint: [unclosed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFile(badSyntax); err == nil || !strings.Contains(err.Error(), badSyntax) {
		t.Errorf("expected syntax error naming %q, got %v", badSyntax, err)
	}

	badType := filepath.Join(dir, "bad_type.yaml")
	if err := os.WriteFile(badType, []byte("doc:\n  port: not-a-number\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFile(badType); err == nil || !strings.Contains(err.Error(), badType) {
		t.Errorf("expected type error naming %q, got %v", badType, err)
	}

	missing := filepath.Join(dir, "missing.yaml")
	if _, err := Load(dir, missing); err == nil || !strings.Contains(err.Error(), missing) {
		t.Errorf("expected missing explicit config error naming %q, got %v", missing, err)
	}
}

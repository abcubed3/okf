package scaffold

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/abcubed3/okf/pkg/parser"
	"github.com/abcubed3/okf/pkg/sync"
	"github.com/abcubed3/okf/pkg/validator"
)

func TestInit_AllTemplatesValidV03(t *testing.T) {
	now := time.Now().UTC()
	wantDate := now.Format("2006-01-02")

	for _, tmpl := range ValidTemplates() {
		t.Run(tmpl, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), tmpl)

			res, err := Init(Options{
				Dir:      dir,
				Template: tmpl,
				Now:      now,
			})
			if err != nil {
				t.Fatalf("Init(%q) failed: %v", tmpl, err)
			}
			if len(res.Files) < 3 {
				t.Fatalf("expected at least 3 files for template %q, got %v", tmpl, res.Files)
			}

			b, err := parser.ParseBundle(context.Background(), dir)
			if err != nil {
				t.Fatalf("ParseBundle failed for %q: %v", tmpl, err)
			}

			issues := validator.ValidateBundle(b, validator.Options{})
			if len(issues) > 0 {
				for _, issue := range issues {
					t.Errorf("[%s] %s: %s", issue.Severity, issue.Path, issue.Message)
				}
				t.Fatalf("expected 0 validation issues for template %q, got %d", tmpl, len(issues))
			}

			// Verify root index.md requirements.
			idx, ok := b.IndexFiles["index.md"]
			if !ok || idx == nil {
				t.Fatalf("expected root index.md in parsed bundle")
			}
			if idx.Frontmatter.OKFVersion != "0.3" {
				t.Errorf("expected okf_version 0.3, got %q", idx.Frontmatter.OKFVersion)
			}
			if strings.TrimSpace(idx.Frontmatter.Type) != "" {
				t.Errorf("expected root index.md to omit type field, got %q", idx.Frontmatter.Type)
			}
			if strings.TrimSpace(idx.Frontmatter.Title) == "" {
				t.Errorf("expected non-empty index.md title")
			}
			if strings.TrimSpace(idx.Frontmatter.Desc) == "" {
				t.Errorf("expected non-empty index.md description")
			}
			if idx.Frontmatter.License != "Apache-2.0" {
				t.Errorf("expected default license Apache-2.0, got %q", idx.Frontmatter.License)
			}

			// Verify log.md requirements.
			lg, ok := b.LogFiles["log.md"]
			if !ok || lg == nil {
				t.Fatalf("expected log.md in parsed bundle")
			}
			if lg.HasFrontmatter {
				t.Errorf("expected log.md to have no YAML frontmatter")
			}
			wantHeading := "## " + wantDate
			if !strings.Contains(lg.Body, wantHeading) {
				t.Errorf("expected log.md to contain %q, got:\n%s", wantHeading, lg.Body)
			}

			// Verify concepts have required fields and v0.3 trust metadata.
			if len(b.Concepts) == 0 {
				t.Fatalf("expected at least 1 concept in template %q", tmpl)
			}
			for _, c := range b.Concepts {
				if strings.TrimSpace(c.Frontmatter.Type) == "" {
					t.Errorf("%s: missing type", c.Path)
				}
				if strings.TrimSpace(c.Frontmatter.Title) == "" {
					t.Errorf("%s: missing title", c.Path)
				}
				if strings.TrimSpace(c.Frontmatter.Desc) == "" {
					t.Errorf("%s: missing description", c.Path)
				}
				if c.Frontmatter.Status != "stable" {
					t.Errorf("%s: expected status 'stable', got %q", c.Path, c.Frontmatter.Status)
				}
				if c.Frontmatter.StaleAfter == "" {
					t.Errorf("%s: expected non-empty stale_after", c.Path)
				}
				if len(c.Frontmatter.Sources) == 0 {
					t.Errorf("%s: expected provenance sources", c.Path)
				}
				if c.Frontmatter.Generated == nil || c.Frontmatter.Generated.By == "" || c.Frontmatter.Generated.At == "" {
					t.Errorf("%s: expected generated actor and timestamp", c.Path)
				}
			}
		})
	}
}

func TestInit_CustomMetadataAndYAMLQuoting(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "custom")
	customTitle := `Acme: "Core" Knowledge`
	customDesc := `Internal docs: schemas & "metrics"`
	customLicense := "MIT"

	if _, err := Init(Options{
		Dir:         dir,
		Title:       customTitle,
		Description: customDesc,
		License:     customLicense,
	}); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	b, err := parser.ParseBundle(context.Background(), dir)
	if err != nil {
		t.Fatalf("ParseBundle failed: %v", err)
	}
	if issues := validator.ValidateBundle(b, validator.Options{}); len(issues) > 0 {
		t.Fatalf("expected 0 validation issues, got %+v", issues)
	}

	idx := b.IndexFiles["index.md"]
	if idx.Frontmatter.Title != customTitle {
		t.Errorf("title = %q, want %q", idx.Frontmatter.Title, customTitle)
	}
	if idx.Frontmatter.Desc != customDesc {
		t.Errorf("description = %q, want %q", idx.Frontmatter.Desc, customDesc)
	}
	if idx.Frontmatter.License != customLicense {
		t.Errorf("license = %q, want %q", idx.Frontmatter.License, customLicense)
	}
}

func TestInit_WithConfigParsesCleanly(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "with-cfg")
	if _, err := Init(Options{
		Dir:        dir,
		Template:   TemplateAnalytics,
		WithConfig: true,
	}); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	cfgPath := filepath.Join(dir, "okf.yaml")
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("failed to read okf.yaml: %v", err)
	}
	content := string(raw)
	for _, want := range []string{"connectors:", "google_drive:", "notion:", "confluence:", "jira:", "git:", "${OKF_NOTION_TOKEN}"} {
		if !strings.Contains(content, want) {
			t.Errorf("expected okf.yaml to contain %q", want)
		}
	}

	cfg, err := sync.LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("sync.LoadConfig failed on generated okf.yaml: %v", err)
	}
	if cfg == nil {
		t.Fatal("expected non-nil Config from sync.LoadConfig")
	}
}

func TestInit_ConfigOnlyLeavesExistingFilesUntouched(t *testing.T) {
	dir := t.TempDir()
	existingIndex := "---\nokf_version: \"0.3\"\ntitle: \"Existing\"\n---\n# Existing\n"
	indexPath := filepath.Join(dir, "index.md")
	if err := os.WriteFile(indexPath, []byte(existingIndex), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := Init(Options{
		Dir:        dir,
		ConfigOnly: true,
	})
	if err != nil {
		t.Fatalf("Init --config-only failed: %v", err)
	}
	if len(res.Files) != 1 || res.Files[0] != "okf.yaml" {
		t.Fatalf("expected only [okf.yaml], got %v", res.Files)
	}

	gotIndex, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotIndex) != existingIndex {
		t.Errorf("index.md was unexpectedly modified")
	}

	if _, err := os.Stat(filepath.Join(dir, "log.md")); !os.IsNotExist(err) {
		t.Errorf("expected log.md not to be created in config-only mode")
	}

	// Second call without --force must fail.
	if _, err := Init(Options{Dir: dir, ConfigOnly: true}); err == nil {
		t.Fatal("expected error overwriting existing okf.yaml without --force")
	}

	// With --force it must succeed.
	if _, err := Init(Options{Dir: dir, ConfigOnly: true, Force: true}); err != nil {
		t.Fatalf("expected --force to overwrite okf.yaml, got %v", err)
	}
}

func TestInit_WithGitignore(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "with-gi")
	if _, err := Init(Options{
		Dir:           dir,
		WithGitignore: true,
	}); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(dir, ".gitignore"))
	if err != nil {
		t.Fatalf("failed to read .gitignore: %v", err)
	}
	content := string(raw)
	for _, entry := range []string{".okf/", ".env", "docs/"} {
		if !strings.Contains(content, entry) {
			t.Errorf("expected .gitignore to contain %q, got:\n%s", entry, content)
		}
	}
}

func TestInit_RefusesOverwriteWithoutForceAndNoPartialWrites(t *testing.T) {
	dir := t.TempDir()
	original := "custom existing index\n"
	indexPath := filepath.Join(dir, "index.md")
	if err := os.WriteFile(indexPath, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := Init(Options{
		Dir:           dir,
		Template:      TemplateMinimal,
		WithConfig:    true,
		WithGitignore: true,
	})
	if err == nil {
		t.Fatal("expected error when index.md already exists without --force")
	}
	if !strings.Contains(err.Error(), "index.md") {
		t.Errorf("expected error to mention index.md, got: %v", err)
	}

	// Verify existing file untouched.
	got, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != original {
		t.Errorf("existing index.md was modified on conflict")
	}

	// Verify no sibling files were partially written.
	for _, rel := range []string{"log.md", "okf.yaml", ".gitignore", "concepts/overview.md"} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(rel))); !os.IsNotExist(err) {
			t.Errorf("unexpected partial write of %s on conflict", rel)
		}
	}

	// With Force: true, all files are written cleanly.
	if _, err := Init(Options{
		Dir:           dir,
		Template:      TemplateMinimal,
		WithConfig:    true,
		WithGitignore: true,
		Force:         true,
	}); err != nil {
		t.Fatalf("Init with Force failed: %v", err)
	}
}

func TestInit_InvalidTemplate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "bad")
	_, err := Init(Options{
		Dir:      dir,
		Template: "nonexistent",
	})
	if err == nil {
		t.Fatal("expected error for invalid template, got nil")
	}
	if !strings.Contains(err.Error(), "unknown template") {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestInit_TargetPathIsFile(t *testing.T) {
	filePath := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(filePath, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Init(Options{Dir: filePath}); err == nil {
		t.Fatal("expected error when target path is a regular file")
	}
}

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/abcubed3/okf/pkg/scaffold"
	"github.com/abcubed3/okf/pkg/sync"
)

func TestExecute_HelpListsInit(t *testing.T) {
	out := captureStdout(func() {
		if err := Execute([]string{"help"}, "1.0", "abc", "2026"); err != nil {
			t.Errorf("expected nil error for help, got %v", err)
		}
	})
	if !strings.Contains(out, "init [path] [flags]") {
		t.Errorf("expected help output to list init subcommand, got:\n%s", out)
	}
}

func TestRunInit_AllTemplatesPassStrictLint(t *testing.T) {
	for _, tmpl := range scaffold.ValidTemplates() {
		t.Run(tmpl, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), tmpl)

			out := captureStdout(func() {
				if err := Execute([]string{"init", dir, "--template", tmpl}, "dev", "none", "unknown"); err != nil {
					t.Fatalf("okf init (%s) failed: %v", tmpl, err)
				}
			})
			if !strings.Contains(out, "okf lint") || !strings.Contains(out, "--strict") {
				t.Errorf("expected init output to suggest okf lint --strict, got:\n%s", out)
			}

			if err := RunLint([]string{"--strict", dir}); err != nil {
				t.Fatalf("okf lint --strict failed for template %q: %v", tmpl, err)
			}
		})
	}
}

func TestRunInit_FlagsBeforeOrAfterDir(t *testing.T) {
	dir1 := filepath.Join(t.TempDir(), "after")
	if err := RunInit([]string{dir1, "--template", "analytics", "--with-config", "--with-gitignore"}); err != nil {
		t.Fatalf("RunInit with flags after dir failed: %v", err)
	}
	if err := RunLint([]string{"--strict", dir1}); err != nil {
		t.Fatalf("RunLint --strict failed on dir1: %v", err)
	}
	if _, err := sync.LoadConfig(filepath.Join(dir1, "okf.yaml")); err != nil {
		t.Fatalf("LoadConfig failed on dir1/okf.yaml: %v", err)
	}

	gi, err := os.ReadFile(filepath.Join(dir1, ".gitignore"))
	if err != nil {
		t.Fatalf("expected .gitignore in dir1: %v", err)
	}
	for _, entry := range []string{".okf/", ".env", "docs/"} {
		if !strings.Contains(string(gi), entry) {
			t.Errorf("expected .gitignore to contain %q", entry)
		}
	}

	dir2 := filepath.Join(t.TempDir(), "before")
	if err := RunInit([]string{"--template", "service", "--title", "Payments Service", dir2}); err != nil {
		t.Fatalf("RunInit with flags before dir failed: %v", err)
	}
	if err := RunLint([]string{"--strict", dir2}); err != nil {
		t.Fatalf("RunLint --strict failed on dir2: %v", err)
	}
	idx, err := os.ReadFile(filepath.Join(dir2, "index.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(idx), `title: "Payments Service"`) {
		t.Errorf("expected custom title in index.md, got:\n%s", string(idx))
	}
}

func TestRunInit_ExistingIndexErrorAndForce(t *testing.T) {
	dir := t.TempDir()
	indexPath := filepath.Join(dir, "index.md")
	orig := "original index content\n"
	if err := os.WriteFile(indexPath, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := RunInit([]string{dir}); err == nil {
		t.Fatal("expected error when index.md exists without --force")
	}
	got, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != orig {
		t.Fatalf("index.md was modified despite error")
	}

	if err := RunInit([]string{dir, "--force"}); err != nil {
		t.Fatalf("RunInit with --force failed: %v", err)
	}
	if err := RunLint([]string{"--strict", dir}); err != nil {
		t.Fatalf("RunLint --strict after --force failed: %v", err)
	}
}

func TestRunInit_ConfigOnly(t *testing.T) {
	dir := t.TempDir()
	existing := "# Existing\n"
	if err := os.WriteFile(filepath.Join(dir, "index.md"), []byte(existing), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := RunInit([]string{dir, "--config-only"}); err != nil {
		t.Fatalf("RunInit --config-only failed: %v", err)
	}
	if _, err := sync.LoadConfig(filepath.Join(dir, "okf.yaml")); err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "index.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != existing {
		t.Errorf("index.md was unexpectedly modified by --config-only")
	}
	if _, err := os.Stat(filepath.Join(dir, "log.md")); !os.IsNotExist(err) {
		t.Errorf("log.md should not be created by --config-only")
	}
}

func TestRunInit_HelpAndErrors(t *testing.T) {
	out := captureStdout(func() {
		if err := RunInit([]string{"--help"}); err != nil {
			t.Errorf("expected nil error for --help, got %v", err)
		}
	})
	if !strings.Contains(out, "Usage: okf init") {
		t.Errorf("expected init usage text, got:\n%s", out)
	}

	if err := RunInit([]string{"dir1", "dir2"}); err == nil {
		t.Errorf("expected error for multiple positional directories")
	}
	if err := RunInit([]string{"--unknown-flag"}); err == nil {
		t.Errorf("expected error for unknown flag")
	}
}

package cli

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/abcubed3/okf/pkg/parser"
	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/object"
)

func TestRunDiff_MissingArgs(t *testing.T) {
	err := RunDiff([]string{"only-one-path"})
	if err == nil {
		t.Errorf("Expected error for missing paths, got nil")
	}
	if !strings.Contains(err.Error(), "two bundle paths are required") {
		t.Errorf("Expected missing paths error, got %v", err)
	}
}

func TestRunDiff_Help(t *testing.T) {
	cases := [][]string{
		{"--help"},
		{"-h"},
		{"only-one-path", "--help"},
	}

	for _, args := range cases {
		err := RunDiff(args)
		if !errors.Is(err, flag.ErrHelp) {
			t.Errorf("RunDiff(%v) = %v, want flag.ErrHelp", args, err)
		}

		execArgs := append([]string{"diff"}, args...)
		if err := Execute(execArgs, "1.0", "abc", "2026"); err != nil {
			t.Errorf("Execute(%v) = %v, want nil", execArgs, err)
		}
	}
}

func TestRunDiff_UnknownFlag(t *testing.T) {
	err := RunDiff([]string{"--unknown-flag"})
	if err == nil {
		t.Fatal("Expected error for unknown flag, got nil")
	}
	if errors.Is(err, flag.ErrHelp) {
		t.Errorf("Expected non-ErrHelp error for unknown flag, got %v", err)
	}
}

func TestRunMerge_MissingArgs(t *testing.T) {
	err := RunMerge([]string{"only-one-path"})
	if err == nil {
		t.Errorf("Expected error for missing paths, got nil")
	}
	if !strings.Contains(err.Error(), "two bundle paths are required") {
		t.Errorf("Expected missing paths error, got %v", err)
	}
}

func writeMergeTestBundle(t *testing.T, dir string, concepts map[string]string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatalf("failed to create bundle dir %q: %v", dir, err)
	}
	for relPath, content := range concepts {
		fullPath := filepath.Join(dir, relPath)
		if err := os.MkdirAll(filepath.Dir(fullPath), 0755); err != nil {
			t.Fatalf("failed to create parent dir for %q: %v", fullPath, err)
		}
		if err := os.WriteFile(fullPath, []byte(content), 0644); err != nil {
			t.Fatalf("failed to write concept %q: %v", fullPath, err)
		}
	}
}

func TestRunMerge_NewLocalOutputDir(t *testing.T) {
	base := t.TempDir()
	sourceDir := filepath.Join(base, "source")
	targetDir := filepath.Join(base, "target")
	outDir := filepath.Join(base, "nested", "merged-out")

	writeMergeTestBundle(t, sourceDir, map[string]string{
		"concepts/alpha.md": "---\ntype: Concept\n---\n# Alpha\nSource alpha.\n",
	})
	writeMergeTestBundle(t, targetDir, map[string]string{
		"concepts/beta.md": "---\ntype: Concept\n---\n# Beta\nTarget beta.\n",
	})

	if err := RunMerge([]string{sourceDir, targetDir, "--output", outDir}); err != nil {
		t.Fatalf("RunMerge into new local output dir failed: %v", err)
	}

	merged, err := parser.ParseBundle(t.Context(), outDir)
	if err != nil {
		t.Fatalf("failed to parse merged output bundle %q: %v", outDir, err)
	}
	if _, ok := merged.Concepts["concepts/alpha"]; !ok {
		t.Errorf("expected concepts/alpha in merged bundle, got keys: %v", merged.Concepts)
	}
	if _, ok := merged.Concepts["concepts/beta"]; !ok {
		t.Errorf("expected concepts/beta in merged bundle, got keys: %v", merged.Concepts)
	}
}

func TestRunMerge_DefaultInPlaceLocal(t *testing.T) {
	base := t.TempDir()
	sourceDir := filepath.Join(base, "source")
	targetDir := filepath.Join(base, "target")

	writeMergeTestBundle(t, sourceDir, map[string]string{
		"concepts/alpha.md": "---\ntype: Concept\n---\n# Alpha\nSource alpha.\n",
	})
	writeMergeTestBundle(t, targetDir, map[string]string{
		"concepts/beta.md": "---\ntype: Concept\n---\n# Beta\nTarget beta.\n",
	})

	if err := RunMerge([]string{sourceDir, targetDir}); err != nil {
		t.Fatalf("RunMerge in-place failed: %v", err)
	}

	merged, err := parser.ParseBundle(t.Context(), sourceDir)
	if err != nil {
		t.Fatalf("failed to parse in-place merged bundle %q: %v", sourceDir, err)
	}
	if _, ok := merged.Concepts["concepts/alpha"]; !ok {
		t.Errorf("expected concepts/alpha in source bundle, got keys: %v", merged.Concepts)
	}
	if _, ok := merged.Concepts["concepts/beta"]; !ok {
		t.Errorf("expected concepts/beta in source bundle, got keys: %v", merged.Concepts)
	}
}

func TestRunMerge_RemoteSourceWithoutOutput(t *testing.T) {
	cases := []string{
		"https://github.com/example/source.git",
		"git@github.com:example/source.git",
		"/tmp/nonexistent-source.git",
	}

	for _, sourceURL := range cases {
		err := RunMerge([]string{sourceURL, "/tmp/nonexistent-target"})
		if err == nil {
			t.Fatalf("RunMerge(%q, ...) = nil, want error", sourceURL)
		}
		if !strings.Contains(err.Error(), "remote Git URL") || !strings.Contains(err.Error(), "--output") {
			t.Errorf("RunMerge(%q, ...) error = %q, want message mentioning remote Git URL and --output", sourceURL, err.Error())
		}
	}
}

func TestRunMerge_RemoteOutputURL(t *testing.T) {
	cases := []string{
		"https://github.com/example/out.git",
		"git@github.com:example/out.git",
		"ssh://git@example.com/out",
		"/tmp/merged-out.git",
	}

	for _, outURL := range cases {
		err := RunMerge([]string{"/tmp/nonexistent-source", "/tmp/nonexistent-target", "--output", outURL})
		if err == nil {
			t.Fatalf("RunMerge(..., --output %q) = nil, want error", outURL)
		}
		if !strings.Contains(err.Error(), "remote Git URL") || !strings.Contains(err.Error(), "--output") {
			t.Errorf("RunMerge(..., --output %q) error = %q, want message mentioning remote Git URL and --output", outURL, err.Error())
		}
	}
}

func TestRunMerge_OutputIsRegularFile(t *testing.T) {
	base := t.TempDir()
	sourceDir := filepath.Join(base, "source")
	targetDir := filepath.Join(base, "target")
	fileOut := filepath.Join(base, "not-a-dir")

	writeMergeTestBundle(t, sourceDir, map[string]string{
		"concepts/alpha.md": "---\ntype: Concept\n---\n# Alpha\nSource alpha.\n",
	})
	writeMergeTestBundle(t, targetDir, map[string]string{
		"concepts/beta.md": "---\ntype: Concept\n---\n# Beta\nTarget beta.\n",
	})
	if err := os.WriteFile(fileOut, []byte("existing file"), 0644); err != nil {
		t.Fatalf("failed to create regular file %q: %v", fileOut, err)
	}

	err := RunMerge([]string{sourceDir, targetDir, "--output", fileOut})
	if err == nil {
		t.Fatalf("RunMerge with regular file --output = nil, want error")
	}
	if !strings.Contains(err.Error(), "failed to write merged bundle") {
		t.Errorf("expected write bundle error, got %v", err)
	}
}

func TestRunMerge_RemoteGitSourceWithLocalOutput(t *testing.T) {
	base := t.TempDir()
	// Suffix with .git so parser.IsGitURL treats it as a Git repository URL
	// while go-git can clone it locally without network access.
	gitSourceDir := filepath.Join(base, "source.git")
	targetDir := filepath.Join(base, "target")
	outDir := filepath.Join(base, "merged-from-git")

	repo, err := git.PlainInit(gitSourceDir, false)
	if err != nil {
		t.Fatalf("failed to init git repo %q: %v", gitSourceDir, err)
	}
	writeMergeTestBundle(t, gitSourceDir, map[string]string{
		"concepts/alpha.md": "---\ntype: Concept\n---\n# Alpha\nRemote alpha.\n",
	})
	wt, err := repo.Worktree()
	if err != nil {
		t.Fatalf("failed to get worktree: %v", err)
	}
	if _, err := wt.Add("concepts/alpha.md"); err != nil {
		t.Fatalf("failed to stage file: %v", err)
	}
	if _, err := wt.Commit("initial commit", &git.CommitOptions{
		Author: &object.Signature{
			Name:  "Test",
			Email: "test@example.com",
			When:  time.Now(),
		},
	}); err != nil {
		t.Fatalf("failed to commit: %v", err)
	}

	writeMergeTestBundle(t, targetDir, map[string]string{
		"concepts/beta.md": "---\ntype: Concept\n---\n# Beta\nTarget beta.\n",
	})

	if err := RunMerge([]string{gitSourceDir, targetDir, "--output", outDir}); err != nil {
		t.Fatalf("RunMerge with git source and local --output failed: %v", err)
	}

	merged, err := parser.ParseBundle(t.Context(), outDir)
	if err != nil {
		t.Fatalf("failed to parse merged output bundle %q: %v", outDir, err)
	}
	if _, ok := merged.Concepts["concepts/alpha"]; !ok {
		t.Errorf("expected concepts/alpha in merged bundle, got keys: %v", merged.Concepts)
	}
	if _, ok := merged.Concepts["concepts/beta"]; !ok {
		t.Errorf("expected concepts/beta in merged bundle, got keys: %v", merged.Concepts)
	}
}

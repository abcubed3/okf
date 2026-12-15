package parser

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func writeTestConcept(t *testing.T, root, relPath, title string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", full, err)
	}
	content := "---\ntype: Concept\ntitle: " + title + "\ndescription: Test concept\n---\n# " + title + "\n"
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
}

func writeTestFile(t *testing.T, root, relPath, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", full, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
}

func TestParseBundle_GitignoreAndOKFIgnoreWithNegation(t *testing.T) {
	root := t.TempDir()

	writeTestFile(t, root, ".gitignore", "# build output\ndist/\n*.draft.md\n!important.draft.md\n")
	writeTestFile(t, root, ".okfignore", "vendor/\ngenerated/**\n")

	writeTestConcept(t, root, "keep.md", "Keep")
	writeTestConcept(t, root, "notes.draft.md", "Draft Notes")
	writeTestConcept(t, root, "important.draft.md", "Important Draft")
	writeTestConcept(t, root, "dist/output.md", "Dist Output")
	writeTestConcept(t, root, "vendor/lib.md", "Vendor Lib")
	writeTestConcept(t, root, "generated/nested/doc.md", "Generated Doc")

	b, err := ParseBundle(context.Background(), root)
	if err != nil {
		t.Fatalf("ParseBundle failed: %v", err)
	}

	if _, ok := b.Concepts["keep"]; !ok {
		t.Errorf("expected keep concept to be parsed")
	}
	if _, ok := b.Concepts["important.draft"]; !ok {
		t.Errorf("expected negated important.draft.md to be parsed")
	}
	for _, excluded := range []string{"notes.draft", "dist/output", "vendor/lib", "generated/nested/doc"} {
		if _, ok := b.Concepts[excluded]; ok {
			t.Errorf("expected %q to be excluded by ignore rules", excluded)
		}
	}
}

func TestParseBundleWithOptions_OverridesAndCustomPatterns(t *testing.T) {
	root := t.TempDir()

	writeTestFile(t, root, ".gitignore", "ignored_by_git/\n")
	writeTestFile(t, root, ".okfignore", "ignored_by_okf/\n")

	writeTestConcept(t, root, "keep.md", "Keep")
	writeTestConcept(t, root, "ignored_by_git/a.md", "Git Ignored")
	writeTestConcept(t, root, "ignored_by_okf/b.md", "OKF Ignored")
	writeTestConcept(t, root, "custom_skip/c.md", "Custom Skip")

	// Disable .gitignore, keep .okfignore, add custom IgnorePatterns
	opts := DefaultParseOptions()
	opts.UseGitignore = false
	opts.IgnorePatterns = []string{"custom_skip/"}

	b, err := ParseBundleWithOptions(context.Background(), root, opts)
	if err != nil {
		t.Fatalf("ParseBundleWithOptions failed: %v", err)
	}

	if _, ok := b.Concepts["ignored_by_git/a"]; !ok {
		t.Errorf("expected ignored_by_git/a to be included when UseGitignore=false")
	}
	if _, ok := b.Concepts["ignored_by_okf/b"]; ok {
		t.Errorf("expected ignored_by_okf/b to remain excluded when UseOKFIgnore=true")
	}
	if _, ok := b.Concepts["custom_skip/c"]; ok {
		t.Errorf("expected custom_skip/c to be excluded by IgnorePatterns")
	}

	// Disable .okfignore as well
	opts.UseOKFIgnore = false
	b2, err := ParseBundleWithOptions(context.Background(), root, opts)
	if err != nil {
		t.Fatalf("ParseBundleWithOptions failed: %v", err)
	}
	if _, ok := b2.Concepts["ignored_by_okf/b"]; !ok {
		t.Errorf("expected ignored_by_okf/b to be included when UseOKFIgnore=false")
	}
}

func TestParseBundle_NestedIgnoreFiles(t *testing.T) {
	root := t.TempDir()

	writeTestFile(t, root, "sub/.gitignore", "secret.md\n")
	writeTestConcept(t, root, "secret.md", "Root Secret")
	writeTestConcept(t, root, "sub/secret.md", "Sub Secret")
	writeTestConcept(t, root, "sub/public.md", "Sub Public")
	writeTestConcept(t, root, "other/secret.md", "Other Secret")

	b, err := ParseBundle(context.Background(), root)
	if err != nil {
		t.Fatalf("ParseBundle failed: %v", err)
	}

	if _, ok := b.Concepts["secret"]; !ok {
		t.Errorf("expected root secret.md to be parsed")
	}
	if _, ok := b.Concepts["other/secret"]; !ok {
		t.Errorf("expected other/secret.md to be parsed")
	}
	if _, ok := b.Concepts["sub/public"]; !ok {
		t.Errorf("expected sub/public.md to be parsed")
	}
	if _, ok := b.Concepts["sub/secret"]; ok {
		t.Errorf("expected sub/secret.md to be excluded by sub/.gitignore")
	}
}

func TestParseBundle_IgnoreFileSymlinkContainment(t *testing.T) {
	outside := t.TempDir()
	outsideIgnore := filepath.Join(outside, "outside.gitignore")
	if err := os.WriteFile(outsideIgnore, []byte("keep.md\n"), 0o644); err != nil {
		t.Fatalf("write outside ignore: %v", err)
	}

	root := t.TempDir()
	writeTestConcept(t, root, "keep.md", "Keep")
	if err := os.Symlink(outsideIgnore, filepath.Join(root, ".gitignore")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	b, err := ParseBundle(context.Background(), root)
	if err != nil {
		t.Fatalf("ParseBundle failed: %v", err)
	}
	if _, ok := b.Concepts["keep"]; !ok {
		t.Errorf("expected keep.md to be parsed because symlinked .gitignore escaping bundle root must not be read")
	}
}

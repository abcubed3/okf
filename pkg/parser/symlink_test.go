package parser

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseBundleWithOptions_SymlinkContainment(t *testing.T) {
	baseDir := t.TempDir()
	outsideDir := filepath.Join(baseDir, "outside")
	bundleDir := filepath.Join(baseDir, "bundle")
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(bundleDir, "shared"), 0o755); err != nil {
		t.Fatal(err)
	}

	const (
		outsideIndexCanary   = "OUTSIDE_INDEX_SECRET"
		outsideLogCanary     = "OUTSIDE_LOG_SECRET"
		outsideConceptCanary = "OUTSIDE_CONCEPT_SECRET"
	)

	outsideIndex := filepath.Join(outsideDir, "secret_index.md")
	outsideLog := filepath.Join(outsideDir, "secret_log.md")
	outsideConcept := filepath.Join(outsideDir, "secret_concept.md")

	if err := os.WriteFile(outsideIndex, []byte("---\ntitle: "+outsideIndexCanary+"\nokf_version: \"0.3\"\n---\n# "+outsideIndexCanary+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outsideLog, []byte("# Log\n"+outsideLogCanary+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outsideConcept, []byte("---\ntype: Table\ntitle: Leaked\n---\n"+outsideConceptCanary+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Intra-bundle shared concept
	sharedConcept := filepath.Join(bundleDir, "shared", "real_concept.md")
	if err := os.WriteFile(sharedConcept, []byte("---\ntype: Table\ntitle: Shared Table\n---\nShared body\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Escaping symlinks for index.md, log.md, and concept .md
	if err := os.Symlink(outsideIndex, filepath.Join(bundleDir, "index.md")); err != nil {
		t.Skipf("symlinks not supported: %v", err)
	}
	if err := os.Symlink(outsideLog, filepath.Join(bundleDir, "log.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideConcept, filepath.Join(bundleDir, "leaked.md")); err != nil {
		t.Fatal(err)
	}

	// Valid intra-bundle symlinks (relative and absolute)
	if err := os.Symlink(filepath.Join("shared", "real_concept.md"), filepath.Join(bundleDir, "intra_rel.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(sharedConcept, filepath.Join(bundleDir, "intra_abs.md")); err != nil {
		t.Fatal(err)
	}

	// Also test accessing the bundle through a symlinked parent path
	bundleAlias := filepath.Join(baseDir, "bundle_symlink")
	if err := os.Symlink(bundleDir, bundleAlias); err != nil {
		t.Fatal(err)
	}

	for _, root := range []string{bundleDir, bundleAlias} {
		t.Run(filepath.Base(root), func(t *testing.T) {
			b, err := ParseBundle(context.Background(), root)
			if err != nil {
				t.Fatalf("ParseBundle(%q) failed: %v", root, err)
			}

			// Root index.md metadata must NOT be populated from outside file
			if strings.Contains(b.Title, outsideIndexCanary) {
				t.Errorf("bundle Title leaked outside index.md content: %q", b.Title)
			}
			idx, ok := b.IndexFiles["index.md"]
			if !ok || idx.ParseError == "" {
				t.Fatalf("expected ParseError on escaping index.md symlink, got %+v", idx)
			}
			if strings.Contains(idx.Body, outsideIndexCanary) || strings.Contains(idx.ParseError, outsideDir) {
				t.Errorf("escaping index.md leaked content or host path: %+v", idx)
			}

			lg, ok := b.LogFiles["log.md"]
			if !ok || lg.ParseError == "" {
				t.Fatalf("expected ParseError on escaping log.md symlink, got %+v", lg)
			}
			if strings.Contains(lg.Body, outsideLogCanary) || strings.Contains(lg.ParseError, outsideDir) {
				t.Errorf("escaping log.md leaked content or host path: %+v", lg)
			}

			leaked, ok := b.Concepts["leaked"]
			if !ok || leaked.ParseError == "" {
				t.Fatalf("expected ParseError on escaping concept symlink, got %+v", leaked)
			}
			if strings.Contains(leaked.Body, outsideConceptCanary) || strings.Contains(leaked.ParseError, outsideDir) {
				t.Errorf("escaping concept leaked content or host path: %+v", leaked)
			}

			// Valid intra-bundle symlinks must parse cleanly
			for _, id := range []string{"shared/real_concept", "intra_rel", "intra_abs"} {
				c, ok := b.Concepts[id]
				if !ok || c.ParseError != "" || c.Frontmatter.Title != "Shared Table" {
					t.Errorf("expected valid concept %q to parse cleanly, got %+v", id, c)
				}
			}
		})
	}
}

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeCLIFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRunLint_ProjectConfigDefaultsAndOverrides(t *testing.T) {
	dir := t.TempDir()
	// Concept with missing title/description -> triggers lint warnings (not errors)
	writeCLIFile(t, dir, "metric.md", "---\ntype: Metric\n---\n# Metric\n")
	// Broken concept inside ignored directory
	writeCLIFile(t, dir, "vendor/broken.md", "---\ntype: [invalid\n---\n")
	writeCLIFile(t, dir, ".gitignore", "gitignored/\n")
	writeCLIFile(t, dir, "gitignored/broken.md", "---\ntype: [invalid\n---\n")
	writeCLIFile(t, dir, "okf.yaml", `
ignore:
  patterns:
    - "vendor/"
lint:
  strict: true
`)

	// 1. okf.yaml sets strict: true and ignores vendor/ (and .gitignore ignores gitignored/).
	// Expect strict-mode warning failure (not parse error from broken files).
	err := RunLint([]string{dir})
	if err == nil {
		t.Fatal("expected strict mode error from okf.yaml, got nil")
	}
	if !strings.Contains(err.Error(), "strict mode") {
		t.Fatalf("expected strict mode error, got: %v", err)
	}

	// 2. CLI --strict=false overrides okf.yaml lint.strict: true -> passes!
	if err := RunLint([]string{"--strict=false", dir}); err != nil {
		t.Fatalf("expected --strict=false to override okf.yaml, got: %v", err)
	}

	// 3. CLI --no-gitignore disables .gitignore -> gitignored/broken.md is now parsed -> validation error!
	err = RunLint([]string{"--strict=false", "--no-gitignore", dir})
	if err == nil {
		t.Fatal("expected error when --no-gitignore exposes gitignored/broken.md, got nil")
	}

	// 4. CLI --ignore can exclude gitignored/ again even with --no-gitignore
	if err := RunLint([]string{"--strict=false", "--no-gitignore", "--ignore", "gitignored/", dir}); err != nil {
		t.Fatalf("expected --ignore to exclude gitignored/, got: %v", err)
	}

	// 5. Explicit --config with invalid YAML returns error naming the path
	badCfg := filepath.Join(dir, "bad.yaml")
	writeCLIFile(t, dir, "bad.yaml", "lint:\n  strict: not-a-bool\n")
	err = RunLint([]string{"--config", badCfg, dir})
	if err == nil || !strings.Contains(err.Error(), badCfg) {
		t.Fatalf("expected error naming %q, got: %v", badCfg, err)
	}
}

func TestRunAssemble_ProjectConfigDefaultsAndOverrides(t *testing.T) {
	dir := t.TempDir()
	writeCLIFile(t, dir, "alpha.md", `---
type: Concept
title: Alpha
description: Root concept
---
Links to [Beta](beta.md) and [Ignored](vendor/secret.md).
`)
	writeCLIFile(t, dir, "beta.md", `---
type: Concept
title: Beta
description: Second concept
---
Beta body text.
`)
	writeCLIFile(t, dir, "vendor/secret.md", `---
type: Concept
title: Secret
description: Ignored concept
---
Secret body text.
`)
	writeCLIFile(t, dir, "okf.yaml", `
ignore:
  patterns:
    - "vendor/"
assemble:
  depth: 1
  max_tokens: 4000
  token_encoding: cl100k_base
  direction: outbound
  format: markdown
  monitor: true
`)

	// 1. Defaults from okf.yaml: markdown format, monitor enabled on stderr, vendor/ excluded
	stdout, stderr := withCapturedAssembleIO(t)
	if err := RunAssemble([]string{"alpha", "--bundle", dir}); err != nil {
		t.Fatalf("RunAssemble with okf.yaml failed: %v", err)
	}
	if strings.Contains(stdout.String(), "<concept ") {
		t.Errorf("expected markdown format from okf.yaml, got XML:\n%s", stdout.String())
	}
	if !strings.Contains(stdout.String(), "Beta body text.") {
		t.Errorf("expected Beta in output, got:\n%s", stdout.String())
	}
	if strings.Contains(stdout.String(), "Secret body text.") {
		t.Errorf("expected vendor/secret.md to be excluded, got:\n%s", stdout.String())
	}
	if !strings.Contains(stderr.String(), "Token Budget Monitor (Encoding: cl100k_base, Max: 4000)") {
		t.Errorf("expected monitor output with cl100k_base and Max 4000, got:\n%s", stderr.String())
	}

	// 2. CLI flags override okf.yaml: --format=xml, --monitor=false, --depth=0, --max-tokens=500
	stdout2, stderr2 := withCapturedAssembleIO(t)
	if err := RunAssemble([]string{"alpha", "--bundle", dir, "--format=xml", "--monitor=false", "--depth=0"}); err != nil {
		t.Fatalf("RunAssemble with CLI overrides failed: %v", err)
	}
	if !strings.Contains(stdout2.String(), "<concept ") {
		t.Errorf("expected XML format override, got:\n%s", stdout2.String())
	}
	if strings.Contains(stdout2.String(), "Beta body text.") {
		t.Errorf("expected --depth=0 to exclude Beta, got:\n%s", stdout2.String())
	}
	if strings.Contains(stderr2.String(), "Token Budget Monitor") {
		t.Errorf("expected --monitor=false to suppress stderr monitor, got:\n%s", stderr2.String())
	}
}

func TestRunDoc_ProjectConfigDefaultsAndOverrides(t *testing.T) {
	dir := t.TempDir()
	writeCLIFile(t, dir, ".gitignore", "dist/\n")
	writeCLIFile(t, dir, "keep.md", "---\ntype: Concept\ntitle: Keep\ndescription: Kept\n---\n# Keep\n")
	writeCLIFile(t, dir, "dist/ignored.md", "---\ntype: Concept\ntitle: Dist\ndescription: Ignored\n---\n# Dist\n")
	writeCLIFile(t, dir, "extra/skip.md", "---\ntype: Concept\ntitle: Extra\ndescription: Ignored\n---\n# Extra\n")
	writeCLIFile(t, dir, "okf.yaml", `
ignore:
  patterns:
    - "extra/"
doc:
  output: custom-docs
`)

	// 1. RunDoc uses doc.output and ignore.patterns from okf.yaml
	if err := RunDoc([]string{"--bundle", dir}); err != nil {
		t.Fatalf("RunDoc with okf.yaml failed: %v", err)
	}
	customOut := filepath.Join(dir, "custom-docs")
	if _, err := os.Stat(filepath.Join(customOut, "concepts", "keep.json")); err != nil {
		t.Fatalf("expected keep.json in okf.yaml doc.output %q: %v", customOut, err)
	}
	for _, absent := range []string{
		filepath.Join(customOut, "concepts", "dist", "ignored.json"),
		filepath.Join(customOut, "concepts", "extra", "skip.json"),
	} {
		if _, err := os.Stat(absent); !os.IsNotExist(err) {
			t.Errorf("expected %q to be excluded", absent)
		}
	}

	// 2. CLI --output and --no-gitignore override okf.yaml
	overrideOut := t.TempDir()
	if err := RunDoc([]string{"--bundle", dir, "--output", overrideOut, "--no-gitignore"}); err != nil {
		t.Fatalf("RunDoc with CLI overrides failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(overrideOut, "concepts", "dist", "ignored.json")); err != nil {
		t.Errorf("expected --no-gitignore to include dist/ignored.json: %v", err)
	}
	if _, err := os.Stat(filepath.Join(overrideOut, "concepts", "extra", "skip.json")); !os.IsNotExist(err) {
		t.Errorf("expected extra/ from okf.yaml to remain excluded")
	}
}

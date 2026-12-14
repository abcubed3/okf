package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func createTestAssembleBundle(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	conceptA := `---
type: Concept
title: Concept Alpha
description: First test concept
---
This is Concept Alpha linking to [Beta](beta.md).
`
	conceptB := `---
type: Concept
title: Concept Beta
description: Second test concept
---
This is Concept Beta with additional descriptive text for token budgeting verification.
`
	if err := os.WriteFile(filepath.Join(dir, "alpha.md"), []byte(conceptA), 0644); err != nil {
		t.Fatalf("write alpha.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "beta.md"), []byte(conceptB), 0644); err != nil {
		t.Fatalf("write beta.md: %v", err)
	}
	return dir
}

func withCapturedAssembleIO(t *testing.T) (*bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	origOut, origErr := assembleStdout, assembleStderr
	assembleStdout, assembleStderr = &stdout, &stderr
	t.Cleanup(func() {
		assembleStdout, assembleStderr = origOut, origErr
	})
	return &stdout, &stderr
}

func TestRunAssemble_MissingID(t *testing.T) {
	err := RunAssemble([]string{})
	if err == nil {
		t.Errorf("Expected error for missing start Concept ID, got nil")
	}
	if !strings.Contains(err.Error(), "start Concept ID is required") {
		t.Errorf("Expected missing ID error, got %v", err)
	}
}

func TestRunAssemble_InvalidDirection(t *testing.T) {
	err := RunAssemble([]string{"--direction=invalid-dir", "my-concept"})
	if err == nil {
		t.Errorf("Expected error for invalid direction, got nil")
	}
	if !strings.Contains(err.Error(), "invalid direction") {
		t.Errorf("Expected invalid direction error, got %v", err)
	}
}

func TestRunAssemble_PostPositionalFlags(t *testing.T) {
	tmp := t.TempDir()
	concept := `---
type: Metric
title: Revenue
description: Total monthly revenue
---
# Revenue
Monthly revenue definition.
`
	if err := os.WriteFile(filepath.Join(tmp, "revenue.md"), []byte(concept), 0644); err != nil {
		t.Fatal(err)
	}

	// Post-positional value flags (--bundle, --format) must be parsed and honored
	stdout, _ := withCapturedAssembleIO(t)
	if err := RunAssemble([]string{"revenue", "--bundle", tmp, "--format=markdown", "--depth", "1"}); err != nil {
		t.Fatalf("RunAssemble with post-positional flags failed: %v", err)
	}
	if !strings.Contains(stdout.String(), "Monthly revenue definition.") {
		t.Errorf("expected assembled output to contain concept body, got:\n%s", stdout.String())
	}

	// Post-positional invalid flag value must be parsed and rejected
	err := RunAssemble([]string{"revenue", "--bundle", tmp, "--direction", "invalid-dir"})
	if err == nil {
		t.Fatal("expected error for post-positional invalid direction, got nil")
	}
	if !strings.Contains(err.Error(), "invalid direction") {
		t.Errorf("expected invalid direction error, got %v", err)
	}

	// Unknown trailing flag must return a parse error
	err = RunAssemble([]string{"revenue", "--bogus-flag"})
	if err == nil {
		t.Fatal("expected error for unknown trailing flag, got nil")
	}
	if !strings.Contains(err.Error(), "flag provided but not defined") {
		t.Errorf("expected undefined flag error, got %v", err)
	}
}

func TestRunAssemble_UnknownTokenEncoding(t *testing.T) {
	err := RunAssemble([]string{"--token-encoding=bogus_enc", "alpha"})
	if err == nil {
		t.Fatalf("Expected error for unknown token encoding, got nil")
	}
	if !strings.Contains(err.Error(), "unsupported token encoding") {
		t.Errorf("Expected unsupported token encoding error, got %v", err)
	}
}

func TestRunAssemble_MaxTokensEncodingAndMonitor(t *testing.T) {
	bundleDir := createTestAssembleBundle(t)
	stdout, stderr := withCapturedAssembleIO(t)

	err := RunAssemble([]string{
		"--bundle", bundleDir,
		"--max-tokens", "4000",
		"--token-encoding", "cl100k_base",
		"--monitor",
		"alpha",
	})
	if err != nil {
		t.Fatalf("RunAssemble failed: %v", err)
	}
	if !strings.Contains(stdout.String(), `id="alpha"`) || !strings.Contains(stdout.String(), `id="beta"`) {
		t.Errorf("expected stdout to contain alpha and beta concepts, got:\n%s", stdout.String())
	}
	if !strings.Contains(stderr.String(), "Encoding: cl100k_base, Max: 4000") {
		t.Errorf("expected monitor stderr to show encoding and max tokens, got:\n%s", stderr.String())
	}
	if !strings.Contains(stderr.String(), "alpha") || !strings.Contains(stderr.String(), "Total") {
		t.Errorf("expected monitor stderr to show per-node bars and Total, got:\n%s", stderr.String())
	}
}

func TestRunAssemble_OutputFileSuppressesStdout(t *testing.T) {
	bundleDir := createTestAssembleBundle(t)
	outFile := filepath.Join(t.TempDir(), "context.xml")
	stdout, stderr := withCapturedAssembleIO(t)

	err := RunAssemble([]string{
		"--bundle", bundleDir,
		"--max-tokens", "4000",
		"-o", outFile,
		"--monitor",
		"alpha",
	})
	if err != nil {
		t.Fatalf("RunAssemble -o failed: %v", err)
	}
	if stdout.Len() != 0 {
		t.Errorf("expected empty stdout when -o file is specified, got:\n%s", stdout.String())
	}
	if !strings.Contains(stderr.String(), "Encoding: o200k_base") {
		t.Errorf("expected monitor output on stderr, got:\n%s", stderr.String())
	}
	data, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatalf("failed to read output file: %v", err)
	}
	if !strings.Contains(string(data), "<context>") || !strings.Contains(string(data), `id="alpha"`) {
		t.Errorf("unexpected output file content:\n%s", string(data))
	}

	// Explicit -o - writes to stdout
	stdout.Reset()
	stderr.Reset()
	err = RunAssemble([]string{
		"--bundle", bundleDir,
		"--output", "-",
		"alpha",
	})
	if err != nil {
		t.Fatalf("RunAssemble --output - failed: %v", err)
	}
	if !strings.Contains(stdout.String(), `id="alpha"`) {
		t.Errorf("expected stdout when --output - is passed, got:\n%s", stdout.String())
	}
}

func TestRunAssemble_CopySuccessAndMissingToolError(t *testing.T) {
	bundleDir := createTestAssembleBundle(t)
	origGOOS := clipboardGOOS
	origGetenv := clipboardGetenv
	origLookPath := clipboardLookPath
	origRun := clipboardRun
	t.Cleanup(func() {
		clipboardGOOS = origGOOS
		clipboardGetenv = origGetenv
		clipboardLookPath = origLookPath
		clipboardRun = origRun
	})

	// Missing clipboard tools on Linux, macOS, Windows
	for _, tc := range []struct {
		goos string
		want string
	}{
		{goos: "linux", want: "xclip"},
		{goos: "darwin", want: "pbcopy"},
		{goos: "windows", want: "clip.exe"},
	} {
		clipboardGOOS = func() string { return tc.goos }
		clipboardGetenv = func(string) string { return "" }
		clipboardLookPath = func(string) (string, error) { return "", errors.New("not found") }

		_, _ = withCapturedAssembleIO(t)
		err := RunAssemble([]string{
			"--bundle", bundleDir,
			"--copy",
			"alpha",
		})
		if err == nil {
			t.Fatalf("%s: expected error when clipboard tool is missing, got nil", tc.goos)
		}
		if !strings.Contains(err.Error(), "clipboard copy unavailable") || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: expected actionable clipboard error mentioning %q, got: %v", tc.goos, tc.want, err)
		}
	}

	// Successful copy via mocked pbcopy on darwin
	var copiedCmd string
	var copiedText string
	clipboardGOOS = func() string { return "darwin" }
	clipboardLookPath = func(name string) (string, error) {
		if name == "pbcopy" {
			return "/usr/bin/pbcopy", nil
		}
		return "", errors.New("not found")
	}
	clipboardRun = func(name string, args []string, input string) error {
		copiedCmd = name
		copiedText = input
		return nil
	}

	stdout, _ := withCapturedAssembleIO(t)
	err := RunAssemble([]string{
		"--bundle", bundleDir,
		"--token-encoding", "heuristic",
		"--copy",
		"alpha",
	})
	if err != nil {
		t.Fatalf("RunAssemble --copy failed: %v", err)
	}
	if copiedCmd != "pbcopy" {
		t.Errorf("expected pbcopy to be invoked, got %q", copiedCmd)
	}
	if !strings.Contains(copiedText, `id="alpha"`) {
		t.Errorf("expected copied clipboard text to contain assembled concept, got:\n%s", copiedText)
	}
	if !strings.Contains(stdout.String(), `id="alpha"`) {
		t.Errorf("expected stdout output when -o is not set")
	}
}

func TestRunAssemble_MaxCharsBackwardCompatAndDecoupling(t *testing.T) {
	bundleDir := createTestAssembleBundle(t)
	stdout, stderr := withCapturedAssembleIO(t)

	// Using --max-chars only should work without error and report unlimited token cap in monitor
	err := RunAssemble([]string{
		"--bundle", bundleDir,
		"--max-chars", "16000",
		"--monitor",
		"alpha",
	})
	if err != nil {
		t.Fatalf("RunAssemble --max-chars failed: %v", err)
	}
	if !strings.Contains(stdout.String(), `id="alpha"`) {
		t.Errorf("expected alpha in output")
	}
	if !strings.Contains(stderr.String(), "Max: unlimited") {
		t.Errorf("expected decoupled unlimited token cap when only --max-chars is set, got:\n%s", stderr.String())
	}
}

func TestRunAssemble_DefaultSummaryAndQuietFlags(t *testing.T) {
	bundleDir := createTestAssembleBundle(t)

	// Default invocation prints concise summary to stderr while keeping stdout clean for context
	stdout, stderr := withCapturedAssembleIO(t)
	err := RunAssemble([]string{
		"--bundle", bundleDir,
		"--token-encoding", "o200k_base",
		"alpha",
	})
	if err != nil {
		t.Fatalf("RunAssemble failed: %v", err)
	}
	if !strings.Contains(stdout.String(), `id="alpha"`) || !strings.Contains(stdout.String(), `id="beta"`) {
		t.Errorf("expected stdout to contain assembled concepts, got:\n%s", stdout.String())
	}
	summary := stderr.String()
	for _, want := range []string{"Assembled 2 concepts", "tokens (o200k_base)", "chars", "output: stdout"} {
		if !strings.Contains(summary, want) {
			t.Errorf("expected default stderr summary to contain %q, got:\n%s", want, summary)
		}
	}
	if strings.Contains(summary, "Warning: context truncated") {
		t.Errorf("did not expect truncation warning in non-truncated summary, got:\n%s", summary)
	}

	// --quiet suppresses stderr summary
	for _, quietFlag := range []string{"--quiet", "-q"} {
		stdout.Reset()
		stderr.Reset()
		err := RunAssemble([]string{
			"--bundle", bundleDir,
			quietFlag,
			"alpha",
		})
		if err != nil {
			t.Fatalf("RunAssemble %s failed: %v", quietFlag, err)
		}
		if stderr.Len() != 0 {
			t.Errorf("expected empty stderr with %s, got:\n%s", quietFlag, stderr.String())
		}
		if !strings.Contains(stdout.String(), `id="alpha"`) {
			t.Errorf("expected stdout to contain assembled context with %s", quietFlag)
		}
	}
}

func TestRunAssemble_SummaryOutputAndCopyConfirmations(t *testing.T) {
	bundleDir := createTestAssembleBundle(t)
	outFile := filepath.Join(t.TempDir(), "out.xml")

	origGOOS := clipboardGOOS
	origLookPath := clipboardLookPath
	origRun := clipboardRun
	t.Cleanup(func() {
		clipboardGOOS = origGOOS
		clipboardLookPath = origLookPath
		clipboardRun = origRun
	})
	clipboardGOOS = func() string { return "darwin" }
	clipboardLookPath = func(name string) (string, error) {
		if name == "pbcopy" {
			return "/usr/bin/pbcopy", nil
		}
		return "", errors.New("not found")
	}
	clipboardRun = func(name string, args []string, input string) error { return nil }

	stdout, stderr := withCapturedAssembleIO(t)
	err := RunAssemble([]string{
		"--bundle", bundleDir,
		"-o", outFile,
		"--copy",
		"alpha",
	})
	if err != nil {
		t.Fatalf("RunAssemble -o --copy failed: %v", err)
	}
	if stdout.Len() != 0 {
		t.Errorf("expected empty stdout when -o is used, got:\n%s", stdout.String())
	}
	summary := stderr.String()
	if !strings.Contains(summary, "wrote to "+outFile) {
		t.Errorf("expected output file confirmation in stderr summary, got:\n%s", summary)
	}
	if !strings.Contains(summary, "copied to clipboard") {
		t.Errorf("expected clipboard confirmation in stderr summary, got:\n%s", summary)
	}
}

func TestRunAssemble_TruncationWarningInSummaryAndMonitor(t *testing.T) {
	bundleDir := createTestAssembleBundle(t)
	stdout, stderr := withCapturedAssembleIO(t)

	// Tight max-chars fits alpha (~350 chars) but omits beta
	err := RunAssemble([]string{
		"--bundle", bundleDir,
		"--max-chars", "450",
		"--monitor",
		"alpha",
	})
	if err != nil {
		t.Fatalf("RunAssemble truncated failed: %v", err)
	}
	if !strings.Contains(stdout.String(), `id="alpha"`) || strings.Contains(stdout.String(), `id="beta"`) {
		t.Errorf("expected stdout to include alpha and omit beta, got:\n%s", stdout.String())
	}
	errOut := stderr.String()
	if !strings.Contains(errOut, "Truncated (max_chars): omitted 1 concept (beta)") {
		t.Errorf("expected monitor truncation line in stderr, got:\n%s", errOut)
	}
	if !strings.Contains(errOut, "Warning: context truncated (max_chars); omitted 1 concept: beta") {
		t.Errorf("expected summary truncation warning in stderr, got:\n%s", errOut)
	}
}

func TestRunAssemble_MultiplePositionalSeeds(t *testing.T) {
	bundleDir := createTestAssembleBundle(t)
	conceptGamma := `---
type: Concept
title: Concept Gamma
description: Standalone third test concept
---
This is Concept Gamma with no links.
`
	if err := os.WriteFile(filepath.Join(bundleDir, "gamma.md"), []byte(conceptGamma), 0644); err != nil {
		t.Fatalf("write gamma.md: %v", err)
	}

	stdout, stderr := withCapturedAssembleIO(t)
	err := RunAssemble([]string{
		"--bundle", bundleDir,
		"--depth", "0",
		"gamma",
		"alpha",
		"gamma", // duplicate should be deduplicated
	})
	if err != nil {
		t.Fatalf("RunAssemble multi-seed failed: %v", err)
	}
	out := stdout.String()
	idxGamma := strings.Index(out, `id="gamma"`)
	idxAlpha := strings.Index(out, `id="alpha"`)
	if idxGamma < 0 || idxAlpha < 0 {
		t.Fatalf("expected both gamma and alpha in stdout, got:\n%s", out)
	}
	if idxGamma > idxAlpha {
		t.Errorf("expected gamma before alpha in input seed order, got:\n%s", out)
	}
	if strings.Count(out, `id="gamma"`) != 1 {
		t.Errorf("expected duplicate seed gamma to appear once, got:\n%s", out)
	}
	if strings.Contains(out, `id="beta"`) {
		t.Errorf("expected beta to be excluded at depth 0, got:\n%s", out)
	}
	if !strings.Contains(stderr.String(), "Assembled 2 concepts") {
		t.Errorf("expected summary to report 2 concepts, got:\n%s", stderr.String())
	}
}

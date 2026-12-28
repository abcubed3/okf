package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/abcubed3/okf/pkg/validator"
)

func TestRunLint_InvalidPath(t *testing.T) {
	invalidPath := filepath.Join(t.TempDir(), "missing-bundle")
	err := RunLint([]string{invalidPath})
	if err == nil {
		t.Fatal("expected error for invalid path, got nil")
	}
	if !strings.Contains(err.Error(), "failed to parse bundle") || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("expected bundle parse error for missing path, got %v", err)
	}
}

func TestRunLint_HelpFlag(t *testing.T) {
	err := RunLint([]string{"--help"})
	if err == nil {
		t.Errorf("Expected error from flag.ErrHelp, got nil")
	}
}

func TestRunLint_StrictFlag(t *testing.T) {
	tmp := t.TempDir()
	concept := `---
type: Metric
---
# Metric
`
	if err := os.WriteFile(filepath.Join(tmp, "metric.md"), []byte(concept), 0644); err != nil {
		t.Fatal(err)
	}

	// Without --strict, warnings only -> nil error
	if err := RunLint([]string{tmp}); err != nil {
		t.Fatalf("expected nil error without strict mode, got %v", err)
	}

	// With --strict before path, warnings trigger an error
	err := RunLint([]string{"--strict", tmp})
	if err == nil {
		t.Fatal("expected error with strict mode on warnings, got nil")
	}
	if !strings.Contains(err.Error(), "strict mode") {
		t.Errorf("expected strict mode error message, got %v", err)
	}

	// With --strict after path (okf lint <path> --strict), warnings also trigger an error
	err = RunLint([]string{tmp, "--strict"})
	if err == nil {
		t.Fatal("expected error with post-positional --strict on warnings, got nil")
	}
	if !strings.Contains(err.Error(), "strict mode") {
		t.Errorf("expected strict mode error message for post-positional --strict, got %v", err)
	}

	// Unknown trailing flag must return a parse error instead of being silently ignored
	err = RunLint([]string{tmp, "--bogus-flag"})
	if err == nil {
		t.Fatal("expected error for unknown trailing flag, got nil")
	}
	if !strings.Contains(err.Error(), "flag provided but not defined") {
		t.Errorf("expected undefined flag error, got %v", err)
	}
}

func TestRunLint_MigrateV03AndDryRun(t *testing.T) {
	tmp := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		full := filepath.Join(tmp, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("index.md", "---\nokf_version: \"0.2\"\ntype: \"Index\"\ntitle: \"Legacy Bundle\"\n---\n# Legacy Bundle\n- [Revenue](metrics/rev.md)\n")
	write("README.md", "# Repo README\n")
	write("references/policy.md", "---\ntype: Reference\ntitle: Policy\ndescription: Revenue policy.\n---\n# Policy\n")
	write("metrics/rev.md", `---
type: Metric
title: Revenue
description: Monthly revenue.
timestamp: 2026-07-01
sources:
  - uri: references/policy.md
    title: Policy Doc
x-custom-team: finance
---
# Revenue
See [Policy](references/policy.md).
`)

	// 1. Dry-run must not mutate files on disk
	if err := RunLint([]string{"--migrate-v03", "--dry-run", tmp}); err != nil {
		t.Fatalf("dry-run migrate failed: %v", err)
	}
	rawIdxBefore, _ := os.ReadFile(filepath.Join(tmp, "index.md"))
	if !strings.Contains(string(rawIdxBefore), `okf_version: "0.2"`) {
		t.Fatalf("dry-run unexpectedly modified index.md:\n%s", string(rawIdxBefore))
	}

	// 2. Real --migrate-v03 --strict must migrate in-place and pass strict v0.3 lint with 0 warnings/errors!
	if err := RunLint([]string{"--migrate-v03", "--strict", tmp}); err != nil {
		t.Fatalf("RunLint --migrate-v03 --strict failed: %v", err)
	}

	rawIdxAfter, _ := os.ReadFile(filepath.Join(tmp, "index.md"))
	if !strings.Contains(string(rawIdxAfter), `okf_version: "0.3"`) || strings.Contains(string(rawIdxAfter), "type:") {
		t.Errorf("expected migrated index.md to have okf_version 0.3 and no type, got:\n%s", string(rawIdxAfter))
	}

	rawRevAfter, _ := os.ReadFile(filepath.Join(tmp, "metrics", "rev.md"))
	revStr := string(rawRevAfter)
	for _, want := range []string{
		"generated:",
		"2026-07-01T00:00:00Z",
		"resource: /references/policy.md",
		"x-custom-team: finance",
		"[Policy](/references/policy.md)",
	} {
		if !strings.Contains(revStr, want) {
			t.Errorf("migrated metrics/rev.md missing %q:\n%s", want, revStr)
		}
	}
	if strings.Contains(revStr, "timestamp:") || strings.Contains(revStr, "uri:") {
		t.Errorf("migrated metrics/rev.md retained legacy timestamp/uri:\n%s", revStr)
	}
}

func captureLintOutput(t *testing.T, args []string) (stdout string, stderr string, err error) {
	t.Helper()
	origOut := os.Stdout
	origErr := os.Stderr

	rOut, wOut, pipeErr := os.Pipe()
	if pipeErr != nil {
		t.Fatal(pipeErr)
	}
	rErr, wErr, pipeErr := os.Pipe()
	if pipeErr != nil {
		t.Fatal(pipeErr)
	}

	os.Stdout = wOut
	os.Stderr = wErr

	outCh := make(chan string, 1)
	errCh := make(chan string, 1)
	go func() {
		var buf bytes.Buffer
		_, _ = io.Copy(&buf, rOut)
		outCh <- buf.String()
	}()
	go func() {
		var buf bytes.Buffer
		_, _ = io.Copy(&buf, rErr)
		errCh <- buf.String()
	}()

	runErr := RunLint(args)

	_ = wOut.Close()
	_ = wErr.Close()
	os.Stdout = origOut
	os.Stderr = origErr

	stdout = <-outCh
	stderr = <-errCh
	_ = rOut.Close()
	_ = rErr.Close()
	return stdout, stderr, runErr
}

func TestRunLint_InvalidFormatRejectedBeforeParsing(t *testing.T) {
	missingPath := filepath.Join(t.TempDir(), "does-not-exist")
	stdout, _, err := captureLintOutput(t, []string{"--format", "xml", missingPath})
	if err == nil {
		t.Fatal("expected error for unsupported format, got nil")
	}
	if !strings.Contains(err.Error(), "unsupported lint format") {
		t.Errorf("expected unsupported format error, got %v", err)
	}
	if strings.TrimSpace(stdout) != "" {
		t.Errorf("expected empty stdout on invalid format, got %q", stdout)
	}
}

func TestRunLint_FormatJSON_WithIssuesAndStrict(t *testing.T) {
	tmp := t.TempDir()
	concept := strings.Join([]string{
		"---",
		"type: Metric",
		"title: MRR",
		"---",
		"",
		"# MRR",
		"See [Missing](missing.md).",
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(tmp, "mrr.md"), []byte(concept), 0o644); err != nil {
		t.Fatal(err)
	}

	// Non-strict mode: warnings only -> nil error, valid JSON output, no plain-text banner
	stdout, _, err := captureLintOutput(t, []string{"--format", "json", tmp})
	if err != nil {
		t.Fatalf("expected nil error without --strict, got %v", err)
	}
	if strings.Contains(stdout, "Linting OKF bundle at:") {
		t.Errorf("unexpected plain-text banner in JSON output: %s", stdout)
	}

	var report lintJSONReport
	if unmarshalErr := json.Unmarshal([]byte(stdout), &report); unmarshalErr != nil {
		t.Fatalf("stdout is not valid JSON: %v\noutput:\n%s", unmarshalErr, stdout)
	}
	if !report.Valid {
		t.Errorf("expected report.Valid=true in non-strict warnings-only mode")
	}
	if report.Summary.Warnings != 2 || report.Summary.Errors != 0 {
		t.Errorf("unexpected summary: %+v", report.Summary)
	}
	if len(report.Issues) != 2 {
		t.Fatalf("expected 2 issues, got %d: %+v", len(report.Issues), report.Issues)
	}

	// Verify line numbers and rule IDs
	hasMissingDesc := false
	hasBrokenLink := false
	for _, iss := range report.Issues {
		if iss.RuleID == validator.RuleMissingDescription && iss.Line == 1 {
			hasMissingDesc = true
		}
		if iss.RuleID == validator.RuleBrokenLink && iss.Line == 7 {
			hasBrokenLink = true
		}
	}
	if !hasMissingDesc || !hasBrokenLink {
		t.Errorf("expected missing-description@1 and broken-link@7, got: %+v", report.Issues)
	}

	// Strict mode: writes JSON to stdout AND returns strict-mode error
	stdoutStrict, _, strictErr := captureLintOutput(t, []string{"--format=json", "--strict", tmp})
	if strictErr == nil || !strings.Contains(strictErr.Error(), "strict mode") {
		t.Fatalf("expected strict mode error, got %v", strictErr)
	}
	var strictReport lintJSONReport
	if unmarshalErr := json.Unmarshal([]byte(stdoutStrict), &strictReport); unmarshalErr != nil {
		t.Fatalf("strict stdout is not valid JSON: %v\noutput:\n%s", unmarshalErr, stdoutStrict)
	}
	if strictReport.Valid || !strictReport.Strict {
		t.Errorf("expected Valid=false and Strict=true, got %+v", strictReport)
	}
}

func TestRunLint_FormatJSONAndSARIF_EmptyIssuesSerializeAsEmptyArray(t *testing.T) {
	tmp := t.TempDir()
	concept := "---\ntype: Metric\ntitle: MRR\ndescription: Monthly recurring revenue.\n---\n# MRR\n"
	if err := os.WriteFile(filepath.Join(tmp, "mrr.md"), []byte(concept), 0o644); err != nil {
		t.Fatal(err)
	}

	jsonOut, _, err := captureLintOutput(t, []string{"--format", "json", tmp})
	if err != nil {
		t.Fatalf("RunLint --format json failed: %v", err)
	}
	if !strings.Contains(jsonOut, `"issues": []`) {
		t.Errorf("expected empty issues array '[]' in JSON output, got:\n%s", jsonOut)
	}

	sarifOut, _, err := captureLintOutput(t, []string{"--format", "sarif", tmp})
	if err != nil {
		t.Fatalf("RunLint --format sarif failed: %v", err)
	}
	if !strings.Contains(sarifOut, `"results": []`) {
		t.Errorf("expected empty results array '[]' in SARIF output, got:\n%s", sarifOut)
	}
	if !strings.Contains(sarifOut, `"rules": []`) {
		t.Errorf("expected empty rules array '[]' in SARIF output, got:\n%s", sarifOut)
	}
}

func TestRunLint_FormatSARIF_PayloadAndWindowsPathNormalization(t *testing.T) {
	tmp := t.TempDir()
	concept := strings.Join([]string{
		"---",
		"type: Metric",
		"title: MRR",
		"description: Revenue.",
		"---",
		"",
		"See [Missing](missing.md).",
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(tmp, "mrr.md"), []byte(concept), 0o644); err != nil {
		t.Fatal(err)
	}

	stdout, _, err := captureLintOutput(t, []string{"--format", "sarif", tmp})
	if err != nil {
		t.Fatalf("RunLint --format sarif failed: %v", err)
	}

	var log sarifLog
	if unmarshalErr := json.Unmarshal([]byte(stdout), &log); unmarshalErr != nil {
		t.Fatalf("stdout is not valid SARIF JSON: %v\noutput:\n%s", unmarshalErr, stdout)
	}
	if log.Version != "2.1.0" {
		t.Errorf("expected SARIF version 2.1.0, got %q", log.Version)
	}
	if len(log.Runs) != 1 {
		t.Fatalf("expected 1 SARIF run, got %d", len(log.Runs))
	}
	run := log.Runs[0]
	if run.Tool.Driver.Name != "okf" {
		t.Errorf("expected tool driver name 'okf', got %q", run.Tool.Driver.Name)
	}
	if len(run.Results) != 1 {
		t.Fatalf("expected 1 SARIF result, got %d", len(run.Results))
	}
	res := run.Results[0]
	if res.RuleID != validator.RuleBrokenLink || res.Level != "warning" {
		t.Errorf("unexpected SARIF result: %+v", res)
	}
	if len(res.Locations) != 1 || res.Locations[0].PhysicalLocation.Region.StartLine != 7 {
		t.Errorf("expected startLine 7, got %+v", res.Locations)
	}
	if res.Locations[0].PhysicalLocation.ArtifactLocation.URI != "mrr.md" {
		t.Errorf("expected uri 'mrr.md', got %q", res.Locations[0].PhysicalLocation.ArtifactLocation.URI)
	}

	// Verify Windows path normalization in buildSARIFLog
	winLog := buildSARIFLog([]validator.Issue{
		{
			ConceptID: "tables/users",
			Path:      `tables\users.md`,
			Line:      4,
			RuleID:    validator.RuleBrokenLink,
			Severity:  validator.SeverityError,
			Message:   "broken link",
		},
	})
	gotURI := winLog.Runs[0].Results[0].Locations[0].PhysicalLocation.ArtifactLocation.URI
	if gotURI != "tables/users.md" {
		t.Errorf("expected forward-slash URI 'tables/users.md', got %q", gotURI)
	}
	if winLog.Runs[0].Results[0].Level != "error" {
		t.Errorf("expected error level for SeverityError, got %q", winLog.Runs[0].Results[0].Level)
	}
}

func TestRunLint_MigrateV03WithJSONRoutesNoticesToStderr(t *testing.T) {
	tmp := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmp, "mrr.md"), []byte("---\ntype: Metric\ntitle: MRR\ndescription: Revenue.\n---\n# MRR\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, err := captureLintOutput(t, []string{"--migrate-v03", "--dry-run", "--format", "json", tmp})
	if err != nil {
		t.Fatalf("RunLint --migrate-v03 --dry-run --format json failed: %v", err)
	}
	var report lintJSONReport
	if unmarshalErr := json.Unmarshal([]byte(stdout), &report); unmarshalErr != nil {
		t.Fatalf("stdout must remain valid JSON when --migrate-v03 is enabled: %v\nstdout:\n%s", unmarshalErr, stdout)
	}
	if !strings.Contains(stderr, "Migration check:") {
		t.Errorf("expected migration notice on stderr, got %q", stderr)
	}
}

func TestRunLint_FormatText_LineNumbersAndRuleIDs(t *testing.T) {
	tmp := t.TempDir()
	concept := strings.Join([]string{
		"---",
		"type: Metric",
		"title: MRR",
		"---",
		"",
		"# MRR",
		"See [Missing](missing.md).",
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(tmp, "mrr.md"), []byte(concept), 0o644); err != nil {
		t.Fatal(err)
	}

	stdout, _, err := captureLintOutput(t, []string{tmp})
	if err != nil {
		t.Fatalf("expected nil error without --strict, got %v", err)
	}

	for _, want := range []string{
		"mrr.md:1:",
		"[missing-description]",
		"mrr.md:7:",
		"[broken-link]",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("expected default text output to contain %q, got:\n%s", want, stdout)
		}
	}

	// Edge cases: clamp Line <= 0 to 1 and omit rule tag when RuleID is empty.
	clamped := formatLintIssueText(validator.Issue{
		Path:     "mrr.md",
		Line:     0,
		RuleID:   validator.RuleMissingDescription,
		Severity: validator.SeverityWarning,
		Message:  "missing description",
	})
	if clamped != "  [WARN]  mrr.md:1: missing description [missing-description]" {
		t.Errorf("unexpected clamped text format: %q", clamped)
	}

	noRule := formatLintIssueText(validator.Issue{
		Path:     "mrr.md",
		Line:     -3,
		RuleID:   "",
		Severity: validator.SeverityError,
		Message:  "parse error",
	})
	if noRule != "  [ERROR] mrr.md:1: parse error" {
		t.Errorf("unexpected empty-rule text format: %q", noRule)
	}
}

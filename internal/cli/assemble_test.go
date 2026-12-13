package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
	out := captureStdout(func() {
		if err := RunAssemble([]string{"revenue", "--bundle", tmp, "--format=markdown", "--depth", "1"}); err != nil {
			t.Fatalf("RunAssemble with post-positional flags failed: %v", err)
		}
	})
	if !strings.Contains(out, "Monthly revenue definition.") {
		t.Errorf("expected assembled output to contain concept body, got:\n%s", out)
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

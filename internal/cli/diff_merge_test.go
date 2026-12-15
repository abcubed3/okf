package cli

import (
	"errors"
	"flag"
	"strings"
	"testing"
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

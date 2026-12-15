package cli

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// captureStdout is a helper to capture stdout during tests
func captureStdout(f func()) string {
	old := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w

	f()

	w.Close()
	os.Stdout = old
	var buf bytes.Buffer
	_, err := io.Copy(&buf, r)
	if err != nil {
		fmt.Printf("Error copying to buffer: %v\n", err)
	}
	return buf.String()
}

func TestExecute_NoArgs(t *testing.T) {
	out := captureStdout(func() {
		err := Execute([]string{}, "1.0", "abc", "2026")
		if err != nil {
			t.Errorf("Expected nil error for empty args, got %v", err)
		}
	})

	if !strings.Contains(out, "OKF CLI") {
		t.Errorf("Expected usage output for empty args, got %q", out)
	}
}

func TestExecute_Version(t *testing.T) {
	out := captureStdout(func() {
		err := Execute([]string{"version"}, "1.0.0", "abcdef", "today")
		if err != nil {
			t.Errorf("Expected nil error for version cmd, got %v", err)
		}
	})

	if !strings.Contains(out, "okf version 1.0.0") || !strings.Contains(out, "abcdef") {
		t.Errorf("Expected version output, got %q", out)
	}
}

func TestExecute_Help(t *testing.T) {
	out := captureStdout(func() {
		err := Execute([]string{"help"}, "1.0", "abc", "2026")
		if err != nil {
			t.Errorf("Expected nil error for help cmd, got %v", err)
		}
	})

	if !strings.Contains(out, "Available Commands:") {
		t.Errorf("Expected usage output for help cmd, got %q", out)
	}
}

func TestExecute_UnknownCommand(t *testing.T) {
	err := Execute([]string{"does-not-exist"}, "1.0", "abc", "2026")
	if err == nil {
		t.Errorf("Expected error for unknown command, got nil")
	}

	if !strings.Contains(err.Error(), "unknown command") {
		t.Errorf("Expected 'unknown command' error, got %v", err)
	}
}

func TestExecute_SubcommandHelp(t *testing.T) {
	subcommands := [][]string{
		{"lint", "--help"},
		{"lint", "-h"},
		{"diff", "--help"},
		{"diff", "-h"},
		{"merge", "--help"},
		{"merge", "-h"},
		{"assemble", "--help"},
		{"assemble", "-h"},
		{"publish", "--help"},
		{"push", "--help"},
		{"pull", "--help"},
		{"search", "--help"},
		{"sync", "--help"},
		{"server", "--help"},
		{"mcp", "--help"},
		{"doc", "--help"},
		{"doc", "serve", "--help"},
		{"auth", "login", "--help"},
		{"export", "jsonld", "--help"},
		{"harvest", "db", "--help"},
		{"harvest", "openapi", "--help"},
		{"harvest", "proto", "--help"},
		{"harvest", "git", "--help"},
		{"harvest", "web", "--help"},
		{"skill", "export", "--help"},
		{"skill", "install", "--help"},
	}

	for _, args := range subcommands {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			if err := Execute(args, "1.0", "abc", "2026"); err != nil {
				t.Errorf("Execute(%v) = %v, want nil", args, err)
			}
		})
	}
}

func TestExecute_SubcommandInvalidFlag(t *testing.T) {
	err := Execute([]string{"lint", "--definitely-not-a-flag"}, "1.0", "abc", "2026")
	if err == nil {
		t.Fatal("Expected error for invalid flag, got nil")
	}
	if !strings.Contains(err.Error(), "flag provided but not defined") {
		t.Errorf("Expected undefined flag error, got %v", err)
	}
}

func TestCLI_HelpExitZeroNoErrorLine(t *testing.T) {
	binPath := filepath.Join(t.TempDir(), "okf-test")
	buildCmd := exec.Command("go", "build", "-o", binPath, "../../cmd/okf")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("failed to build okf binary: %v\n%s", err, string(out))
	}

	helpCases := [][]string{
		{"lint", "--help"},
		{"lint", "-h"},
		{"diff", "--help"},
		{"diff", "-h"},
		{"merge", "--help"},
		{"doc", "--help"},
		{"doc", "serve", "--help"},
	}

	for _, args := range helpCases {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			cmd := exec.Command(binPath, args...)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("okf %v exited with error %v:\n%s", args, err, string(out))
			}
			if strings.Contains(string(out), "Error:") {
				t.Errorf("okf %v output unexpectedly contains 'Error:':\n%s", args, string(out))
			}
		})
	}

	t.Run("invalid_flag_exits_nonzero", func(t *testing.T) {
		cmd := exec.Command(binPath, "lint", "--definitely-not-a-flag")
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("expected non-zero exit for invalid flag, got 0:\n%s", string(out))
		}
		if !strings.Contains(string(out), "Error:") {
			t.Errorf("expected 'Error:' line on invalid flag, got:\n%s", string(out))
		}
	})
}

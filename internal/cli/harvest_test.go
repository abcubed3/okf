package cli

import (
	"bytes"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunHarvest_NoType(t *testing.T) {
	err := RunHarvest([]string{})
	if err == nil {
		t.Errorf("Expected error for missing harvest type, got nil")
	}
	if err.Error() != "missing harvest type" {
		t.Errorf("Expected 'missing harvest type', got %v", err)
	}
}

func TestRunHarvest_UnknownType(t *testing.T) {
	err := RunHarvest([]string{"unknown-db"})
	if err == nil {
		t.Errorf("Expected error for unknown harvest type, got nil")
	}
}

func TestRunHarvestDB_MissingFlags(t *testing.T) {
	// Should fail because --driver and --conn are missing
	err := RunHarvest([]string{"db"})
	if err == nil {
		t.Errorf("Expected error for missing db flags, got nil")
	}
	if !strings.Contains(err.Error(), "--driver and --conn are required") {
		t.Errorf("Expected missing flags error, got %v", err)
	}
}

func TestRunHarvestWeb_MissingURL(t *testing.T) {
	err := RunHarvest([]string{"web"})
	if err == nil {
		t.Errorf("Expected error for missing web URL, got nil")
	}
	if !strings.Contains(err.Error(), "--url flag is required") {
		t.Errorf("Expected missing URL error, got %v", err)
	}
}

func TestRunHarvestProto_MissingPath(t *testing.T) {
	err := RunHarvest([]string{"proto"})
	if err == nil {
		t.Errorf("Expected error for missing proto path, got nil")
	}
	if !strings.Contains(err.Error(), "--path flag is required") {
		t.Errorf("Expected missing path error, got %v", err)
	}
}

func TestRunHarvestOpenAPI_MissingSpec(t *testing.T) {
	err := RunHarvest([]string{"openapi"})
	if err == nil {
		t.Errorf("Expected error for missing openapi spec, got nil")
	}
	if !strings.Contains(err.Error(), "--spec flag is required") {
		t.Errorf("Expected missing spec error, got %v", err)
	}
}

func captureOutput(t *testing.T, fn func()) (stdout string, stderr string) {
	t.Helper()
	origOut := os.Stdout
	origErr := os.Stderr

	rOut, wOut, err := os.Pipe()
	if err != nil {
		t.Fatalf("failed to create stdout pipe: %v", err)
	}
	rErr, wErr, err := os.Pipe()
	if err != nil {
		t.Fatalf("failed to create stderr pipe: %v", err)
	}

	os.Stdout = wOut
	os.Stderr = wErr
	defer func() {
		os.Stdout = origOut
		os.Stderr = origErr
	}()

	fn()

	_ = wOut.Close()
	_ = wErr.Close()

	var outBuf, errBuf bytes.Buffer
	_, _ = io.Copy(&outBuf, rOut)
	_, _ = io.Copy(&errBuf, rErr)
	_ = rOut.Close()
	_ = rErr.Close()

	return outBuf.String(), errBuf.String()
}

func TestRunHarvest_HelpDocumentsDryRunAndForce(t *testing.T) {
	subcommands := []string{"db", "openapi", "proto", "git", "web"}
	for _, sub := range subcommands {
		t.Run(sub, func(t *testing.T) {
			var runErr error
			_, stderr := captureOutput(t, func() {
				runErr = RunHarvest([]string{sub, "--help"})
			})
			if !errors.Is(runErr, flag.ErrHelp) {
				t.Fatalf("expected flag.ErrHelp for harvest %s --help, got %v", sub, runErr)
			}
			if !strings.Contains(stderr, "-dry-run") {
				t.Errorf("expected harvest %s --help to document --dry-run, got:\n%s", sub, stderr)
			}
			if !strings.Contains(stderr, "-force") {
				t.Errorf("expected harvest %s --help to document --force, got:\n%s", sub, stderr)
			}
		})
	}
}

func TestRunHarvestOpenAPI_DryRunDefaultSkipAndForceOverwrite(t *testing.T) {
	tmpDir := t.TempDir()
	specPath := filepath.Join(tmpDir, "openapi.yaml")
	specContent := `openapi: "3.0.3"
info:
  title: Sample API
  version: "1.0.0"
paths:
  /users:
    get:
      summary: List users
      responses:
        "200":
          description: OK
  /orders:
    post:
      summary: Create order
      responses:
        "201":
          description: Created
`
	if err := os.WriteFile(specPath, []byte(specContent), 0644); err != nil {
		t.Fatalf("failed to write spec: %v", err)
	}

	outDir := filepath.Join(tmpDir, "concepts")

	// 1. --dry-run on non-existent output directory makes zero filesystem changes.
	var err error
	stdout, _ := captureOutput(t, func() {
		err = RunHarvest([]string{"openapi", "--spec", specPath, "--output", outDir, "--dry-run"})
	})
	if err != nil {
		t.Fatalf("harvest openapi --dry-run failed: %v", err)
	}
	if _, statErr := os.Stat(outDir); !os.IsNotExist(statErr) {
		t.Fatalf("expected output dir not to exist after --dry-run, stat err=%v", statErr)
	}
	for _, want := range []string{"[DRY RUN]", "CREATE endpoints/get-users.md", "CREATE endpoints/post-orders.md", "2 would create, 0 would skip, 0 would overwrite"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("dry-run output missing %q:\n%s", want, stdout)
		}
	}

	// 2. Pre-create a verified concept file; default harvest (without --force) skips it and creates the missing file.
	usersPath := filepath.Join(outDir, "endpoints", "get-users.md")
	if err := os.MkdirAll(filepath.Dir(usersPath), 0755); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	curatedContent := "---\ntype: API Endpoint\ntitle: GET /users\nverified:\n  - by: human:alice\n    at: \"2026-01-10T00:00:00Z\"\n---\n\n# Curated Users Endpoint\n"
	if err := os.WriteFile(usersPath, []byte(curatedContent), 0644); err != nil {
		t.Fatalf("seed write failed: %v", err)
	}

	stdout, _ = captureOutput(t, func() {
		err = RunHarvest([]string{"openapi", "--spec", specPath, "--output", outDir})
	})
	if err != nil {
		t.Fatalf("default harvest openapi failed: %v", err)
	}

	gotUsers, err := os.ReadFile(usersPath)
	if err != nil {
		t.Fatalf("read usersPath failed: %v", err)
	}
	if string(gotUsers) != curatedContent {
		t.Errorf("verified file was modified without --force!\ngot:\n%s\nwant:\n%s", string(gotUsers), curatedContent)
	}
	ordersPath := filepath.Join(outDir, "endpoints", "post-orders.md")
	if _, err := os.Stat(ordersPath); err != nil {
		t.Fatalf("expected missing file post-orders.md to be created: %v", err)
	}
	for _, want := range []string{
		"Skipped 1 existing concept file(s):",
		"endpoints/get-users.md [verified: contains trust attestations]",
		"Protected 1 existing file(s) with verified: attestations.",
		"--force",
		"--dry-run",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("default harvest output missing %q:\n%s", want, stdout)
		}
	}

	// 3. --dry-run --force previews overwrites and warns about verified attestations without modifying disk.
	stdout, _ = captureOutput(t, func() {
		err = RunHarvest([]string{"openapi", "--spec", specPath, "--output", outDir, "--dry-run", "--force"})
	})
	if err != nil {
		t.Fatalf("harvest openapi --dry-run --force failed: %v", err)
	}
	for _, want := range []string{
		"OVERWRITE endpoints/get-users.md [verified: contains trust attestations]",
		"OVERWRITE endpoints/post-orders.md",
		"0 would create, 0 would skip, 2 would overwrite",
		"Warning: 1 existing file(s) with verified: attestations would be overwritten.",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("dry-run+force output missing %q:\n%s", want, stdout)
		}
	}
	gotUsersAfterDryForce, err := os.ReadFile(usersPath)
	if err != nil || string(gotUsersAfterDryForce) != curatedContent {
		t.Fatalf("verified file changed during --dry-run --force")
	}

	// 4. --force overwrites existing concept files on disk.
	stdout, _ = captureOutput(t, func() {
		err = RunHarvest([]string{"openapi", "--spec", specPath, "--output", outDir, "--force"})
	})
	if err != nil {
		t.Fatalf("harvest openapi --force failed: %v", err)
	}
	gotUsersAfterForce, err := os.ReadFile(usersPath)
	if err != nil {
		t.Fatalf("read usersPath after --force failed: %v", err)
	}
	if string(gotUsersAfterForce) == curatedContent {
		t.Errorf("expected --force to overwrite get-users.md, but content was unchanged")
	}
	if !strings.Contains(stdout, "Overwrote 1 existing file(s) containing verified: attestations.") {
		t.Errorf("expected verified overwrite note in --force output:\n%s", stdout)
	}
}

func TestRunHarvestProto_DryRunAndForce(t *testing.T) {
	tmpDir := t.TempDir()
	protoFile := filepath.Join(tmpDir, "user.proto")
	protoContent := `syntax = "proto3";
package acme.v1;

message User {
  string id = 1;
  string email = 2;
}
`
	if err := os.WriteFile(protoFile, []byte(protoContent), 0644); err != nil {
		t.Fatalf("failed to write proto file: %v", err)
	}

	outDir := filepath.Join(tmpDir, "concepts")

	var err error
	stdout, _ := captureOutput(t, func() {
		err = RunHarvest([]string{"proto", "--path", protoFile, "--output", outDir, "--dry-run"})
	})
	if err != nil {
		t.Fatalf("harvest proto --dry-run failed: %v", err)
	}
	if _, statErr := os.Stat(outDir); !os.IsNotExist(statErr) {
		t.Fatalf("expected outputDir not to exist after proto --dry-run")
	}
	if !strings.Contains(stdout, "[DRY RUN] CREATE protobuf/acme.v1.user.md") {
		t.Errorf("unexpected proto dry-run output:\n%s", stdout)
	}

	// Seed existing file and verify default skip + --force overwrite.
	target := filepath.Join(outDir, "protobuf", "acme.v1.user.md")
	if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	seed := "---\ntype: Protobuf Message\ntitle: User\n---\n\n# Hand-edited User\n"
	if err := os.WriteFile(target, []byte(seed), 0644); err != nil {
		t.Fatalf("seed write failed: %v", err)
	}

	stdout, _ = captureOutput(t, func() {
		err = RunHarvest([]string{"proto", "--path", protoFile, "--output", outDir})
	})
	if err != nil {
		t.Fatalf("harvest proto default failed: %v", err)
	}
	if got, _ := os.ReadFile(target); string(got) != seed {
		t.Fatalf("expected proto default harvest to preserve existing file")
	}
	if !strings.Contains(stdout, "Skipped 1 existing concept file(s):") {
		t.Errorf("expected skipped summary in proto output:\n%s", stdout)
	}

	stdout, _ = captureOutput(t, func() {
		err = RunHarvest([]string{"proto", "--path", protoFile, "--output", outDir, "--force"})
	})
	if err != nil {
		t.Fatalf("harvest proto --force failed: %v", err)
	}
	if got, _ := os.ReadFile(target); string(got) == seed {
		t.Fatalf("expected proto --force harvest to overwrite existing file")
	}
	if !strings.Contains(stdout, "1 overwritten") {
		t.Errorf("expected overwrite count in proto --force output:\n%s", stdout)
	}
}

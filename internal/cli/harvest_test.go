package cli

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/abcubed3/okf/pkg/bundle"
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

type stubHarvester struct {
	concepts []*bundle.Concept
	err      error
	gotCtx   context.Context
}

func (s *stubHarvester) Harvest(ctx context.Context) ([]*bundle.Concept, error) {
	s.gotCtx = ctx
	if s.err != nil {
		return nil, s.err
	}
	return s.concepts, nil
}

func TestRegisterCommonHarvestFlags_DefaultsAndParsing(t *testing.T) {
	fs := flag.NewFlagSet("harvest test", flag.ContinueOnError)
	cfg := registerCommonHarvestFlags(fs)

	if err := fs.Parse([]string{}); err != nil {
		t.Fatalf("unexpected parse error for empty args: %v", err)
	}
	if cfg.output != "concepts" {
		t.Errorf("expected default output 'concepts', got %q", cfg.output)
	}
	if cfg.aiEnrich {
		t.Errorf("expected default aiEnrich false, got true")
	}
	if cfg.aiModel != "gemini-2.5-flash" {
		t.Errorf("expected default model 'gemini-2.5-flash', got %q", cfg.aiModel)
	}
	if cfg.apiKey != "" {
		t.Errorf("expected default apiKey '', got %q", cfg.apiKey)
	}
	if cfg.dryRun {
		t.Errorf("expected default dryRun false, got true")
	}
	if cfg.force {
		t.Errorf("expected default force false, got true")
	}

	for _, name := range []string{"output", "ai-enrich", "model", "api-key", "dry-run", "force"} {
		if fs.Lookup(name) == nil {
			t.Errorf("expected flag %q to be registered", name)
		}
	}

	fs2 := flag.NewFlagSet("harvest test custom", flag.ContinueOnError)
	cfg2 := registerCommonHarvestFlags(fs2)
	args := []string{
		"--output", "/tmp/out",
		"--ai-enrich",
		"--model", "gemini-2.5-pro",
		"--api-key", "secret-key",
		"--dry-run",
		"--force",
	}
	if err := fs2.Parse(args); err != nil {
		t.Fatalf("unexpected parse error for custom args: %v", err)
	}
	if cfg2.output != "/tmp/out" || !cfg2.aiEnrich || cfg2.aiModel != "gemini-2.5-pro" || cfg2.apiKey != "secret-key" || !cfg2.dryRun || !cfg2.force {
		t.Errorf("unexpected parsed flags: %+v", *cfg2)
	}
}

func TestExecuteHarvestPipeline_Success(t *testing.T) {
	outDir := t.TempDir()
	stub := &stubHarvester{
		concepts: []*bundle.Concept{
			{
				ID:   "users",
				Path: "tables/users.md",
				Frontmatter: bundle.Frontmatter{
					Title: "Users",
					Type:  "Table",
					Desc:  "User records",
				},
				Body: "# Users\n",
			},
		},
	}

	type ctxKey struct{}
	ctx := context.WithValue(context.Background(), ctxKey{}, "sentinel")

	var err error
	stdout, _ := captureOutput(t, func() {
		err = executeHarvestPipeline(ctx, stub, harvestCommonFlags{output: outDir}, "database", "database table")
	})
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if stub.gotCtx != ctx {
		t.Errorf("expected context to be forwarded to Harvest")
	}
	if !strings.Contains(stdout, "Successfully harvested 1 database table concepts into") {
		t.Errorf("expected success summary in stdout, got:\n%s", stdout)
	}

	writtenPath := filepath.Join(outDir, "tables", "users.md")
	data, readErr := os.ReadFile(writtenPath)
	if readErr != nil {
		t.Fatalf("expected concept file to be written at %q: %v", writtenPath, readErr)
	}
	if !strings.Contains(string(data), "# Users") {
		t.Errorf("expected written concept body to contain '# Users', got:\n%s", string(data))
	}
}

func TestExecuteHarvestPipeline_HarvestError(t *testing.T) {
	sentinel := errors.New("connection refused")
	stub := &stubHarvester{err: sentinel}

	err := executeHarvestPipeline(context.Background(), stub, harvestCommonFlags{output: t.TempDir()}, "database", "database table")
	if err == nil {
		t.Fatalf("expected error, got nil")
	}
	if !errors.Is(err, sentinel) {
		t.Errorf("expected error to wrap %v, got %v", sentinel, err)
	}
	if !strings.Contains(err.Error(), "harvesting database failed:") {
		t.Errorf("expected error to contain label prefix, got %q", err.Error())
	}
}

func TestExecuteHarvestPipeline_WriteError(t *testing.T) {
	stub := &stubHarvester{
		concepts: []*bundle.Concept{
			{
				ID:   "escape",
				Path: "../escape.md",
				Frontmatter: bundle.Frontmatter{
					Title: "Escape",
				},
				Body: "bad path",
			},
		},
	}

	err := executeHarvestPipeline(context.Background(), stub, harvestCommonFlags{output: t.TempDir()}, "OpenAPI spec", "API Endpoint")
	if err == nil {
		t.Fatalf("expected write error, got nil")
	}
	if !strings.Contains(err.Error(), "failed to write concepts:") {
		t.Errorf("expected wrapped write error, got %q", err.Error())
	}
}

func TestExecuteHarvestPipeline_AICurationFailureIsNonFatal(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "")

	outDir := t.TempDir()
	stub := &stubHarvester{
		concepts: []*bundle.Concept{
			{
				ID:   "orders",
				Path: "tables/orders.md",
				Frontmatter: bundle.Frontmatter{
					Title: "Orders",
					Type:  "Table",
					Desc:  "Raw orders table",
				},
				Body: "# Orders\n",
			},
		},
	}

	var err error
	stdout, _ := captureOutput(t, func() {
		err = executeHarvestPipeline(context.Background(), stub, harvestCommonFlags{
			output:   outDir,
			aiEnrich: true,
			aiModel:  "gemini-2.5-flash",
			apiKey:   "",
		}, "database", "database table")
	})
	if err != nil {
		t.Fatalf("expected AI curation failure to be non-fatal, got %v", err)
	}
	if !strings.Contains(stdout, "Running AI Curation on harvested concepts...") {
		t.Errorf("expected AI curation banner in stdout, got:\n%s", stdout)
	}
	if !strings.Contains(stdout, "Warning: AI curation failed:") {
		t.Errorf("expected non-fatal AI curation warning in stdout, got:\n%s", stdout)
	}
	if !strings.Contains(stdout, "Successfully harvested 1 database table concepts into") {
		t.Errorf("expected harvest write summary after AI warning, got:\n%s", stdout)
	}

	writtenPath := filepath.Join(outDir, "tables", "orders.md")
	data, readErr := os.ReadFile(writtenPath)
	if readErr != nil {
		t.Fatalf("expected raw concept file to still be written at %q: %v", writtenPath, readErr)
	}
	if !strings.Contains(string(data), "Raw orders table") {
		t.Errorf("expected raw concept content to be preserved, got:\n%s", string(data))
	}
}

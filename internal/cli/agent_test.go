package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func chdirTemp(t *testing.T) (projectDir, homeDir string) {
	t.Helper()
	base := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(base); err == nil {
		base = resolved
	}
	projectDir = filepath.Join(base, "workspace")
	homeDir = filepath.Join(base, "home")
	if err := os.MkdirAll(projectDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(homeDir, 0755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", homeDir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(homeDir, ".config"))
	t.Setenv("APPDATA", filepath.Join(homeDir, "AppData", "Roaming"))

	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(projectDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(origWD)
	})

	return projectDir, homeDir
}

func TestRunAgent_SubcommandsAndHelp(t *testing.T) {
	if err := RunAgent([]string{}); err == nil {
		t.Errorf("expected error when no subcommand provided")
	}
	if err := RunAgent([]string{"unknown"}); err == nil {
		t.Errorf("expected error for unknown subcommand")
	}

	out := captureStdout(func() {
		if err := Execute([]string{"agent", "--help"}, "1.0", "abc", "2026"); err != nil {
			t.Errorf("expected nil error for agent --help, got %v", err)
		}
	})
	if !strings.Contains(out, "okf agent <subcommand>") || !strings.Contains(out, "--dry-run") {
		t.Errorf("expected agent usage help, got:\n%s", out)
	}
}

func TestRunAgentSetup_ProjectClaudeAndCursor(t *testing.T) {
	projectDir, _ := chdirTemp(t)

	out := captureStdout(func() {
		err := Execute([]string{"agent", "setup", "--agent", "claude,cursor", "--bundle", "./knowledge"}, "1.0", "abc", "2026")
		if err != nil {
			t.Fatalf("Execute agent setup failed: %v", err)
		}
	})

	if !strings.Contains(out, "[claude]") || !strings.Contains(out, "[cursor]") {
		t.Errorf("expected summary to mention claude and cursor, got:\n%s", out)
	}

	// Verify both skills were installed
	for _, skillFile := range []string{
		filepath.Join(projectDir, ".claude", "skills", "okf", "SKILL.md"),
		filepath.Join(projectDir, ".cursor", "skills", "okf", "SKILL.md"),
	} {
		data, err := os.ReadFile(skillFile)
		if err != nil {
			t.Fatalf("expected skill file %s to exist: %v", skillFile, err)
		}
		if !strings.Contains(string(data), "name: okf") {
			t.Errorf("expected %s to contain 'name: okf'", skillFile)
		}
	}

	// Verify both MCP config files are valid JSON with absolute bundle path
	wantBundle, err := filepath.Abs(filepath.Join(projectDir, "knowledge"))
	if err != nil {
		t.Fatal(err)
	}
	for _, cfgFile := range []string{
		filepath.Join(projectDir, ".mcp.json"),
		filepath.Join(projectDir, ".cursor", "mcp.json"),
	} {
		raw, err := os.ReadFile(cfgFile)
		if err != nil {
			t.Fatalf("expected config file %s to exist: %v", cfgFile, err)
		}
		var doc struct {
			MCPServers map[string]struct {
				Command string   `json:"command"`
				Args    []string `json:"args"`
			} `json:"mcpServers"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("invalid JSON in %s: %v", cfgFile, err)
		}
		srv, ok := doc.MCPServers["okf-knowledge"]
		if !ok {
			t.Fatalf("okf-knowledge missing in %s", cfgFile)
		}
		if srv.Command != "okf" {
			t.Errorf("%s command = %q, want okf", cfgFile, srv.Command)
		}
		if len(srv.Args) != 3 || srv.Args[0] != "mcp" || srv.Args[1] != "--bundle" || srv.Args[2] != wantBundle {
			t.Errorf("%s args = %v, want [mcp --bundle %s]", cfgFile, srv.Args, wantBundle)
		}
	}
}

func TestRunAgentSetup_PreservesExistingAndCreatesBackup(t *testing.T) {
	projectDir, _ := chdirTemp(t)

	cfgPath := filepath.Join(projectDir, ".mcp.json")
	original := "{\n  \"otherKey\": true,\n  \"mcpServers\": {\n    \"postgres\": {\n      \"command\": \"pg-mcp\",\n      \"args\": []\n    }\n  }\n}\n"
	if err := os.WriteFile(cfgPath, []byte(original), 0644); err != nil {
		t.Fatal(err)
	}

	out := captureStdout(func() {
		err := RunAgent([]string{"setup", "--agent", "claude", "--bundle", "./knowledge", "--mcp-only"})
		if err != nil {
			t.Fatalf("RunAgent failed: %v", err)
		}
	})

	if !strings.Contains(out, cfgPath+".bak") {
		t.Errorf("expected summary to include backup path, got:\n%s", out)
	}

	// Backup exists with original contents
	bak, err := os.ReadFile(cfgPath + ".bak")
	if err != nil {
		t.Fatalf("expected backup file: %v", err)
	}
	if string(bak) != original {
		t.Errorf("backup mismatch:\ngot:  %q\nwant: %q", string(bak), original)
	}

	// Unrelated key and server preserved
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed["otherKey"] != true {
		t.Errorf("otherKey not preserved: %#v", parsed["otherKey"])
	}
	servers := parsed["mcpServers"].(map[string]any)
	if _, ok := servers["postgres"]; !ok {
		t.Errorf("existing postgres server not preserved")
	}
	if _, ok := servers["okf-knowledge"]; !ok {
		t.Errorf("okf-knowledge server not added")
	}

	// --mcp-only should not install skills
	if _, err := os.Stat(filepath.Join(projectDir, ".claude", "skills", "okf")); !os.IsNotExist(err) {
		t.Errorf("expected no skill directory with --mcp-only")
	}
}

func TestRunAgentSetup_DryRunLeavesFilesystemUnchanged(t *testing.T) {
	projectDir, _ := chdirTemp(t)

	// Create .claude marker so --agent auto detects Claude
	if err := os.MkdirAll(filepath.Join(projectDir, ".claude"), 0755); err != nil {
		t.Fatal(err)
	}

	out := captureStdout(func() {
		err := RunAgent([]string{"setup", "--agent", "auto", "--bundle", "./knowledge", "--dry-run"})
		if err != nil {
			t.Fatalf("dry-run failed: %v", err)
		}
	})

	if !strings.Contains(out, "Dry run") || !strings.Contains(out, ".mcp.json") {
		t.Errorf("expected dry-run preview output, got:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(projectDir, ".mcp.json")); !os.IsNotExist(err) {
		t.Errorf("expected .mcp.json not to be created in dry-run")
	}
	if _, err := os.Stat(filepath.Join(projectDir, ".claude", "skills", "okf")); !os.IsNotExist(err) {
		t.Errorf("expected skill not to be installed in dry-run")
	}
}

func TestRunAgentSetup_InvalidJSONRefusesWithoutModifying(t *testing.T) {
	projectDir, _ := chdirTemp(t)

	cfgPath := filepath.Join(projectDir, ".mcp.json")
	badJSON := `{"mcpServers": {broken`
	if err := os.WriteFile(cfgPath, []byte(badJSON), 0644); err != nil {
		t.Fatal(err)
	}

	err := RunAgent([]string{"setup", "--agent", "claude", "--bundle", "./knowledge"})
	if err == nil {
		t.Fatalf("expected error for malformed JSON, got nil")
	}
	if !strings.Contains(err.Error(), cfgPath) {
		t.Errorf("expected error to mention %s, got: %v", cfgPath, err)
	}

	after, readErr := os.ReadFile(cfgPath)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(after) != badJSON {
		t.Errorf("malformed config was modified")
	}
	// Pre-flight validation should also prevent partial skill installation
	if _, statErr := os.Stat(filepath.Join(projectDir, ".claude", "skills", "okf")); !os.IsNotExist(statErr) {
		t.Errorf("expected no skill files created when config validation fails")
	}
}

func TestRunAgentSetup_ClaudeDesktopNoSkills(t *testing.T) {
	projectDir, homeDir := chdirTemp(t)

	out := captureStdout(func() {
		err := RunAgent([]string{"setup", "--agent", "claude-desktop", "--bundle", "./knowledge"})
		if err != nil {
			t.Fatalf("claude-desktop setup failed: %v", err)
		}
	})

	if !strings.Contains(out, "skipped") {
		t.Errorf("expected skill skip message for claude-desktop, got:\n%s", out)
	}

	var wantCfg string
	switch runtime.GOOS {
	case "darwin":
		wantCfg = filepath.Join(homeDir, "Library", "Application Support", "Claude", "claude_desktop_config.json")
	case "windows":
		wantCfg = filepath.Join(homeDir, "AppData", "Roaming", "Claude", "claude_desktop_config.json")
	default:
		wantCfg = filepath.Join(homeDir, ".config", "Claude", "claude_desktop_config.json")
	}

	if _, err := os.Stat(wantCfg); err != nil {
		t.Fatalf("expected claude_desktop_config.json at %s: %v", wantCfg, err)
	}

	// Ensure no workspace skill folders were created
	for _, dir := range []string{".claude", ".cursor", ".agents"} {
		if _, err := os.Stat(filepath.Join(projectDir, dir)); !os.IsNotExist(err) {
			t.Errorf("unexpected skill directory %s created for claude-desktop", dir)
		}
	}
}

func TestRunAgentSetup_RemoteBundle(t *testing.T) {
	projectDir, _ := chdirTemp(t)

	err := RunAgent([]string{
		"setup",
		"--agent", "claude",
		"--remote",
		"--bundle", "acme/core",
		"--server-name", "acme-core",
		"--mcp-only",
	})
	if err != nil {
		t.Fatalf("remote setup failed: %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(projectDir, ".mcp.json"))
	if err != nil {
		t.Fatal(err)
	}

	var doc struct {
		MCPServers map[string]struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	srv, ok := doc.MCPServers["acme-core"]
	if !ok {
		t.Fatalf("acme-core server missing in %s", string(raw))
	}
	wantArgs := []string{"mcp", "--remote", "--bundle", "acme/core"}
	if strings.Join(srv.Args, " ") != strings.Join(wantArgs, " ") {
		t.Errorf("args = %v, want %v", srv.Args, wantArgs)
	}

	// Invalid remote bundle format fails
	if err := RunAgent([]string{"setup", "--agent", "claude", "--remote", "--bundle", "invalid-no-slash"}); err == nil {
		t.Errorf("expected error for invalid remote bundle format")
	}
}

func TestRunAgentSetup_GlobalScopeAndFlags(t *testing.T) {
	projectDir, homeDir := chdirTemp(t)

	// Mutually exclusive flags fail
	if err := RunAgent([]string{"setup", "--agent", "claude", "--skill-only", "--mcp-only"}); err == nil {
		t.Errorf("expected error when both --skill-only and --mcp-only are set")
	}

	// Invalid scope fails
	if err := RunAgent([]string{"setup", "--agent", "claude", "--scope", "workspace"}); err == nil {
		t.Errorf("expected error for invalid scope")
	}

	// Global scope with repeated --agent flags
	err := RunAgent([]string{
		"setup",
		"--agent", "claude",
		"--agent", "antigravity",
		"--scope", "global",
		"--bundle", "./knowledge",
		"--no-backup",
	})
	if err != nil {
		t.Fatalf("global scope setup failed: %v", err)
	}

	for _, p := range []string{
		filepath.Join(homeDir, ".claude.json"),
		filepath.Join(homeDir, ".claude", "skills", "okf", "SKILL.md"),
		filepath.Join(homeDir, ".gemini", "antigravity", "mcp_config.json"),
		filepath.Join(homeDir, ".agents", "skills", "okf", "SKILL.md"),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("expected global file %s to exist: %v", p, err)
		}
	}

	// Project directory should not have .mcp.json
	if _, err := os.Stat(filepath.Join(projectDir, ".mcp.json")); !os.IsNotExist(err) {
		t.Errorf("expected no project .mcp.json when --scope global")
	}
}

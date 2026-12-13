package mcpconfig_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/abcubed3/okf/pkg/mcpconfig"
)

func TestResolveConfigPath_AllAgentsAndOS(t *testing.T) {
	projectDir := filepath.Join("/workspace", "myproj")
	homeDir := filepath.Join("/users", "dev")

	tests := []struct {
		name  string
		agent mcpconfig.Agent
		scope mcpconfig.Scope
		env   mcpconfig.PathEnv
		want  string
	}{
		{
			name:  "claude project",
			agent: mcpconfig.AgentClaude,
			scope: mcpconfig.ScopeProject,
			env:   mcpconfig.PathEnv{GOOS: "linux", HomeDir: homeDir, ProjectDir: projectDir},
			want:  filepath.Join(projectDir, ".mcp.json"),
		},
		{
			name:  "claude global",
			agent: mcpconfig.AgentClaude,
			scope: mcpconfig.ScopeGlobal,
			env:   mcpconfig.PathEnv{GOOS: "linux", HomeDir: homeDir, ProjectDir: projectDir},
			want:  filepath.Join(homeDir, ".claude.json"),
		},
		{
			name:  "claude-desktop darwin",
			agent: mcpconfig.AgentClaudeDesktop,
			scope: mcpconfig.ScopeProject, // always resolves to OS global path
			env:   mcpconfig.PathEnv{GOOS: "darwin", HomeDir: homeDir, ProjectDir: projectDir},
			want:  filepath.Join(homeDir, "Library", "Application Support", "Claude", "claude_desktop_config.json"),
		},
		{
			name:  "claude-desktop linux default XDG",
			agent: mcpconfig.AgentClaudeDesktop,
			scope: mcpconfig.ScopeGlobal,
			env:   mcpconfig.PathEnv{GOOS: "linux", HomeDir: homeDir, ProjectDir: projectDir},
			want:  filepath.Join(homeDir, ".config", "Claude", "claude_desktop_config.json"),
		},
		{
			name:  "claude-desktop linux custom XDG_CONFIG_HOME",
			agent: mcpconfig.AgentClaudeDesktop,
			scope: mcpconfig.ScopeGlobal,
			env:   mcpconfig.PathEnv{GOOS: "linux", HomeDir: homeDir, XDGConfigHome: "/custom/xdg", ProjectDir: projectDir},
			want:  filepath.Join("/custom/xdg", "Claude", "claude_desktop_config.json"),
		},
		{
			name:  "claude-desktop windows APPDATA",
			agent: mcpconfig.AgentClaudeDesktop,
			scope: mcpconfig.ScopeGlobal,
			env:   mcpconfig.PathEnv{GOOS: "windows", HomeDir: homeDir, AppDataDir: "/users/dev/AppData/Roaming", ProjectDir: projectDir},
			want:  filepath.Join("/users/dev/AppData/Roaming", "Claude", "claude_desktop_config.json"),
		},
		{
			name:  "claude-desktop windows fallback without APPDATA",
			agent: mcpconfig.AgentClaudeDesktop,
			scope: mcpconfig.ScopeGlobal,
			env:   mcpconfig.PathEnv{GOOS: "windows", HomeDir: homeDir, ProjectDir: projectDir},
			want:  filepath.Join(homeDir, "AppData", "Roaming", "Claude", "claude_desktop_config.json"),
		},
		{
			name:  "cursor project",
			agent: mcpconfig.AgentCursor,
			scope: mcpconfig.ScopeProject,
			env:   mcpconfig.PathEnv{GOOS: "linux", HomeDir: homeDir, ProjectDir: projectDir},
			want:  filepath.Join(projectDir, ".cursor", "mcp.json"),
		},
		{
			name:  "cursor global",
			agent: mcpconfig.AgentCursor,
			scope: mcpconfig.ScopeGlobal,
			env:   mcpconfig.PathEnv{GOOS: "linux", HomeDir: homeDir, ProjectDir: projectDir},
			want:  filepath.Join(homeDir, ".cursor", "mcp.json"),
		},
		{
			name:  "antigravity project",
			agent: mcpconfig.AgentAntigravity,
			scope: mcpconfig.ScopeProject,
			env:   mcpconfig.PathEnv{GOOS: "linux", HomeDir: homeDir, ProjectDir: projectDir},
			want:  filepath.Join(projectDir, ".gemini", "antigravity", "mcp_config.json"),
		},
		{
			name:  "antigravity global",
			agent: mcpconfig.AgentAntigravity,
			scope: mcpconfig.ScopeGlobal,
			env:   mcpconfig.PathEnv{GOOS: "linux", HomeDir: homeDir, ProjectDir: projectDir},
			want:  filepath.Join(homeDir, ".gemini", "antigravity", "mcp_config.json"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := mcpconfig.ResolveConfigPath(tc.agent, tc.scope, tc.env)
			if err != nil {
				t.Fatalf("ResolveConfigPath unexpected error: %v", err)
			}
			if got != tc.want {
				t.Errorf("ResolveConfigPath = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestResolveSkillPath(t *testing.T) {
	env := mcpconfig.PathEnv{
		GOOS:       "linux",
		HomeDir:    "/users/dev",
		ProjectDir: "/workspace/myproj",
	}

	p, supported, err := mcpconfig.ResolveSkillPath(mcpconfig.AgentClaudeDesktop, mcpconfig.ScopeProject, env)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if supported || p != "" {
		t.Errorf("expected claude-desktop skill unsupported, got supported=%v path=%q", supported, p)
	}

	cases := []struct {
		agent mcpconfig.Agent
		scope mcpconfig.Scope
		want  string
	}{
		{mcpconfig.AgentClaude, mcpconfig.ScopeProject, filepath.Join("/workspace/myproj", ".claude", "skills", "okf")},
		{mcpconfig.AgentClaude, mcpconfig.ScopeGlobal, filepath.Join("/users/dev", ".claude", "skills", "okf")},
		{mcpconfig.AgentCursor, mcpconfig.ScopeProject, filepath.Join("/workspace/myproj", ".cursor", "skills", "okf")},
		{mcpconfig.AgentCursor, mcpconfig.ScopeGlobal, filepath.Join("/users/dev", ".cursor", "skills", "okf")},
		{mcpconfig.AgentAntigravity, mcpconfig.ScopeProject, filepath.Join("/workspace/myproj", ".agents", "skills", "okf")},
		{mcpconfig.AgentAntigravity, mcpconfig.ScopeGlobal, filepath.Join("/users/dev", ".agents", "skills", "okf")},
	}

	for _, tc := range cases {
		got, supported, err := mcpconfig.ResolveSkillPath(tc.agent, tc.scope, env)
		if err != nil {
			t.Fatalf("ResolveSkillPath(%s, %s) error: %v", tc.agent, tc.scope, err)
		}
		if !supported {
			t.Errorf("expected %s to support skills", tc.agent)
		}
		if got != tc.want {
			t.Errorf("ResolveSkillPath(%s, %s) = %q, want %q", tc.agent, tc.scope, got, tc.want)
		}
	}
}

func TestParseAgentsAndDetect(t *testing.T) {
	tmp := t.TempDir()
	proj := filepath.Join(tmp, "proj")
	home := filepath.Join(tmp, "home")
	if err := os.MkdirAll(filepath.Join(proj, ".claude"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".cursor"), 0755); err != nil {
		t.Fatal(err)
	}

	env := mcpconfig.PathEnv{
		GOOS:       "linux",
		HomeDir:    home,
		ProjectDir: proj,
	}

	// Auto-detect finds claude and cursor
	autoAgents, err := mcpconfig.ParseAgents([]string{"auto"}, env)
	if err != nil {
		t.Fatalf("ParseAgents(auto) error: %v", err)
	}
	if len(autoAgents) != 2 || autoAgents[0] != mcpconfig.AgentClaude || autoAgents[1] != mcpconfig.AgentCursor {
		t.Errorf("autoAgents = %v, want [claude cursor]", autoAgents)
	}

	// Comma-separated + repeated + aliases + deduplication
	parsed, err := mcpconfig.ParseAgents([]string{"claude-code,cursor", "claude", "agy"}, env)
	if err != nil {
		t.Fatalf("ParseAgents error: %v", err)
	}
	want := []mcpconfig.Agent{mcpconfig.AgentClaude, mcpconfig.AgentCursor, mcpconfig.AgentAntigravity}
	if len(parsed) != len(want) {
		t.Fatalf("parsed = %v, want %v", parsed, want)
	}
	for i := range want {
		if parsed[i] != want[i] {
			t.Errorf("parsed[%d] = %q, want %q", i, parsed[i], want[i])
		}
	}

	// Unsupported agent fails
	if _, err := mcpconfig.ParseAgents([]string{"unknown-ide"}, env); err == nil {
		t.Errorf("expected error for unsupported agent")
	}

	// Empty environment auto-detect fails with actionable error
	emptyEnv := mcpconfig.PathEnv{GOOS: "linux", HomeDir: filepath.Join(tmp, "empty-home"), ProjectDir: filepath.Join(tmp, "empty-proj")}
	if _, err := mcpconfig.ParseAgents([]string{"auto"}, emptyEnv); err == nil {
		t.Errorf("expected error when auto detects no agents")
	}
}

func TestBuildServerEntry(t *testing.T) {
	// Local bundle resolves to absolute path
	localEntry, err := mcpconfig.BuildServerEntry("./knowledge", false)
	if err != nil {
		t.Fatalf("BuildServerEntry local error: %v", err)
	}
	if localEntry.Command != "okf" {
		t.Errorf("Command = %q, want okf", localEntry.Command)
	}
	if len(localEntry.Args) != 3 || localEntry.Args[0] != "mcp" || localEntry.Args[1] != "--bundle" || !filepath.IsAbs(localEntry.Args[2]) {
		t.Errorf("unexpected local args: %v", localEntry.Args)
	}

	// Remote bundle validates <org>/<bundle>
	remoteEntry, err := mcpconfig.BuildServerEntry("acme/core", true)
	if err != nil {
		t.Fatalf("BuildServerEntry remote error: %v", err)
	}
	wantRemoteArgs := []string{"mcp", "--remote", "--bundle", "acme/core"}
	if strings.Join(remoteEntry.Args, " ") != strings.Join(wantRemoteArgs, " ") {
		t.Errorf("remote args = %v, want %v", remoteEntry.Args, wantRemoteArgs)
	}

	// Invalid remote bundle format fails
	for _, bad := range []string{".", "single-segment", "a/b/c", "/leading"} {
		if _, err := mcpconfig.BuildServerEntry(bad, true); err == nil {
			t.Errorf("expected error for invalid remote bundle %q", bad)
		}
	}
}

func TestMergeAndWrite_PreserveKeysBackupAndIdempotent(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, ".cursor", "mcp.json")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0755); err != nil {
		t.Fatal(err)
	}

	original := `{
  "theme": "dark",
  "mcpServers": {
    "existing-server": {
      "command": "npx",
      "args": ["-y", "some-mcp"]
    }
  }
}
`
	if err := os.WriteFile(cfgPath, []byte(original), 0644); err != nil {
		t.Fatal(err)
	}

	entry := mcpconfig.ServerEntry{
		Command: "okf",
		Args:    []string{"mcp", "--bundle", "/abs/knowledge"},
	}

	res, err := mcpconfig.MergeAndWrite(cfgPath, "okf-knowledge", entry, mcpconfig.WriteOptions{})
	if err != nil {
		t.Fatalf("MergeAndWrite failed: %v", err)
	}
	if !res.Existed {
		t.Errorf("expected Existed=true")
	}
	wantBak := cfgPath + ".bak"
	if res.BackupPath != wantBak {
		t.Errorf("BackupPath = %q, want %q", res.BackupPath, wantBak)
	}

	// Verify backup contains original content
	bakBytes, err := os.ReadFile(wantBak)
	if err != nil {
		t.Fatalf("failed to read backup file: %v", err)
	}
	if string(bakBytes) != original {
		t.Errorf("backup content mismatch:\ngot:  %q\nwant: %q", string(bakBytes), original)
	}

	// Verify merged config preserves unrelated keys and existing servers
	written, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("failed to read written config: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(written, &parsed); err != nil {
		t.Fatalf("written config is invalid JSON: %v", err)
	}
	if parsed["theme"] != "dark" {
		t.Errorf("unrelated top-level key 'theme' not preserved: %#v", parsed["theme"])
	}
	servers, ok := parsed["mcpServers"].(map[string]any)
	if !ok {
		t.Fatalf("mcpServers missing or not an object: %#v", parsed["mcpServers"])
	}
	if _, ok := servers["existing-server"]; !ok {
		t.Errorf("existing-server was not preserved")
	}
	okfSrv, ok := servers["okf-knowledge"].(map[string]any)
	if !ok {
		t.Fatalf("okf-knowledge server missing")
	}
	if okfSrv["command"] != "okf" {
		t.Errorf("command = %v, want okf", okfSrv["command"])
	}

	// Re-running with identical flags produces identical output (idempotent)
	res2, err := mcpconfig.MergeAndWrite(cfgPath, "okf-knowledge", entry, mcpconfig.WriteOptions{NoBackup: true})
	if err != nil {
		t.Fatalf("second MergeAndWrite failed: %v", err)
	}
	if res2.BackupPath != "" {
		t.Errorf("expected empty BackupPath with NoBackup=true, got %q", res2.BackupPath)
	}
	written2, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(written2) != string(written) {
		t.Errorf("expected idempotent output:\nfirst:\n%s\nsecond:\n%s", written, written2)
	}
}

func TestMergeAndWrite_DryRunDoesNotTouchDisk(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "newdir", "mcp.json")
	entry := mcpconfig.ServerEntry{
		Command: "okf",
		Args:    []string{"mcp", "--bundle", "/abs/knowledge"},
	}

	res, err := mcpconfig.MergeAndWrite(cfgPath, "okf-knowledge", entry, mcpconfig.WriteOptions{DryRun: true})
	if err != nil {
		t.Fatalf("DryRun MergeAndWrite failed: %v", err)
	}
	if !res.DryRun {
		t.Errorf("expected DryRun=true")
	}
	if len(res.Content) == 0 {
		t.Errorf("expected non-empty rendered preview content")
	}
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Errorf("expected config file not to exist after dry-run")
	}
	if _, err := os.Stat(filepath.Dir(cfgPath)); !os.IsNotExist(err) {
		t.Errorf("expected parent directory not to be created after dry-run")
	}
}

func TestMergeAndWrite_MalformedJSONRefused(t *testing.T) {
	cases := []struct {
		name    string
		content string
	}{
		{"syntax error", `{"mcpServers": {`},
		{"top-level array", `[1, 2, 3]`},
		{"top-level null", `null`},
		{"empty file", ``},
		{"mcpServers not object", `{"mcpServers": ["a", "b"]}`},
		{"mcpServers null", `{"mcpServers": null}`},
	}

	entry := mcpconfig.ServerEntry{Command: "okf", Args: []string{"mcp", "--bundle", "/abs/knowledge"}}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			cfgPath := filepath.Join(tmp, "mcp.json")
			if err := os.WriteFile(cfgPath, []byte(tc.content), 0644); err != nil {
				t.Fatal(err)
			}

			_, err := mcpconfig.MergeAndWrite(cfgPath, "okf-knowledge", entry, mcpconfig.WriteOptions{})
			if err == nil {
				t.Fatalf("expected error for malformed JSON (%s), got nil", tc.name)
			}
			if !strings.Contains(err.Error(), cfgPath) {
				t.Errorf("error %q should include file path %q", err.Error(), cfgPath)
			}

			// File must remain completely unmodified and no backup created
			after, readErr := os.ReadFile(cfgPath)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if string(after) != tc.content {
				t.Errorf("malformed file was modified: got %q, want %q", string(after), tc.content)
			}
			if _, statErr := os.Stat(cfgPath + ".bak"); !os.IsNotExist(statErr) {
				t.Errorf("expected no backup file to be created on malformed JSON")
			}
		})
	}
}

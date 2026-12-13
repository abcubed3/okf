// Package mcpconfig resolves AI coding agent configuration paths and safely
// merges OKF MCP server entries into client JSON configuration files.
package mcpconfig

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/abcubed3/okf/pkg/internal/links"
	"github.com/abcubed3/okf/pkg/skill"
)

// Agent identifies a supported AI coding agent or MCP client.
type Agent string

const (
	AgentClaude        Agent = "claude"
	AgentClaudeDesktop Agent = "claude-desktop"
	AgentCursor        Agent = "cursor"
	AgentAntigravity   Agent = "antigravity"
)

// AllAgents lists all supported agents in deterministic order.
var AllAgents = []Agent{
	AgentClaude,
	AgentClaudeDesktop,
	AgentCursor,
	AgentAntigravity,
}

// Scope controls whether configuration targets the current project or user-global paths.
type Scope string

const (
	ScopeProject Scope = "project"
	ScopeGlobal  Scope = "global"
)

// PathEnv captures OS and directory inputs needed to resolve agent paths.
// Tests can populate this struct directly to verify cross-platform behavior.
type PathEnv struct {
	GOOS          string
	HomeDir       string
	ProjectDir    string
	XDGConfigHome string
	AppDataDir    string
}

// DefaultPathEnv constructs a PathEnv from the current process environment.
func DefaultPathEnv() (PathEnv, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return PathEnv{}, fmt.Errorf("failed to determine working directory: %w", err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	return PathEnv{
		GOOS:          runtime.GOOS,
		HomeDir:       home,
		ProjectDir:    cwd,
		XDGConfigHome: os.Getenv("XDG_CONFIG_HOME"),
		AppDataDir:    os.Getenv("APPDATA"),
	}, nil
}

// ServerEntry represents an MCP server configuration entry under "mcpServers".
type ServerEntry struct {
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

// WriteOptions controls how MergeAndWrite modifies an MCP config file.
type WriteOptions struct {
	DryRun   bool
	NoBackup bool
}

// WriteResult describes the outcome (or dry-run plan) of updating an MCP config file.
type WriteResult struct {
	ConfigPath string
	BackupPath string
	Existed    bool
	DryRun     bool
	Content    []byte
}

// ParseScope validates and normalizes a scope string ("project" or "global").
func ParseScope(raw string) (Scope, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(ScopeProject):
		return ScopeProject, nil
	case string(ScopeGlobal):
		return ScopeGlobal, nil
	default:
		return "", fmt.Errorf("invalid scope %q: expected \"project\" or \"global\"", raw)
	}
}

// ParseAgents parses comma-separated or repeated agent values into a deduplicated
// ordered list of supported agents. Passing "auto" (or an empty slice) triggers
// auto-detection against env.
func ParseAgents(raw []string, env PathEnv) ([]Agent, error) {
	var tokens []string
	for _, item := range raw {
		for part := range strings.SplitSeq(item, ",") {
			if trimmed := strings.ToLower(strings.TrimSpace(part)); trimmed != "" {
				tokens = append(tokens, trimmed)
			}
		}
	}
	if len(tokens) == 0 {
		tokens = []string{"auto"}
	}

	var result []Agent
	seen := make(map[Agent]bool)
	add := func(a Agent) {
		if !seen[a] {
			seen[a] = true
			result = append(result, a)
		}
	}

	for _, tok := range tokens {
		switch tok {
		case "auto":
			detected := DetectAgents(env)
			if len(detected) == 0 {
				return nil, fmt.Errorf("no supported AI agents detected automatically; specify --agent with one or more of: claude, claude-desktop, cursor, antigravity")
			}
			for _, a := range detected {
				add(a)
			}
		case "claude", "claude-code":
			add(AgentClaude)
		case "claude-desktop":
			add(AgentClaudeDesktop)
		case "cursor":
			add(AgentCursor)
		case "antigravity", "agy":
			add(AgentAntigravity)
		default:
			return nil, fmt.Errorf("unsupported agent %q: supported values are claude, claude-desktop, cursor, antigravity, auto", tok)
		}
	}

	return result, nil
}

// DetectAgents inspects workspace and user-home markers to detect installed agents.
func DetectAgents(env PathEnv) []Agent {
	var detected []Agent

	if anyPathExists(
		joinIfBase(env.ProjectDir, ".claude"),
		joinIfBase(env.ProjectDir, ".mcp.json"),
		joinIfBase(env.HomeDir, ".claude"),
		joinIfBase(env.HomeDir, ".claude.json"),
	) {
		detected = append(detected, AgentClaude)
	}

	if desktopPath, err := ResolveConfigPath(AgentClaudeDesktop, ScopeGlobal, env); err == nil {
		if anyPathExists(desktopPath, filepath.Dir(desktopPath)) {
			detected = append(detected, AgentClaudeDesktop)
		}
	}

	if anyPathExists(
		joinIfBase(env.ProjectDir, ".cursor"),
		joinIfBase(env.HomeDir, ".cursor"),
		joinIfBase(env.HomeDir, ".cursor", "mcp.json"),
	) {
		detected = append(detected, AgentCursor)
	}

	if anyPathExists(
		joinIfBase(env.ProjectDir, ".agents"),
		joinIfBase(env.ProjectDir, ".gemini", "antigravity"),
		joinIfBase(env.HomeDir, ".gemini", "antigravity"),
	) {
		detected = append(detected, AgentAntigravity)
	}

	return detected
}

// SupportsSkill reports whether the agent supports workspace/user OKF Agent Skill files.
func SupportsSkill(agent Agent) bool {
	switch agent {
	case AgentClaude, AgentCursor, AgentAntigravity:
		return true
	default:
		return false
	}
}

// ResolveSkillPath returns the destination directory for installing the official OKF skill
// for the given agent and scope. The second return value is false if the agent does not
// support skill installation (e.g. claude-desktop).
func ResolveSkillPath(agent Agent, scope Scope, env PathEnv) (string, bool, error) {
	if !SupportsSkill(agent) {
		return "", false, nil
	}

	rel := skill.ResolveSkillInstallPath(skill.InstallOptions{Platform: string(agent)})
	switch scope {
	case ScopeGlobal:
		if strings.TrimSpace(env.HomeDir) == "" {
			return "", true, fmt.Errorf("cannot resolve global skill path for %s: home directory is unknown", agent)
		}
		return filepath.Join(env.HomeDir, rel), true, nil
	default:
		if strings.TrimSpace(env.ProjectDir) == "" {
			return "", true, fmt.Errorf("cannot resolve project skill path for %s: project directory is unknown", agent)
		}
		return filepath.Join(env.ProjectDir, rel), true, nil
	}
}

// ResolveConfigPath returns the MCP JSON configuration file path for the given agent,
// scope, and OS environment.
func ResolveConfigPath(agent Agent, scope Scope, env PathEnv) (string, error) {
	goos := env.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}

	switch agent {
	case AgentClaude:
		if scope == ScopeGlobal {
			if strings.TrimSpace(env.HomeDir) == "" {
				return "", fmt.Errorf("cannot resolve global config path for %s: home directory is unknown", agent)
			}
			return filepath.Join(env.HomeDir, ".claude.json"), nil
		}
		if strings.TrimSpace(env.ProjectDir) == "" {
			return "", fmt.Errorf("cannot resolve project config path for %s: project directory is unknown", agent)
		}
		return filepath.Join(env.ProjectDir, ".mcp.json"), nil

	case AgentClaudeDesktop:
		// Claude Desktop only uses its OS-specific global config file.
		switch goos {
		case "darwin":
			if strings.TrimSpace(env.HomeDir) == "" {
				return "", fmt.Errorf("cannot resolve config path for %s: home directory is unknown", agent)
			}
			return filepath.Join(env.HomeDir, "Library", "Application Support", "Claude", "claude_desktop_config.json"), nil
		case "windows":
			base := strings.TrimSpace(env.AppDataDir)
			if base == "" {
				if strings.TrimSpace(env.HomeDir) == "" {
					return "", fmt.Errorf("cannot resolve config path for %s: APPDATA and home directory are unknown", agent)
				}
				base = filepath.Join(env.HomeDir, "AppData", "Roaming")
			}
			return filepath.Join(base, "Claude", "claude_desktop_config.json"), nil
		default:
			base := strings.TrimSpace(env.XDGConfigHome)
			if base == "" {
				if strings.TrimSpace(env.HomeDir) == "" {
					return "", fmt.Errorf("cannot resolve config path for %s: XDG_CONFIG_HOME and home directory are unknown", agent)
				}
				base = filepath.Join(env.HomeDir, ".config")
			}
			return filepath.Join(base, "Claude", "claude_desktop_config.json"), nil
		}

	case AgentCursor:
		if scope == ScopeGlobal {
			if strings.TrimSpace(env.HomeDir) == "" {
				return "", fmt.Errorf("cannot resolve global config path for %s: home directory is unknown", agent)
			}
			return filepath.Join(env.HomeDir, ".cursor", "mcp.json"), nil
		}
		if strings.TrimSpace(env.ProjectDir) == "" {
			return "", fmt.Errorf("cannot resolve project config path for %s: project directory is unknown", agent)
		}
		return filepath.Join(env.ProjectDir, ".cursor", "mcp.json"), nil

	case AgentAntigravity:
		if scope == ScopeGlobal {
			if strings.TrimSpace(env.HomeDir) == "" {
				return "", fmt.Errorf("cannot resolve global config path for %s: home directory is unknown", agent)
			}
			return filepath.Join(env.HomeDir, ".gemini", "antigravity", "mcp_config.json"), nil
		}
		if strings.TrimSpace(env.ProjectDir) == "" {
			return "", fmt.Errorf("cannot resolve project config path for %s: project directory is unknown", agent)
		}
		return filepath.Join(env.ProjectDir, ".gemini", "antigravity", "mcp_config.json"), nil

	default:
		return "", fmt.Errorf("unsupported agent %q", agent)
	}
}

// BuildServerEntry constructs the MCP server entry for either a local bundle path
// (resolved to an absolute path) or a remote OKF Hub bundle (<org>/<bundle>).
// Secrets and API keys are never written into the generated configuration.
func BuildServerEntry(bundle string, remote bool) (ServerEntry, error) {
	trimmed := strings.TrimSpace(bundle)
	if trimmed == "" {
		trimmed = "."
	}

	if remote {
		bundleID, err := links.ParseBundleID(trimmed)
		if err != nil {
			return ServerEntry{}, fmt.Errorf("invalid remote bundle %q: %w", bundle, err)
		}
		return ServerEntry{
			Command: "okf",
			Args:    []string{"mcp", "--remote", "--bundle", bundleID},
		}, nil
	}

	absPath, err := filepath.Abs(trimmed)
	if err != nil {
		return ServerEntry{}, fmt.Errorf("failed to resolve absolute bundle path for %q: %w", bundle, err)
	}
	return ServerEntry{
		Command: "okf",
		Args:    []string{"mcp", "--bundle", absPath},
	}, nil
}

// PlanMerge reads and validates any existing JSON config at configPath and returns
// the merged JSON output without modifying the filesystem.
func PlanMerge(configPath, serverName string, entry ServerEntry, opts WriteOptions) (*WriteResult, []byte, os.FileMode, error) {
	if strings.TrimSpace(serverName) == "" {
		return nil, nil, 0, fmt.Errorf("server name must not be empty")
	}

	root := make(map[string]any)
	var origBytes []byte
	fileMode := os.FileMode(0644)
	existed := false

	info, statErr := os.Stat(configPath)
	if statErr == nil {
		if info.IsDir() {
			return nil, nil, 0, fmt.Errorf("config path %s is a directory, expected a JSON file", configPath)
		}
		existed = true
		fileMode = info.Mode().Perm()
		raw, err := os.ReadFile(configPath)
		if err != nil {
			return nil, nil, 0, fmt.Errorf("failed to read %s: %w", configPath, err)
		}
		origBytes = raw

		if err := json.Unmarshal(raw, &root); err != nil {
			return nil, nil, 0, fmt.Errorf("malformed JSON in %s: %w", configPath, err)
		}
		if root == nil {
			return nil, nil, 0, fmt.Errorf("malformed JSON in %s: expected a top-level JSON object, got null", configPath)
		}
	} else if !os.IsNotExist(statErr) {
		return nil, nil, 0, fmt.Errorf("failed to stat %s: %w", configPath, statErr)
	}

	var mcpServers map[string]any
	if existingServers, ok := root["mcpServers"]; ok {
		cast, ok := existingServers.(map[string]any)
		if !ok || cast == nil {
			return nil, nil, 0, fmt.Errorf("malformed JSON in %s: expected \"mcpServers\" to be a JSON object", configPath)
		}
		mcpServers = cast
	} else {
		mcpServers = make(map[string]any)
		root["mcpServers"] = mcpServers
	}

	mcpServers[serverName] = entry

	rendered, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return nil, nil, 0, fmt.Errorf("failed to encode JSON for %s: %w", configPath, err)
	}
	rendered = append(rendered, '\n')

	res := &WriteResult{
		ConfigPath: configPath,
		Existed:    existed,
		DryRun:     opts.DryRun,
		Content:    rendered,
	}
	if existed && !opts.NoBackup {
		res.BackupPath = configPath + ".bak"
	}

	return res, origBytes, fileMode, nil
}

// MergeAndWrite reads an existing MCP client JSON config (if present), upserts
// mcpServers.<serverName> while preserving all other keys, optionally writes a .bak
// backup of the original file, and atomically replaces the target file.
func MergeAndWrite(configPath, serverName string, entry ServerEntry, opts WriteOptions) (*WriteResult, error) {
	res, origBytes, fileMode, err := PlanMerge(configPath, serverName, entry, opts)
	if err != nil {
		return nil, err
	}

	if opts.DryRun {
		return res, nil
	}

	if res.BackupPath != "" {
		if err := writeFileAtomic(res.BackupPath, origBytes, fileMode); err != nil {
			return nil, fmt.Errorf("failed to write backup %s: %w", res.BackupPath, err)
		}
	}

	if err := writeFileAtomic(configPath, res.Content, fileMode); err != nil {
		return nil, fmt.Errorf("failed to write %s: %w", configPath, err)
	}

	return res, nil
}

func writeFileAtomic(targetPath string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("failed to create directory %s: %w", dir, err)
	}

	tmp, err := os.CreateTemp(dir, ".okf-mcpconfig-*.tmp")
	if err != nil {
		return fmt.Errorf("failed to create temporary file in %s: %w", dir, err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("failed to write temporary file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("failed to sync temporary file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("failed to close temporary file: %w", err)
	}
	if err := os.Chmod(tmpPath, perm); err != nil {
		return fmt.Errorf("failed to set permissions on temporary file: %w", err)
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return fmt.Errorf("failed to rename temporary file to %s: %w", targetPath, err)
	}

	cleanup = false
	return nil
}

func joinIfBase(base string, elems ...string) string {
	if strings.TrimSpace(base) == "" {
		return ""
	}
	parts := append([]string{base}, elems...)
	return filepath.Join(parts...)
}

func anyPathExists(paths ...string) bool {
	for _, p := range paths {
		if p == "" {
			continue
		}
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}

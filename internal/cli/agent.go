package cli

import (
	"errors"
	"flag"
	"fmt"
	"strings"

	"github.com/abcubed3/okf/pkg/mcpconfig"
	"github.com/abcubed3/okf/pkg/skill"
)

type stringListFlag []string

func (s *stringListFlag) String() string {
	return strings.Join(*s, ",")
}

func (s *stringListFlag) Set(value string) error {
	*s = append(*s, value)
	return nil
}

func printAgentUsage() {
	fmt.Println("Usage: okf agent <subcommand> [flags]")
	fmt.Println("\nAvailable Subcommands:")
	fmt.Println("  setup    Install the OKF Agent Skill and register the OKF MCP server for AI coding agents")
	fmt.Println("\nFlags for 'setup':")
	fmt.Println("  --agent <list>        Target agents: claude, claude-desktop, cursor, antigravity, or auto")
	fmt.Println("                        (comma-separated or repeated; default: auto)")
	fmt.Println("  --bundle <path|id>    Local bundle directory or <org>/<bundle> with --remote (default '.')")
	fmt.Println("  --remote              Register the hosted OKF Hub MCP stdio bridge (--remote)")
	fmt.Println("  --scope <scope>       Configuration scope: 'project' or 'global' (default 'project')")
	fmt.Println("  --server-name <name>  MCP server key under mcpServers (default 'okf-knowledge')")
	fmt.Println("  --dry-run             Preview planned changes without modifying the filesystem")
	fmt.Println("  --skill-only          Only install Agent Skill files; skip MCP config updates")
	fmt.Println("  --mcp-only            Only update MCP config files; skip Agent Skill installation")
	fmt.Println("  --no-backup           Skip creating a .bak backup before modifying existing MCP configs")
}

// RunAgent handles the 'okf agent' subcommand.
func RunAgent(args []string) error {
	if len(args) < 1 {
		printAgentUsage()
		return fmt.Errorf("missing agent subcommand")
	}

	subcommand := args[0]
	cmdArgs := args[1:]

	switch subcommand {
	case "setup":
		return runAgentSetup(cmdArgs)
	case "help", "-h", "--help":
		printAgentUsage()
		return nil
	default:
		printAgentUsage()
		return fmt.Errorf("unknown agent subcommand: %s", subcommand)
	}
}

type agentSetupPlan struct {
	agent       mcpconfig.Agent
	skillPath   string
	wantSkill   bool
	configPath  string
	wantMCP     bool
	mergeResult *mcpconfig.WriteResult
}

func runAgentSetup(args []string) error {
	fs := flag.NewFlagSet("agent setup", flag.ContinueOnError)
	fs.Usage = printAgentUsage

	var agentFlags stringListFlag
	fs.Var(&agentFlags, "agent", "Target agent(s): claude, claude-desktop, cursor, antigravity, auto (comma-separated or repeated)")
	bundleFlag := fs.String("bundle", ".", "Path to local OKF bundle directory, or <org>/<bundle> when --remote is set")
	remoteFlag := fs.Bool("remote", false, "Register a remote OKF Hub bundle via okf mcp --remote")
	scopeFlag := fs.String("scope", string(mcpconfig.ScopeProject), "Configuration scope: 'project' or 'global'")
	serverNameFlag := fs.String("server-name", "okf-knowledge", "Server key name under mcpServers")
	dryRunFlag := fs.Bool("dry-run", false, "Print planned changes without writing to disk")
	skillOnlyFlag := fs.Bool("skill-only", false, "Only install Agent Skill files; skip MCP configuration")
	mcpOnlyFlag := fs.Bool("mcp-only", false, "Only update MCP configuration; skip Agent Skill installation")
	noBackupFlag := fs.Bool("no-backup", false, "Do not create a .bak backup before modifying existing MCP config files")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	if *skillOnlyFlag && *mcpOnlyFlag {
		return fmt.Errorf("--skill-only and --mcp-only cannot be used together")
	}

	scope, err := mcpconfig.ParseScope(*scopeFlag)
	if err != nil {
		return err
	}

	serverName := strings.TrimSpace(*serverNameFlag)
	if serverName == "" {
		return fmt.Errorf("--server-name must not be empty")
	}

	env, err := mcpconfig.DefaultPathEnv()
	if err != nil {
		return err
	}

	agents, err := mcpconfig.ParseAgents(agentFlags, env)
	if err != nil {
		return err
	}

	var entry mcpconfig.ServerEntry
	if !*skillOnlyFlag {
		entry, err = mcpconfig.BuildServerEntry(*bundleFlag, *remoteFlag)
		if err != nil {
			return err
		}
	}

	writeOpts := mcpconfig.WriteOptions{
		DryRun:   *dryRunFlag,
		NoBackup: *noBackupFlag,
	}

	// Pre-flight planning and validation before mutating any files on disk.
	plans := make([]agentSetupPlan, 0, len(agents))
	for _, agent := range agents {
		plan := agentSetupPlan{agent: agent}

		if !*mcpOnlyFlag {
			skillPath, supported, err := mcpconfig.ResolveSkillPath(agent, scope, env)
			if err != nil {
				return err
			}
			if supported {
				plan.wantSkill = true
				plan.skillPath = skillPath
			}
		}

		if !*skillOnlyFlag {
			cfgPath, err := mcpconfig.ResolveConfigPath(agent, scope, env)
			if err != nil {
				return err
			}
			mergeRes, _, _, err := mcpconfig.PlanMerge(cfgPath, serverName, entry, writeOpts)
			if err != nil {
				return err
			}
			plan.wantMCP = true
			plan.configPath = cfgPath
			plan.mergeResult = mergeRes
		}

		plans = append(plans, plan)
	}

	if *dryRunFlag {
		fmt.Println("Dry run — no files were modified:")
		for _, p := range plans {
			fmt.Printf("\n[%s]\n", p.agent)
			if !*mcpOnlyFlag {
				if p.wantSkill {
					fmt.Printf("  Skill:  would install to %s\n", p.skillPath)
				} else {
					fmt.Printf("  Skill:  skipped (not supported by %s)\n", p.agent)
				}
			}
			if p.wantMCP {
				action := "create"
				if p.mergeResult.Existed {
					action = "update"
				}
				fmt.Printf("  MCP:    would %s %s (server: %s)\n", action, p.configPath, serverName)
				if p.mergeResult.BackupPath != "" {
					fmt.Printf("  Backup: would write %s\n", p.mergeResult.BackupPath)
				}
				fmt.Printf("  JSON:\n%s", indentLines(string(p.mergeResult.Content), "    "))
			}
		}
		return nil
	}

	// Execute skill installations and MCP config writes.
	fmt.Println("OKF Agent Setup Summary:")
	for _, p := range plans {
		fmt.Printf("\n[%s]\n", p.agent)

		if !*mcpOnlyFlag {
			if p.wantSkill {
				installedDir, err := skill.InstallOfficialSkill(skill.InstallOptions{
					TargetDir: p.skillPath,
					Platform:  string(p.agent),
				})
				if err != nil {
					return fmt.Errorf("failed to install OKF skill for %s: %w", p.agent, err)
				}
				fmt.Printf("  Skill:  installed to %s\n", installedDir)
			} else {
				fmt.Printf("  Skill:  skipped (not supported by %s)\n", p.agent)
			}
		}

		if p.wantMCP {
			res, err := mcpconfig.MergeAndWrite(p.configPath, serverName, entry, writeOpts)
			if err != nil {
				return fmt.Errorf("failed to update MCP config for %s: %w", p.agent, err)
			}
			action := "created"
			if res.Existed {
				action = "updated"
			}
			fmt.Printf("  MCP:    %s %s (server: %s)\n", action, res.ConfigPath, serverName)
			if res.BackupPath != "" {
				fmt.Printf("  Backup: %s\n", res.BackupPath)
			}
		}
	}

	return nil
}

func indentLines(text, prefix string) string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	for i, line := range lines {
		lines[i] = prefix + line
	}
	return strings.Join(lines, "\n") + "\n"
}

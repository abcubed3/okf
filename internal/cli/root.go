package cli

import (
	"errors"
	"flag"
	"fmt"
)

var (
	Version = "dev"
	Commit  = "none"
	Date    = "unknown"
)

func Execute(args []string, version, commit, date string) error {
	Version = version
	Commit = commit
	Date = date

	if len(args) == 0 {
		printUsage()
		return nil
	}

	subcommand := args[0]
	cmdArgs := args[1:]

	var err error
	switch subcommand {
	case "init":
		err = RunInit(cmdArgs)
	case "lint":
		err = RunLint(cmdArgs)
	case "inspect":
		err = RunInspect(cmdArgs)
	case "harvest":
		err = RunHarvest(cmdArgs)
	case "assemble":
		err = RunAssemble(cmdArgs)
	case "server", "mcp":
		err = RunServer(cmdArgs)
	case "lsp":
		err = RunLsp(cmdArgs)
	case "doc":
		err = RunDoc(cmdArgs)
	case "sync":
		err = RunSync(cmdArgs)
	case "export":
		err = RunExport(cmdArgs)
	case "diff":
		err = RunDiff(cmdArgs)
	case "merge":
		err = RunMerge(cmdArgs)
	case "publish":
		err = RunPublish(cmdArgs)
	case "push":
		err = RunPush(cmdArgs)
	case "pull":
		err = RunPull(cmdArgs)
	case "search":
		err = RunSearch(cmdArgs)
	case "skill":
		err = RunSkill(cmdArgs)
	case "agent":
		err = RunAgent(cmdArgs)
	case "ask":
		err = RunAsk(cmdArgs)
	case "auth":
		err = RunAuth(cmdArgs)
	case "version", "-v", "--version", "-version":
		printVersion()
		return nil
	case "help", "-h", "--help":
		printUsage()
		return nil
	default:
		fmt.Printf("Unknown command: %s\n\n", subcommand)
		printUsage()
		return fmt.Errorf("unknown command: %s", subcommand)
	}

	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	return err
}

func printVersion() {
	fmt.Printf("okf version %s (commit: %s, built at: %s)\n", Version, Commit, Date)
}

func printUsage() {
	fmt.Println("OKF CLI — Open Knowledge Format Tool")
	fmt.Println("\nUsage:")
	fmt.Println("  okf <command> [arguments]")
	fmt.Println("\nAvailable Commands:")
	fmt.Println("  init [path] [flags]      Scaffold a new OKF v0.3 knowledge bundle from embedded templates")
	fmt.Println("  lint [path]              Validate an OKF knowledge bundle directory (defaults to '.')")
	fmt.Println("  inspect [flags] [path]   Inspect bundle summary metrics or filter concepts as JSON")
	fmt.Println("  harvest <type> [flags]   Harvest metadata and generate OKF concepts")
	fmt.Println("  assemble <id> [flags]    Assemble dynamic context from a concept ID")
	fmt.Println("  lsp                      Start the OKF Language Server Protocol implementation")
	fmt.Println("  mcp [flags]              Start the OKF MCP (Model Context Protocol) Server")
	fmt.Println("  doc [serve] [flags]      Compile or locally preview an OKF documentation portal with live reload")
	fmt.Println("  sync [flags]             Start the bi-directional knowledge sync daemon")
	fmt.Println("  export <type> [flags]    Export OKF bundles to other structured metadata formats")
	fmt.Println("  diff <path-a> <path-b>   Compare two OKF bundles for drift")
	fmt.Println("  merge <path-a> <path-b>  Merge two OKF bundles together")
	fmt.Println("  auth <subcommand> [...]  Authenticate with the OKF Hub (login, logout, status)")
	fmt.Println("  publish [path] [flags]   Publish an OKF bundle to the Hub")
	fmt.Println("  push [path] [flags]      Push incremental updates to an OKF bundle")
	fmt.Println("  pull <uri> [flags]       Pull an OKF bundle from the Hub")
	fmt.Println("  search [query] [flags]   Search public and private OKF bundles on the Hub")
	fmt.Println("  skill <subcommand> [...] Manage AI Agent Skills (export bundle to SKILL.md, install official skill)")
	fmt.Println("  agent <subcommand> [...] Configure AI coding agents (install OKF skill and register MCP server)")
	fmt.Println("  ask \"<question>\" [flags] Ask grounded questions over the OKF knowledge graph")
	fmt.Println("  version, -v, --version   Print version information")
	fmt.Println("  help, -h, --help         Display help information")
}

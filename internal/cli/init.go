package cli

import (
	"flag"
	"fmt"
	"strings"

	"github.com/abcubed3/okf/pkg/scaffold"
)

func printInitUsage() {
	fmt.Println("Usage: okf init [path] [flags]")
	fmt.Println("\nScaffold a new OKF v0.3 knowledge bundle from embedded templates.")
	fmt.Println("\nFlags:")
	fmt.Printf("  --template <name>       Starter template: %s (default %q)\n",
		strings.Join(scaffold.ValidTemplates(), ", "), scaffold.TemplateMinimal)
	fmt.Println("  --title <title>         Bundle title written to root index.md")
	fmt.Println("  --description <desc>    Bundle description written to root index.md")
	fmt.Println("  --license <spdx>        Bundle license identifier written to root index.md (default \"Apache-2.0\")")
	fmt.Println("  --with-config           Generate a commented okf.yaml sync configuration file")
	fmt.Println("  --config-only           Write only okf.yaml without scaffolding bundle Markdown files")
	fmt.Println("  --with-gitignore        Generate a .gitignore excluding .okf/, .env, and docs/")
	fmt.Println("  --force                 Overwrite existing files if present")
}

// RunInit handles the 'init' subcommand, scaffolding an OKF v0.3 bundle or config.
func RunInit(args []string) error {
	if len(args) > 0 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help") {
		printInitUsage()
		return nil
	}

	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.Usage = printInitUsage

	templateName := fs.String("template", scaffold.TemplateMinimal, "Starter template (minimal, analytics, service)")
	title := fs.String("title", "", "Bundle title for root index.md")
	description := fs.String("description", "", "Bundle description for root index.md")
	license := fs.String("license", "Apache-2.0", "Bundle license for root index.md")
	withConfig := fs.Bool("with-config", false, "Generate a commented okf.yaml configuration file")
	configOnly := fs.Bool("config-only", false, "Generate only okf.yaml without overwriting bundle Markdown files")
	withGitignore := fs.Bool("with-gitignore", false, "Generate a .gitignore file for .okf/, .env, and docs/")
	force := fs.Bool("force", false, "Overwrite existing files")

	flagArgs, positional := partitionInitFlags(args)
	if err := fs.Parse(flagArgs); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}

	positional = append(positional, fs.Args()...)
	if len(positional) > 1 {
		return fmt.Errorf("expected at most one target directory, got %d (%s)", len(positional), strings.Join(positional, ", "))
	}

	targetDir := "."
	if len(positional) == 1 {
		targetDir = positional[0]
	}

	res, err := scaffold.Init(scaffold.Options{
		Dir:           targetDir,
		Template:      *templateName,
		Title:         *title,
		Description:   *description,
		License:       *license,
		WithConfig:    *withConfig,
		ConfigOnly:    *configOnly,
		WithGitignore: *withGitignore,
		Force:         *force,
	})
	if err != nil {
		return err
	}

	fmt.Printf("Initialized OKF bundle in %s:\n", res.Dir)
	for _, f := range res.Files {
		fmt.Printf("  - %s\n", f)
	}

	if *configOnly {
		fmt.Println("\nNext step: edit okf.yaml to enable connectors, then run `okf sync`.")
	} else {
		fmt.Printf("\nNext step: run `okf lint %s --strict` to validate your bundle.\n", res.Dir)
	}

	return nil
}

// partitionInitFlags separates CLI flags (and their values) from positional directory arguments,
// allowing flags to appear before or after the target directory path.
func partitionInitFlags(args []string) ([]string, []string) {
	flagsWithValues := map[string]bool{
		"-template": true, "--template": true,
		"-title": true, "--title": true,
		"-description": true, "--description": true,
		"-license": true, "--license": true,
	}

	var flags []string
	var positional []string

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			if strings.Contains(arg, "=") {
				flags = append(flags, arg)
				continue
			}
			if flagsWithValues[arg] {
				flags = append(flags, arg)
				if i+1 < len(args) {
					i++
					flags = append(flags, args[i])
				}
				continue
			}
			flags = append(flags, arg)
		} else {
			positional = append(positional, arg)
		}
	}

	return flags, positional
}

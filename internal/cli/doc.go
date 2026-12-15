package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/abcubed3/okf/pkg/generator"
	"github.com/abcubed3/okf/pkg/parser"
	"github.com/abcubed3/okf/pkg/projectconfig"
)

func printDocUsage() {
	fmt.Println("Usage:")
	fmt.Println("  okf doc [path] [flags]         Compile an OKF bundle into an interactive documentation portal")
	fmt.Println("  okf doc serve [path] [flags]   Build and serve the documentation portal locally with live reload")
	fmt.Println("\nFlags for 'okf doc':")
	fmt.Println("  --bundle <path>       Path to the OKF knowledge bundle directory (default '.')")
	fmt.Println("  -o, --output <path>   Output directory for generated documentation portal (default 'docs')")
	fmt.Println("  --config <path>       Path to okf.yaml project configuration file")
	fmt.Println("  --ignore <pattern>    Additional gitignore-style pattern to exclude (repeatable)")
	fmt.Println("  --no-gitignore        Disable .gitignore matching during bundle traversal")
	fmt.Println("  --serve               Start a local preview server with live reload after building")
	fmt.Println("  --host <host>         Host or IP address to bind the preview server (default '127.0.0.1')")
	fmt.Println("  --port <port>         Port for the preview server (default 8080)")
	fmt.Println("  --no-open             Do not automatically open the browser when serving")
	fmt.Println("  --no-watch            Disable file watching and live reload when serving")
	fmt.Println("\nFlags for 'okf doc serve':")
	fmt.Println("  --bundle <path>       Path to the OKF knowledge bundle directory (default '.')")
	fmt.Println("  -o, --output <path>   Output directory for generated portal (default: temporary directory)")
	fmt.Println("  --config <path>       Path to okf.yaml project configuration file")
	fmt.Println("  --ignore <pattern>    Additional gitignore-style pattern to exclude (repeatable)")
	fmt.Println("  --no-gitignore        Disable .gitignore matching during bundle traversal")
	fmt.Println("  --host <host>         Host or IP address to bind the preview server (default '127.0.0.1')")
	fmt.Println("  --port <port>         Port for the preview server (default 8080)")
	fmt.Println("  --no-open             Do not automatically open the browser")
	fmt.Println("  --no-watch            Disable file watching and live reload")
}

func resolveDocBundlePath(flagVal string, bundleSet bool, positional []string) (string, error) {
	if len(positional) > 1 {
		return "", fmt.Errorf("expected at most one bundle path, got %d", len(positional))
	}
	if len(positional) == 1 {
		if bundleSet {
			return "", fmt.Errorf("cannot specify both --bundle and a positional bundle path")
		}
		return positional[0], nil
	}
	return flagVal, nil
}

// RunDoc handles the 'doc' subcommand, compiling a bundle into interactive HTML docs
// or serving it locally with live reload via 'okf doc serve' or 'okf doc --serve'.
func RunDoc(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "serve":
			return runDocServe(args[1:])
		case "help", "-h", "--help":
			printDocUsage()
			return nil
		}
	}

	fs := flag.NewFlagSet("doc", flag.ContinueOnError)
	fs.Usage = printDocUsage
	bundleFlag := fs.String("bundle", ".", "Path to the OKF knowledge bundle directory")
	var output string
	fs.StringVar(&output, "output", "docs", "Output directory for generated documentation portal")
	fs.StringVar(&output, "o", "docs", "Alias for --output")
	serve := fs.Bool("serve", false, "Start a local preview server with live reload after building")
	host := fs.String("host", "127.0.0.1", "Host or IP address to bind the preview server")
	port := fs.Int("port", 8080, "Port for the preview server")
	noOpen := fs.Bool("no-open", false, "Do not automatically open the browser when serving")
	noWatch := fs.Bool("no-watch", false, "Disable file watching and live reload when serving")
	configPath := fs.String("config", "", "Path to okf.yaml project configuration file")
	var ignorePatterns stringSliceFlag
	fs.Var(&ignorePatterns, "ignore", "Additional gitignore-style pattern to exclude (repeatable)")
	noGitignore := fs.Bool("no-gitignore", false, "Disable .gitignore matching during bundle traversal")
	positional, err := parseFlagsInterspersed(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	setFlags := flagSetMap(fs)
	targetBundle, err := resolveDocBundlePath(*bundleFlag, setFlags["bundle"], positional)
	if err != nil {
		return err
	}

	var projCfg *projectconfig.Config
	if !setFlags["bundle"] && len(positional) == 0 {
		projCfg, err = projectconfig.Load(".", *configPath)
		if err != nil {
			return err
		}
		if projCfg.Bundle != "" {
			targetBundle = projCfg.ResolvePath(projCfg.Bundle)
		}
	}

	localPath, cleanup, err := parser.ResolvePath(targetBundle)
	if err != nil {
		return fmt.Errorf("failed to resolve bundle path: %w", err)
	}
	defer cleanup()

	absBundlePath, err := filepath.Abs(localPath)
	if err != nil {
		return fmt.Errorf("failed to resolve absolute path for bundle: %w", err)
	}

	if projCfg == nil {
		projCfg, err = projectconfig.Load(absBundlePath, *configPath)
		if err != nil {
			return err
		}
	}

	hostVal := *host
	if !setFlags["host"] && projCfg.Doc.Host != "" {
		hostVal = projCfg.Doc.Host
	}
	portVal := *port
	if !setFlags["port"] && projCfg.Doc.Port != nil {
		portVal = *projCfg.Doc.Port
	}
	noOpenVal := *noOpen
	if !setFlags["no-open"] && projCfg.Doc.NoOpen != nil {
		noOpenVal = *projCfg.Doc.NoOpen
	}
	noWatchVal := *noWatch
	if !setFlags["no-watch"] && projCfg.Doc.NoWatch != nil {
		noWatchVal = *projCfg.Doc.NoWatch
	}

	parseOpts := buildParseOptions(projCfg, setFlags, *noGitignore, ignorePatterns)
	outputSet := setFlags["output"] || setFlags["o"]

	if *serve {
		outDir := ""
		if outputSet {
			outDir = output
		} else if projCfg.Doc.Output != "" {
			outDir = projCfg.ResolvePath(projCfg.Doc.Output)
		}
		return serveDocResolved(absBundlePath, outDir, hostVal, portVal, !noOpenVal, !noWatchVal, parseOpts)
	}

	outDir := output
	if !outputSet && projCfg.Doc.Output != "" {
		outDir = projCfg.ResolvePath(projCfg.Doc.Output)
	}

	absOutputPath, err := filepath.Abs(outDir)
	if err != nil {
		return fmt.Errorf("failed to resolve absolute path for output: %w", err)
	}

	fmt.Printf("Generating OKF documentation from %s to %s...\n", absBundlePath, absOutputPath)

	if err := generator.GenerateWithOptions(absBundlePath, absOutputPath, parseOpts); err != nil {
		return fmt.Errorf("documentation generation failed: %w", err)
	}

	fmt.Println("Documentation generated successfully! 🎉")
	return nil
}

func runDocServe(args []string) error {
	fs := flag.NewFlagSet("doc serve", flag.ContinueOnError)
	fs.Usage = printDocUsage
	bundleFlag := fs.String("bundle", ".", "Path to the OKF knowledge bundle directory")
	var output string
	fs.StringVar(&output, "output", "", "Output directory for generated documentation portal (default: temporary directory)")
	fs.StringVar(&output, "o", "", "Alias for --output")
	host := fs.String("host", "127.0.0.1", "Host or IP address to bind the preview server")
	port := fs.Int("port", 8080, "Port for the preview server")
	noOpen := fs.Bool("no-open", false, "Do not automatically open the browser")
	noWatch := fs.Bool("no-watch", false, "Disable file watching and live reload")
	configPath := fs.String("config", "", "Path to okf.yaml project configuration file")
	var ignorePatterns stringSliceFlag
	fs.Var(&ignorePatterns, "ignore", "Additional gitignore-style pattern to exclude (repeatable)")
	noGitignore := fs.Bool("no-gitignore", false, "Disable .gitignore matching during bundle traversal")
	positional, err := parseFlagsInterspersed(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	setFlags := flagSetMap(fs)
	targetBundle, err := resolveDocBundlePath(*bundleFlag, setFlags["bundle"], positional)
	if err != nil {
		return err
	}

	var projCfg *projectconfig.Config
	if !setFlags["bundle"] && len(positional) == 0 {
		projCfg, err = projectconfig.Load(".", *configPath)
		if err != nil {
			return err
		}
		if projCfg.Bundle != "" {
			targetBundle = projCfg.ResolvePath(projCfg.Bundle)
		}
	}

	localPath, cleanup, err := parser.ResolvePath(targetBundle)
	if err != nil {
		return fmt.Errorf("failed to resolve bundle path: %w", err)
	}
	defer cleanup()

	absBundlePath, err := filepath.Abs(localPath)
	if err != nil {
		return fmt.Errorf("failed to resolve absolute path for bundle: %w", err)
	}

	if projCfg == nil {
		projCfg, err = projectconfig.Load(absBundlePath, *configPath)
		if err != nil {
			return err
		}
	}

	outputSet := setFlags["output"] || setFlags["o"]
	outDir := output
	if !outputSet && projCfg.Doc.Output != "" {
		outDir = projCfg.ResolvePath(projCfg.Doc.Output)
	}
	hostVal := *host
	if !setFlags["host"] && projCfg.Doc.Host != "" {
		hostVal = projCfg.Doc.Host
	}
	portVal := *port
	if !setFlags["port"] && projCfg.Doc.Port != nil {
		portVal = *projCfg.Doc.Port
	}
	noOpenVal := *noOpen
	if !setFlags["no-open"] && projCfg.Doc.NoOpen != nil {
		noOpenVal = *projCfg.Doc.NoOpen
	}
	noWatchVal := *noWatch
	if !setFlags["no-watch"] && projCfg.Doc.NoWatch != nil {
		noWatchVal = *projCfg.Doc.NoWatch
	}

	parseOpts := buildParseOptions(projCfg, setFlags, *noGitignore, ignorePatterns)
	return serveDocResolved(absBundlePath, outDir, hostVal, portVal, !noOpenVal, !noWatchVal, parseOpts)
}

func resolveDocBundlePath(setFlags map[string]bool, flagBundlePath string, positional []string) (string, bool, error) {
	if len(positional) > 1 {
		return "", false, fmt.Errorf("unexpected extra arguments: %s (expected at most one bundle path)", strings.Join(positional[1:], " "))
	}

	if len(positional) == 1 {
		if setFlags["bundle"] {
			return "", false, fmt.Errorf("cannot specify both --bundle and positional bundle path %q", positional[0])
		}
		return positional[0], true, nil
	}

	return flagBundlePath, setFlags["bundle"], nil
}

func serveDocResolved(absBundlePath, outputPath, host string, port int, openBrowser, watch bool, parseOpts parser.ParseOptions) error {
	if port < 0 || port > 65535 {
		return fmt.Errorf("invalid port %d: must be between 0 and 65535", port)
	}

	var absOutputPath string
	if outputPath == "" {
		tmpDir, err := os.MkdirTemp("", "okf-doc-preview-*")
		if err != nil {
			return fmt.Errorf("failed to create temporary preview directory: %w", err)
		}
		defer os.RemoveAll(tmpDir)
		absOutputPath = tmpDir
	} else {
		var err error
		absOutputPath, err = filepath.Abs(outputPath)
		if err != nil {
			return fmt.Errorf("failed to resolve absolute path for output: %w", err)
		}
	}

	srv, err := generator.NewPreviewServer(generator.PreviewOptions{
		BundlePath:   absBundlePath,
		OutputPath:   absOutputPath,
		Host:         host,
		Port:         port,
		Watch:        watch,
		OpenBrowser:  openBrowser,
		ParseOptions: &parseOpts,
	})
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	return srv.Serve(ctx)
}

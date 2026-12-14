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
)

func printDocUsage() {
	fmt.Println("Usage:")
	fmt.Println("  okf doc [flags] [path]         Compile an OKF bundle into an interactive documentation portal")
	fmt.Println("  okf doc serve [flags] [path]   Build and serve the documentation portal locally with live reload")
	fmt.Println("\nFlags for 'okf doc':")
	fmt.Println("  --bundle <path>   Path to the OKF knowledge bundle directory (default '.')")
	fmt.Println("  --output <path>   Output directory for generated documentation portal (default 'docs')")
	fmt.Println("  --serve           Start a local preview server with live reload after building")
	fmt.Println("  --host <host>     Host or IP address to bind the preview server (default '127.0.0.1')")
	fmt.Println("  --port <port>     Port for the preview server (default 8080)")
	fmt.Println("  --no-open         Do not automatically open the browser when serving")
	fmt.Println("  --no-watch        Disable file watching and live reload when serving")
	fmt.Println("\nFlags for 'okf doc serve':")
	fmt.Println("  --bundle <path>   Path to the OKF knowledge bundle directory (default '.')")
	fmt.Println("  --output <path>   Output directory for generated portal (default: temporary directory)")
	fmt.Println("  --host <host>     Host or IP address to bind the preview server (default '127.0.0.1')")
	fmt.Println("  --port <port>     Port for the preview server (default 8080)")
	fmt.Println("  --no-open         Do not automatically open the browser")
	fmt.Println("  --no-watch        Disable file watching and live reload")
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
	bundlePath := fs.String("bundle", ".", "Path to the OKF knowledge bundle directory")
	output := fs.String("output", "docs", "Output directory for generated documentation portal")
	serve := fs.Bool("serve", false, "Start a local preview server with live reload after building")
	host := fs.String("host", "127.0.0.1", "Host or IP address to bind the preview server")
	port := fs.Int("port", 8080, "Port for the preview server")
	noOpen := fs.Bool("no-open", false, "Do not automatically open the browser when serving")
	noWatch := fs.Bool("no-watch", false, "Disable file watching and live reload when serving")
	positional, err := parseFlagsInterspersed(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	resolvedBundlePath, err := resolveDocBundlePath(fs, *bundlePath, positional)
	if err != nil {
		return err
	}

	if *serve {
		outputSet := false
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "output" {
				outputSet = true
			}
		})
		outDir := ""
		if outputSet {
			outDir = *output
		}
		return serveDoc(resolvedBundlePath, outDir, *host, *port, !*noOpen, !*noWatch)
	}

	localPath, cleanup, err := parser.ResolvePath(resolvedBundlePath)
	if err != nil {
		return fmt.Errorf("failed to resolve bundle path: %w", err)
	}
	defer cleanup()

	absBundlePath, err := filepath.Abs(localPath)
	if err != nil {
		return fmt.Errorf("failed to resolve absolute path for bundle: %w", err)
	}

	absOutputPath, err := filepath.Abs(*output)
	if err != nil {
		return fmt.Errorf("failed to resolve absolute path for output: %w", err)
	}

	fmt.Printf("Generating OKF documentation from %s to %s...\n", absBundlePath, absOutputPath)

	if err := generator.Generate(absBundlePath, absOutputPath); err != nil {
		return fmt.Errorf("documentation generation failed: %w", err)
	}

	fmt.Println("Documentation generated successfully! 🎉")
	return nil
}

func runDocServe(args []string) error {
	fs := flag.NewFlagSet("doc serve", flag.ContinueOnError)
	bundlePath := fs.String("bundle", ".", "Path to the OKF knowledge bundle directory")
	output := fs.String("output", "", "Output directory for generated documentation portal (default: temporary directory)")
	host := fs.String("host", "127.0.0.1", "Host or IP address to bind the preview server")
	port := fs.Int("port", 8080, "Port for the preview server")
	noOpen := fs.Bool("no-open", false, "Do not automatically open the browser")
	noWatch := fs.Bool("no-watch", false, "Disable file watching and live reload")
	positional, err := parseFlagsInterspersed(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	resolvedBundlePath, err := resolveDocBundlePath(fs, *bundlePath, positional)
	if err != nil {
		return err
	}

	return serveDoc(resolvedBundlePath, *output, *host, *port, !*noOpen, !*noWatch)
}

func resolveDocBundlePath(fs *flag.FlagSet, flagBundlePath string, positional []string) (string, error) {
	if len(positional) > 1 {
		return "", fmt.Errorf("unexpected extra arguments: %s (expected at most one bundle path)", strings.Join(positional[1:], " "))
	}

	bundleFlagSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "bundle" {
			bundleFlagSet = true
		}
	})

	if len(positional) == 1 {
		if bundleFlagSet {
			return "", fmt.Errorf("cannot specify both --bundle and positional bundle path %q", positional[0])
		}
		return positional[0], nil
	}

	return flagBundlePath, nil
}

func serveDoc(bundlePath, outputPath, host string, port int, openBrowser, watch bool) error {
	if port < 0 || port > 65535 {
		return fmt.Errorf("invalid port %d: must be between 0 and 65535", port)
	}

	localPath, cleanup, err := parser.ResolvePath(bundlePath)
	if err != nil {
		return fmt.Errorf("failed to resolve bundle path: %w", err)
	}
	defer cleanup()

	absBundlePath, err := filepath.Abs(localPath)
	if err != nil {
		return fmt.Errorf("failed to resolve absolute path for bundle: %w", err)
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
		absOutputPath, err = filepath.Abs(outputPath)
		if err != nil {
			return fmt.Errorf("failed to resolve absolute path for output: %w", err)
		}
	}

	srv, err := generator.NewPreviewServer(generator.PreviewOptions{
		BundlePath:  absBundlePath,
		OutputPath:  absOutputPath,
		Host:        host,
		Port:        port,
		Watch:       watch,
		OpenBrowser: openBrowser,
	})
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	return srv.Serve(ctx)
}

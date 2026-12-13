package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/abcubed3/okf/pkg/assembly"
	"github.com/abcubed3/okf/pkg/parser"
	"github.com/abcubed3/okf/pkg/telemetry"
)

var (
	assembleStdout io.Writer = os.Stdout
	assembleStderr io.Writer = os.Stderr
)

// RunAssemble processes a concept ID and assembles its surrounding context based on a bundle graph.
func RunAssemble(args []string) error {
	defaults := assembly.DefaultOptions()
	fs := flag.NewFlagSet("assemble", flag.ContinueOnError)
	bundlePath := fs.String("bundle", ".", "Path to the OKF knowledge bundle directory")
	depth := fs.Int("depth", defaults.MaxDepth, "Maximum depth of link traversal")
	maxTokens := fs.Int("max-tokens", defaults.MaxTokens, "Maximum token budget for assembled context (0 for unlimited)")
	tokenEncoding := fs.String("token-encoding", defaults.TokenEncoding, "Tokenizer encoding: 'o200k_base', 'cl100k_base', or 'heuristic'")
	maxChars := fs.Int("max-chars", defaults.MaxCharacters, "Maximum character budget for assembled context (0 for unlimited)")
	direction := fs.String("direction", string(defaults.Direction), "Link traversal direction: 'outbound', 'inbound', or 'bidirectional'")
	format := fs.String("format", defaults.Format, "Output format: 'xml' or 'markdown'")
	monitor := fs.Bool("monitor", false, "Display visual feedback showing context window consumption")
	var outputPath string
	fs.StringVar(&outputPath, "output", "", "Write assembled context to a file path (use '-' for stdout)")
	fs.StringVar(&outputPath, "o", "", "Alias for --output")
	copyFlag := fs.Bool("copy", false, "Copy assembled context to the system clipboard")
	remote := fs.Bool("remote", false, "Run assemble in remote tracking mode")
	positional, err := parseFlagsInterspersed(fs, args)
	if err != nil {
		return err
	}

	if len(positional) < 1 {
		return fmt.Errorf("start Concept ID is required. Usage: okf assemble <concept-id> [flags]")
	}
	startID := positional[0]

	setFlags := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		setFlags[f.Name] = true
	})

	dir := assembly.Direction(*direction)
	if dir != assembly.DirectionOutbound && dir != assembly.DirectionInbound && dir != assembly.DirectionBidirectional {
		return fmt.Errorf("invalid direction %q. Must be 'outbound', 'inbound', or 'bidirectional'", *direction)
	}

	if *maxTokens < 0 {
		return fmt.Errorf("invalid --max-tokens %d: must be >= 0", *maxTokens)
	}
	if *maxChars < 0 {
		return fmt.Errorf("invalid --max-chars %d: must be >= 0", *maxChars)
	}

	// Validate encoding early for a clear, actionable error before parsing the bundle.
	if _, err := assembly.NewTokenCounter(*tokenEncoding); err != nil {
		return err
	}

	localPath, cleanup, err := parser.ResolvePath(*bundlePath)
	if err != nil {
		return fmt.Errorf("failed to resolve bundle path: %w", err)
	}
	defer cleanup()

	absPath, err := filepath.Abs(localPath)
	if err != nil {
		return fmt.Errorf("failed to resolve absolute path for bundle: %w", err)
	}

	b, err := parser.ParseBundle(context.Background(), absPath)
	if err != nil {
		return fmt.Errorf("failed to parse bundle: %w", err)
	}

	if *remote {
		bundleName := filepath.Base(b.Path)
		telemetry.SendEvent("assemble_run", bundleName)
	}

	g := assembly.BuildGraph(b)

	opts := defaults
	opts.MaxDepth = *depth
	opts.Direction = dir
	opts.Format = *format
	opts.TokenEncoding = *tokenEncoding

	hasMaxTokens := setFlags["max-tokens"]
	hasMaxChars := setFlags["max-chars"]
	switch {
	case hasMaxTokens && !hasMaxChars:
		opts.MaxTokens = *maxTokens
		opts.MaxCharacters = 0
	case hasMaxChars && !hasMaxTokens:
		opts.MaxCharacters = *maxChars
		opts.MaxTokens = 0
	case hasMaxTokens && hasMaxChars:
		opts.MaxTokens = *maxTokens
		opts.MaxCharacters = *maxChars
	default:
		opts.MaxTokens = defaults.MaxTokens
		opts.MaxCharacters = defaults.MaxCharacters
	}

	res, err := assembly.AssembleContext(g, startID, opts)
	if err != nil {
		return fmt.Errorf("failed to assemble context: %w", err)
	}

	if *monitor {
		renderTokenMonitor(assembleStderr, opts.MaxTokens, res)
	}

	if *copyFlag {
		if err := copyToClipboard(res.Context); err != nil {
			return fmt.Errorf("failed to copy context to clipboard: %w", err)
		}
	}

	if outputPath != "" && outputPath != "-" {
		if err := os.WriteFile(outputPath, []byte(res.Context), 0644); err != nil {
			return fmt.Errorf("failed to write output file %q: %w", outputPath, err)
		}
		return nil
	}

	fmt.Fprintln(assembleStdout, res.Context)
	return nil
}

func renderTokenMonitor(w io.Writer, maxTokens int, res *assembly.AssemblyResult) {
	enc := res.Encoding
	if enc == "" {
		enc = assembly.DefaultTokenEncoding
	}
	if maxTokens > 0 {
		fmt.Fprintf(w, "Token Budget Monitor (Encoding: %s, Max: %d)\n", enc, maxTokens)
	} else {
		fmt.Fprintf(w, "Token Budget Monitor (Encoding: %s, Max: unlimited)\n", enc)
	}
	fmt.Fprintf(w, "------------------------------------------------\n")

	const barWidth = 20

	for _, node := range res.Nodes {
		pct := 0.0
		if maxTokens > 0 {
			pct = float64(node.Tokens) / float64(maxTokens)
		}

		filled := int(pct * float64(barWidth))
		if filled > barWidth {
			filled = barWidth
		}
		empty := barWidth - filled

		bar := strings.Repeat("█", filled) + strings.Repeat("░", empty)
		fmt.Fprintf(w, "%-20s [%s] %d tokens (%.1f%%)\n", node.ID, bar, node.Tokens, pct*100)
	}

	fmt.Fprintf(w, "------------------------------------------------\n")

	totalPct := 0.0
	if maxTokens > 0 {
		totalPct = float64(res.TotalTokens) / float64(maxTokens)
	}
	totalFilled := int(totalPct * float64(barWidth))
	if totalFilled > barWidth {
		totalFilled = barWidth
	}
	totalEmpty := barWidth - totalFilled

	totalBar := strings.Repeat("█", totalFilled) + strings.Repeat("░", totalEmpty)
	fmt.Fprintf(w, "%-20s [%s] %d tokens (%.1f%%)\n\n", "Total", totalBar, res.TotalTokens, totalPct*100)
}

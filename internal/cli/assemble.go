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
	"github.com/abcubed3/okf/pkg/projectconfig"
	"github.com/abcubed3/okf/pkg/telemetry"
)

var (
	assembleStdout io.Writer = os.Stdout
	assembleStderr io.Writer = os.Stderr
)

// RunAssemble processes one or more concept IDs and assembles their surrounding context based on a bundle graph.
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
	var quiet bool
	fs.BoolVar(&quiet, "quiet", false, "Suppress summary output on stderr")
	fs.BoolVar(&quiet, "q", false, "Alias for --quiet")
	var outputPath string
	fs.StringVar(&outputPath, "output", "", "Write assembled context to a file path (use '-' for stdout)")
	fs.StringVar(&outputPath, "o", "", "Alias for --output")
	copyFlag := fs.Bool("copy", false, "Copy assembled context to the system clipboard")
	remote := fs.Bool("remote", false, "Run assemble in remote tracking mode")
	configPath := fs.String("config", "", "Path to okf.yaml project configuration file")
	var ignorePatterns stringSliceFlag
	fs.Var(&ignorePatterns, "ignore", "Additional gitignore-style pattern to exclude (repeatable)")
	noGitignore := fs.Bool("no-gitignore", false, "Disable .gitignore matching during bundle traversal")
	positional, err := parseFlagsInterspersed(fs, args)
	if err != nil {
		return err
	}

	if len(positional) < 1 {
		return fmt.Errorf("start Concept ID is required. Usage: okf assemble <concept-id> [concept-id...] [flags]")
	}

	setFlags := flagSetMap(fs)

	// Validate explicitly provided CLI flags early before resolving the bundle.
	if setFlags["direction"] {
		dir := assembly.Direction(*direction)
		if dir != assembly.DirectionOutbound && dir != assembly.DirectionInbound && dir != assembly.DirectionBidirectional {
			return fmt.Errorf("invalid direction %q. Must be 'outbound', 'inbound', or 'bidirectional'", *direction)
		}
	}
	if setFlags["max-tokens"] && *maxTokens < 0 {
		return fmt.Errorf("invalid --max-tokens %d: must be >= 0", *maxTokens)
	}
	if setFlags["max-chars"] && *maxChars < 0 {
		return fmt.Errorf("invalid --max-chars %d: must be >= 0", *maxChars)
	}
	if setFlags["token-encoding"] {
		if _, err := assembly.NewTokenCounter(*tokenEncoding); err != nil {
			return err
		}
	}

	targetBundle := *bundlePath
	var projCfg *projectconfig.Config
	if !setFlags["bundle"] {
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

	absPath, err := filepath.Abs(localPath)
	if err != nil {
		return fmt.Errorf("failed to resolve absolute path for bundle: %w", err)
	}

	if projCfg == nil {
		projCfg, err = projectconfig.Load(absPath, *configPath)
		if err != nil {
			return err
		}
	}

	depthVal := *depth
	if !setFlags["depth"] && projCfg.Assemble.Depth != nil {
		depthVal = *projCfg.Assemble.Depth
	}
	dirVal := *direction
	if !setFlags["direction"] && projCfg.Assemble.Direction != "" {
		dirVal = projCfg.Assemble.Direction
	}
	formatVal := *format
	if !setFlags["format"] && projCfg.Assemble.Format != "" {
		formatVal = projCfg.Assemble.Format
	}
	tokenEncodingVal := *tokenEncoding
	if !setFlags["token-encoding"] && projCfg.Assemble.TokenEncoding != "" {
		tokenEncodingVal = projCfg.Assemble.TokenEncoding
	}
	monitorVal := *monitor
	if !setFlags["monitor"] && projCfg.Assemble.Monitor != nil {
		monitorVal = *projCfg.Assemble.Monitor
	}

	dir := assembly.Direction(dirVal)
	if dir != assembly.DirectionOutbound && dir != assembly.DirectionInbound && dir != assembly.DirectionBidirectional {
		return fmt.Errorf("invalid direction %q. Must be 'outbound', 'inbound', or 'bidirectional'", dirVal)
	}

	// Validate encoding before parsing the bundle.
	if _, err := assembly.NewTokenCounter(tokenEncodingVal); err != nil {
		return err
	}

	opts := defaults
	opts.MaxDepth = depthVal
	opts.Direction = dir
	opts.Format = formatVal
	opts.TokenEncoding = tokenEncodingVal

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
		cfgHasMaxTokens := projCfg.Assemble.MaxTokens != nil
		cfgHasMaxChars := projCfg.Assemble.MaxChars != nil
		switch {
		case cfgHasMaxTokens && !cfgHasMaxChars:
			opts.MaxTokens = *projCfg.Assemble.MaxTokens
			opts.MaxCharacters = 0
		case cfgHasMaxChars && !cfgHasMaxTokens:
			opts.MaxCharacters = *projCfg.Assemble.MaxChars
			opts.MaxTokens = 0
		case cfgHasMaxTokens && cfgHasMaxChars:
			opts.MaxTokens = *projCfg.Assemble.MaxTokens
			opts.MaxCharacters = *projCfg.Assemble.MaxChars
		default:
			opts.MaxTokens = defaults.MaxTokens
			opts.MaxCharacters = defaults.MaxCharacters
		}
	}

	if opts.MaxTokens < 0 {
		return fmt.Errorf("invalid --max-tokens %d: must be >= 0", opts.MaxTokens)
	}
	if opts.MaxCharacters < 0 {
		return fmt.Errorf("invalid --max-chars %d: must be >= 0", opts.MaxCharacters)
	}

	parseOpts := buildParseOptions(projCfg, setFlags, *noGitignore, ignorePatterns)

	b, err := parser.ParseBundleWithOptions(context.Background(), absPath, parseOpts)
	if err != nil {
		return fmt.Errorf("failed to parse bundle: %w", err)
	}

	if *remote {
		bundleName := filepath.Base(b.Path)
		telemetry.SendEvent("assemble_run", bundleName)
	}

	g := assembly.BuildGraph(b)

	res, err := assembly.AssembleContextMulti(g, positional, opts)
	if err != nil {
		return fmt.Errorf("failed to assemble context: %w", err)
	}

	if *copyFlag {
		if err := copyToClipboard(res.Context); err != nil {
			return fmt.Errorf("failed to copy context to clipboard: %w", err)
		}
	}

	wroteFile := outputPath != "" && outputPath != "-"
	if wroteFile {
		if err := os.WriteFile(outputPath, []byte(res.Context), 0644); err != nil {
			return fmt.Errorf("failed to write output file %q: %w", outputPath, err)
		}
	}

	if monitorVal {
		renderTokenMonitor(assembleStderr, opts.MaxTokens, res)
	}

	if !quiet {
		renderAssemblySummary(assembleStderr, res, outputPath, *copyFlag)
	}

	if !wroteFile {
		fmt.Fprintln(assembleStdout, res.Context)
	}
	return nil
}

func pluralizeConcept(n int) string {
	if n == 1 {
		return "concept"
	}
	return "concepts"
}

func renderAssemblySummary(w io.Writer, res *assembly.AssemblyResult, outputPath string, copied bool) {
	enc := res.Encoding
	if enc == "" {
		enc = assembly.DefaultTokenEncoding
	}

	dest := "output: stdout"
	if outputPath != "" && outputPath != "-" {
		dest = fmt.Sprintf("wrote to %s", outputPath)
	}

	parts := []string{
		fmt.Sprintf("Assembled %d %s", len(res.Nodes), pluralizeConcept(len(res.Nodes))),
		fmt.Sprintf("%d tokens (%s)", res.TotalTokens, enc),
		fmt.Sprintf("%d chars", res.TotalCharacters),
		dest,
	}
	if copied {
		parts = append(parts, "copied to clipboard")
	}
	fmt.Fprintln(w, strings.Join(parts, " | "))

	if res.Truncated {
		fmt.Fprintf(w, "Warning: context truncated (%s); omitted %d %s: %s\n",
			res.TruncationReason,
			len(res.OmittedNodes),
			pluralizeConcept(len(res.OmittedNodes)),
			strings.Join(res.OmittedNodes, ", "),
		)
	}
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

		filled := min(int(pct*float64(barWidth)), barWidth)
		empty := barWidth - filled

		bar := strings.Repeat("█", filled) + strings.Repeat("░", empty)
		fmt.Fprintf(w, "%-20s [%s] %d tokens (%.1f%%)\n", node.ID, bar, node.Tokens, pct*100)
	}

	fmt.Fprintf(w, "------------------------------------------------\n")

	totalPct := 0.0
	if maxTokens > 0 {
		totalPct = float64(res.TotalTokens) / float64(maxTokens)
	}
	totalFilled := min(int(totalPct*float64(barWidth)), barWidth)
	totalEmpty := barWidth - totalFilled

	totalBar := strings.Repeat("█", totalFilled) + strings.Repeat("░", totalEmpty)
	fmt.Fprintf(w, "%-20s [%s] %d tokens (%.1f%%)\n", "Total", totalBar, res.TotalTokens, totalPct*100)
	if res.Truncated {
		fmt.Fprintf(w, "Truncated (%s): omitted %d %s (%s)\n",
			res.TruncationReason,
			len(res.OmittedNodes),
			pluralizeConcept(len(res.OmittedNodes)),
			strings.Join(res.OmittedNodes, ", "),
		)
	}
	fmt.Fprintln(w)
}

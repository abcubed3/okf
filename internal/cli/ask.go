package cli

import (
	"context"
	"flag"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/abcubed3/okf/pkg/ai"
	"github.com/abcubed3/okf/pkg/assembly"
	"github.com/abcubed3/okf/pkg/parser"
)

func printAskUsage() {
	defaults := assembly.DefaultOptions()
	fmt.Println("Usage: okf ask \"<question>\" [flags]")
	fmt.Println("\nFlags:")
	fmt.Println("  --bundle <path>      Path to the OKF knowledge bundle directory (default '.')")
	fmt.Println("  --seed <concept-id>  Explicit entry concept ID for graph traversal (optional)")
	fmt.Printf("  --depth <n>          Graph BFS traversal depth (default %d)\n", defaults.MaxDepth)
	fmt.Printf("  --max-chars <n>      Character budget for context assembly (default %d)\n", defaults.MaxCharacters)
	fmt.Println("  --model <model>      Gemini model name (default $GEMINI_MODEL or 'gemini-3.5-flash-lite')")
	fmt.Println("  --api-key <key>      Gemini API key (default $GEMINI_API_KEY)")
	fmt.Println("  --raw                Output raw answer text without metadata header")
}

// RunAsk processes a natural language question against the OKF bundle using graph BFS assembly + Gemini.
func RunAsk(args []string) error {
	defaults := assembly.DefaultOptions()
	fs := flag.NewFlagSet("ask", flag.ContinueOnError)
	bundlePath := fs.String("bundle", ".", "Path to the OKF knowledge bundle directory")
	seed := fs.String("seed", "", "Explicit seed concept ID")
	depth := fs.Int("depth", defaults.MaxDepth, "Graph traversal depth")
	maxChars := fs.Int("max-chars", defaults.MaxCharacters, "Maximum character budget")
	model := fs.String("model", "", "Gemini model name")
	apiKey := fs.String("api-key", "", "Gemini API key")
	raw := fs.Bool("raw", false, "Output only raw answer without metadata headers")

	if len(args) > 0 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help") {
		printAskUsage()
		return nil
	}

	queryParts, err := parseFlagsInterspersed(fs, args)
	if err != nil {
		if err == flag.ErrHelp {
			printAskUsage()
			return nil
		}
		return err
	}

	query := strings.TrimSpace(strings.Join(queryParts, " "))
	if query == "" {
		printAskUsage()
		return fmt.Errorf("question argument is required. Usage: okf ask \"<question>\" [flags]")
	}

	localPath, cleanup, err := parser.ResolvePath(*bundlePath)
	if err != nil {
		return fmt.Errorf("failed to resolve bundle path: %w", err)
	}
	defer cleanup()

	absBundlePath, err := filepath.Abs(localPath)
	if err != nil {
		return fmt.Errorf("failed to resolve absolute bundle path: %w", err)
	}

	b, err := parser.ParseBundle(context.Background(), absBundlePath)
	if err != nil {
		return fmt.Errorf("failed to parse bundle: %w", err)
	}

	opts := ai.AskOptions{
		Model:       *model,
		APIKey:      *apiKey,
		Depth:       *depth,
		MaxChars:    *maxChars,
		SeedConcept: *seed,
	}

	res, err := ai.AskBundle(context.Background(), b, query, opts)
	if err != nil {
		return fmt.Errorf("failed to answer query: %w", err)
	}

	if *raw {
		fmt.Println(res.Answer)
		return nil
	}

	fmt.Printf("🔍 OKF Knowledge Steward Query: %q\n", query)
	fmt.Printf("🌱 Seed Concept: %s\n", res.SeedConcept)
	if len(res.ReferencedConcepts) > 0 {
		fmt.Printf("🔗 Referenced Subgraph Nodes (%d): %s\n", len(res.ReferencedConcepts), strings.Join(res.ReferencedConcepts, ", "))
	}
	if len(res.Attestations) > 0 {
		fmt.Printf("📐 Sanctioned Queries Found: %d\n", len(res.Attestations))
	}
	fmt.Println("--------------------------------------------------------------------------------")
	fmt.Println(res.Answer)
	fmt.Println("--------------------------------------------------------------------------------")

	return nil
}

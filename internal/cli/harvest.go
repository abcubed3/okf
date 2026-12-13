package cli

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"cloud.google.com/go/bigquery"
	"github.com/abcubed3/okf/pkg/ai"
	"github.com/abcubed3/okf/pkg/bundle"
	"github.com/abcubed3/okf/pkg/harvester"
	"github.com/abcubed3/okf/pkg/parser"
	"github.com/go-git/go-git/v5"

	_ "github.com/go-sql-driver/mysql"
	_ "github.com/googleapis/go-sql-spanner"
	_ "github.com/lib/pq"
)

func addHarvestWriteFlags(fs *flag.FlagSet) (dryRun *bool, force *bool) {
	dryRun = fs.Bool("dry-run", false, "Preview harvest file actions without creating directories or writing files")
	force = fs.Bool("force", false, "Overwrite existing concept files without skipping")
	return dryRun, force
}

func writeAndReportHarvest(concepts []*bundle.Concept, outputDir, label string, opts harvester.WriteOptions) error {
	summary, err := harvester.WriteConceptsWithOptions(concepts, outputDir, opts)
	if err != nil {
		return fmt.Errorf("failed to write concepts: %w", err)
	}
	printHarvestWriteSummary(os.Stdout, summary, outputDir, label)
	return nil
}

func printHarvestWriteSummary(w io.Writer, summary *harvester.WriteSummary, outputDir, label string) {
	if summary.DryRun {
		fmt.Fprintf(w, "[DRY RUN] Previewing %d %s concept(s) for %q (no files modified):\n", len(summary.Actions), label, outputDir)
		for _, act := range summary.Actions {
			verb := strings.ToUpper(string(act.Action))
			verifiedNote := ""
			if act.Verified {
				verifiedNote = " [verified: contains trust attestations]"
			}
			fmt.Fprintf(w, "  [DRY RUN] %s %s%s\n", verb, act.RelPath, verifiedNote)
		}
		fmt.Fprintf(w, "[DRY RUN] Summary: %d would create, %d would skip, %d would overwrite\n",
			summary.Created, summary.Skipped, summary.Overwritten)
		if summary.VerifiedSkipped > 0 {
			fmt.Fprintf(w, "Protected %d existing file(s) with verified: attestations.\n", summary.VerifiedSkipped)
		}
		if summary.VerifiedOverwritten > 0 {
			fmt.Fprintf(w, "Warning: %d existing file(s) with verified: attestations would be overwritten.\n", summary.VerifiedOverwritten)
		}
		if summary.Skipped > 0 {
			fmt.Fprintf(w, "Hint: Pass --force to overwrite existing files, or re-run without --dry-run to create missing files.\n")
		}
		return
	}

	if summary.Skipped > 0 {
		fmt.Fprintf(w, "Skipped %d existing concept file(s):\n", summary.Skipped)
		for _, act := range summary.Actions {
			if act.Action != harvester.WriteActionSkip {
				continue
			}
			verifiedNote := ""
			if act.Verified {
				verifiedNote = " [verified: contains trust attestations]"
			}
			fmt.Fprintf(w, "  - %s%s\n", act.RelPath, verifiedNote)
		}
		if summary.VerifiedSkipped > 0 {
			fmt.Fprintf(w, "Protected %d existing file(s) with verified: attestations.\n", summary.VerifiedSkipped)
		}
		fmt.Fprintf(w, "Hint: Pass --force to overwrite existing files, or --dry-run to preview changes.\n")
	}

	if summary.VerifiedOverwritten > 0 {
		fmt.Fprintf(w, "Note: Overwrote %d existing file(s) containing verified: attestations.\n", summary.VerifiedOverwritten)
	}

	if summary.Skipped > 0 || summary.Overwritten > 0 {
		fmt.Fprintf(w, "Harvested %d %s concepts into %q (%d created, %d overwritten, %d skipped).\n",
			len(summary.Actions), label, outputDir, summary.Created, summary.Overwritten, summary.Skipped)
	} else {
		fmt.Fprintf(w, "Successfully harvested %d %s concepts into %q!\n", len(summary.Actions), label, outputDir)
	}
}

func printHarvestUsage() {
	fmt.Println("Usage: okf harvest <type> [flags]")
	fmt.Println("\nAvailable harvest types:")
	fmt.Println("  db          Harvest database schemas (PostgreSQL, Spanner, BigQuery, MySQL)")
	fmt.Println("  openapi     Harvest OpenAPI v2/v3 spec endpoints")
	fmt.Println("  proto       Harvest Protobuf .proto messages/services")
	fmt.Println("  git         Harvest git repository history, commits, and contributors")
	fmt.Println("  web         Harvest documentation websites into OKF bundles")
	fmt.Println("\nRun 'okf harvest <type> --help' to see flags for a specific type.")
}

func RunHarvest(args []string) error {
	if len(args) < 1 {
		printHarvestUsage()
		return fmt.Errorf("missing harvest type")
	}

	harvestType := args[0]
	cmdArgs := args[1:]
	switch harvestType {
	case "db":
		return runHarvestDB(cmdArgs)
	case "openapi":
		return runHarvestOpenAPI(cmdArgs)
	case "proto":
		return runHarvestProto(cmdArgs)
	case "git":
		return runHarvestGit(cmdArgs)
	case "web":
		return runHarvestWeb(cmdArgs)
	default:
		fmt.Printf("Unknown harvest type: %s\n\n", harvestType)
		printHarvestUsage()
		return fmt.Errorf("unknown harvest type: %s", harvestType)
	}
}

func runHarvestDB(args []string) error {
	fs := flag.NewFlagSet("harvest db", flag.ContinueOnError)
	driver := fs.String("driver", "", "Database driver: 'postgres', 'spanner', 'bigquery', or 'mysql'")
	connStr := fs.String("conn", "", "Database connection string / project ID")
	dataset := fs.String("dataset", "", "BigQuery dataset qualifier (required for bigquery)")
	schema := fs.String("schema", "", "Database schema / database name (defaults to 'public' for postgres)")
	output := fs.String("output", "concepts", "Output directory for generated concepts")
	aiEnrich := fs.Bool("ai-enrich", false, "Use AI (Gemini) to generate business descriptions")
	aiModel := fs.String("model", "gemini-2.5-flash", "Gemini model to use for curation")
	apiKey := fs.String("api-key", "", "Gemini API key (overrides GEMINI_API_KEY env var)")
	dryRun, force := addHarvestWriteFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *driver == "" || *connStr == "" {
		fs.Usage()
		return fmt.Errorf("--driver and --conn are required flags for db harvesting")
	}

	var provider harvester.SchemaProvider

	ctx := context.Background()
	if *driver == "bigquery" {
		projectID := *connStr
		ds := *dataset

		// Support projects/PROJECT_ID/datasets/DATASET_ID or projects/PROJECT_ID format
		if strings.HasPrefix(*connStr, "projects/") {
			parts := strings.Split(*connStr, "/")
			if len(parts) == 4 && parts[0] == "projects" && parts[2] == "datasets" {
				projectID = parts[1]
				ds = parts[3]
			} else if len(parts) == 2 && parts[0] == "projects" && parts[1] != "" {
				projectID = parts[1]
			}
		}

		if ds == "" {
			return fmt.Errorf("--dataset flag is required for bigquery driver, or --conn must be formatted as projects/PROJECT/datasets/DATASET")
		}

		client, err := bigquery.NewClient(ctx, projectID)
		if err != nil {
			return fmt.Errorf("failed to connect to BigQuery: %w", err)
		}
		defer client.Close()
		provider = harvester.NewBigQueryProvider(client, ds)
	} else {
		db, err := sql.Open(*driver, *connStr)
		if err != nil {
			return fmt.Errorf("failed to connect to database: %w", err)
		}
		defer db.Close()

		switch *driver {
		case "postgres":
			provider = harvester.NewPostgresProvider(db, *schema)
		case "spanner":
			provider = harvester.NewSpannerProvider(db)
		case "mysql":
			provider = harvester.NewMySQLProvider(db, *schema)
		default:
			return fmt.Errorf("unsupported database driver %q", *driver)
		}
	}

	h := harvester.NewDBHarvester(provider)
	concepts, err := h.Harvest(context.Background())
	if err != nil {
		return fmt.Errorf("harvesting database failed: %w", err)
	}

	if *aiEnrich {
		fmt.Println("Running AI Curation on harvested concepts...")
		opts := ai.CurateOptions{Model: *aiModel, APIKey: *apiKey}
		if err := ai.CurateConcepts(context.Background(), concepts, opts); err != nil {
			fmt.Printf("Warning: AI curation failed: %v\n", err)
		}
	}

	return writeAndReportHarvest(concepts, *output, "database table", harvester.WriteOptions{
		DryRun: *dryRun,
		Force:  *force,
	})
}

func runHarvestOpenAPI(args []string) error {
	fs := flag.NewFlagSet("harvest openapi", flag.ContinueOnError)
	specPath := fs.String("spec", "", "Path to OpenAPI specification file (YAML/JSON)")
	output := fs.String("output", "concepts", "Output directory for generated concepts")
	aiEnrich := fs.Bool("ai-enrich", false, "Use AI (Gemini) to generate business descriptions")
	aiModel := fs.String("model", "gemini-2.5-flash", "Gemini model to use for curation")
	apiKey := fs.String("api-key", "", "Gemini API key (overrides GEMINI_API_KEY env var)")
	dryRun, force := addHarvestWriteFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *specPath == "" {
		fs.Usage()
		return fmt.Errorf("--spec flag is required for openapi harvesting")
	}

	h := harvester.NewOpenAPIHarvester(*specPath)
	concepts, err := h.Harvest(context.Background())
	if err != nil {
		return fmt.Errorf("harvesting OpenAPI spec failed: %w", err)
	}

	if *aiEnrich {
		fmt.Println("Running AI Curation on harvested concepts...")
		opts := ai.CurateOptions{Model: *aiModel, APIKey: *apiKey}
		if err := ai.CurateConcepts(context.Background(), concepts, opts); err != nil {
			fmt.Printf("Warning: AI curation failed: %v\n", err)
		}
	}

	return writeAndReportHarvest(concepts, *output, "API Endpoint", harvester.WriteOptions{
		DryRun: *dryRun,
		Force:  *force,
	})
}

func runHarvestProto(args []string) error {
	fs := flag.NewFlagSet("harvest proto", flag.ContinueOnError)
	protoPath := fs.String("path", "", "Path to .proto file or directory containing .proto files")
	output := fs.String("output", "concepts", "Output directory for generated concepts")
	aiEnrich := fs.Bool("ai-enrich", false, "Use AI (Gemini) to generate business descriptions")
	aiModel := fs.String("model", "gemini-2.5-flash", "Gemini model to use for curation")
	apiKey := fs.String("api-key", "", "Gemini API key (overrides GEMINI_API_KEY env var)")
	dryRun, force := addHarvestWriteFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *protoPath == "" {
		fs.Usage()
		return fmt.Errorf("--path flag is required for proto harvesting")
	}

	h := harvester.NewProtobufHarvester(*protoPath)
	concepts, err := h.Harvest(context.Background())
	if err != nil {
		return fmt.Errorf("harvesting protobuf schemas failed: %w", err)
	}

	if *aiEnrich {
		fmt.Println("Running AI Curation on harvested concepts...")
		opts := ai.CurateOptions{Model: *aiModel, APIKey: *apiKey}
		if err := ai.CurateConcepts(context.Background(), concepts, opts); err != nil {
			fmt.Printf("Warning: AI curation failed: %v\n", err)
		}
	}

	return writeAndReportHarvest(concepts, *output, "Protobuf", harvester.WriteOptions{
		DryRun: *dryRun,
		Force:  *force,
	})
}

func runHarvestGit(args []string) error {
	fs := flag.NewFlagSet("harvest git", flag.ContinueOnError)
	repoPath := fs.String("repo", ".", "Path to the local git repository")
	output := fs.String("output", "concepts", "Output directory for generated concepts")
	aiEnrich := fs.Bool("ai-enrich", false, "Use AI (Gemini) to generate business descriptions")
	aiModel := fs.String("model", "gemini-2.5-flash", "Gemini model to use for curation")
	apiKey := fs.String("api-key", "", "Gemini API key (overrides GEMINI_API_KEY env var)")
	dryRun, force := addHarvestWriteFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}

	localRepoPath := *repoPath
	if parser.IsGitURL(*repoPath) {
		fmt.Printf("Cloning remote Git repository %q...\n", *repoPath)
		tempDir, err := os.MkdirTemp("", "okf-harvest-git-*")
		if err != nil {
			return fmt.Errorf("failed to create temporary directory for git clone: %w", err)
		}
		defer os.RemoveAll(tempDir)

		_, err = git.PlainClone(tempDir, false, &git.CloneOptions{
			URL:      *repoPath,
			Progress: os.Stdout,
		})
		if err != nil {
			return fmt.Errorf("failed to clone remote git repository: %w", err)
		}
		localRepoPath = tempDir
	}

	h := harvester.NewGitHarvester(localRepoPath)
	concepts, err := h.Harvest(context.Background())
	if err != nil {
		return fmt.Errorf("harvesting git repository failed: %w", err)
	}

	if *aiEnrich {
		fmt.Println("Running AI Curation on harvested concepts...")
		opts := ai.CurateOptions{Model: *aiModel, APIKey: *apiKey}
		if err := ai.CurateConcepts(context.Background(), concepts, opts); err != nil {
			fmt.Printf("Warning: AI curation failed: %v\n", err)
		}
	}

	return writeAndReportHarvest(concepts, *output, "Git", harvester.WriteOptions{
		DryRun: *dryRun,
		Force:  *force,
	})
}

func runHarvestWeb(args []string) error {
	fs := flag.NewFlagSet("harvest web", flag.ContinueOnError)
	url := fs.String("url", "", "Starting URL to crawl (e.g., https://docs.example.com)")
	depth := fs.Int("depth", 1, "Maximum crawl depth (default 1)")
	output := fs.String("output", "concepts", "Output directory for generated concepts")
	aiEnrich := fs.Bool("ai-enrich", false, "Use AI (Gemini) to extract structured metadata frontmatter")
	apiKey := fs.String("api-key", "", "Gemini API key (overrides GEMINI_API_KEY env var)")
	dryRun, force := addHarvestWriteFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *url == "" {
		fs.Usage()
		return fmt.Errorf("--url flag is required for web harvesting")
	}

	var llm *harvester.LLMClassifier
	if *aiEnrich {
		key := *apiKey
		if key == "" {
			key = os.Getenv("GEMINI_API_KEY")
		}
		if key == "" {
			return fmt.Errorf("--api-key or GEMINI_API_KEY environment variable is required when --ai-enrich is true")
		}
		var llmErr error
		llm, llmErr = harvester.NewLLMClassifier(context.Background(), key)
		if llmErr != nil {
			return fmt.Errorf("failed to initialize LLM classifier: %w", llmErr)
		}
		defer llm.Close()
	}

	h := harvester.NewWebHarvester(*url, *depth, llm)
	concepts, err := h.Harvest(context.Background())
	if err != nil {
		return fmt.Errorf("harvesting website failed: %w", err)
	}

	return writeAndReportHarvest(concepts, *output, "Web", harvester.WriteOptions{
		DryRun: *dryRun,
		Force:  *force,
	})
}

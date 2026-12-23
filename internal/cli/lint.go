package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/abcubed3/okf/pkg/bundle"
	"github.com/abcubed3/okf/pkg/config"
	"github.com/abcubed3/okf/pkg/hubclient"
	"github.com/abcubed3/okf/pkg/parser"
	"github.com/abcubed3/okf/pkg/projectconfig"
	"github.com/abcubed3/okf/pkg/validator"
)

type lintJSONReport struct {
	BundlePath string            `json:"bundle_path"`
	OKFVersion string            `json:"okf_version"`
	Valid      bool              `json:"valid"`
	Strict     bool              `json:"strict"`
	Summary    lintJSONSummary   `json:"summary"`
	Issues     []validator.Issue `json:"issues"`
}

type lintJSONSummary struct {
	Errors       int `json:"errors"`
	Warnings     int `json:"warnings"`
	TotalIssues  int `json:"total_issues"`
	Concepts     int `json:"concepts"`
	Verified     int `json:"verified"`
	Stale        int `json:"stale"`
	Deprecated   int `json:"deprecated"`
	SkippedFiles int `json:"skipped_files"`
}

type sarifLog struct {
	Schema  string     `json:"$schema"`
	Version string     `json:"version"`
	Runs    []sarifRun `json:"runs"`
}

type sarifRun struct {
	Tool    sarifTool     `json:"tool"`
	Results []sarifResult `json:"results"`
}

type sarifTool struct {
	Driver sarifDriver `json:"driver"`
}

type sarifDriver struct {
	Name           string      `json:"name"`
	Version        string      `json:"version,omitempty"`
	InformationURI string      `json:"informationUri,omitempty"`
	Rules          []sarifRule `json:"rules"`
}

type sarifRule struct {
	ID string `json:"id"`
}

type sarifResult struct {
	RuleID    string          `json:"ruleId"`
	Level     string          `json:"level"`
	Message   sarifMessage    `json:"message"`
	Locations []sarifLocation `json:"locations"`
}

type sarifMessage struct {
	Text string `json:"text"`
}

type sarifLocation struct {
	PhysicalLocation sarifPhysicalLocation `json:"physicalLocation"`
}

type sarifPhysicalLocation struct {
	ArtifactLocation sarifArtifactLocation `json:"artifactLocation"`
	Region           sarifRegion           `json:"region"`
}

type sarifArtifactLocation struct {
	URI string `json:"uri"`
}

type sarifRegion struct {
	StartLine int `json:"startLine"`
}

func normalizeSlashPath(p string) string {
	return filepath.ToSlash(strings.ReplaceAll(p, "\\", "/"))
}

func formatLintIssueText(issue validator.Issue) string {
	severityPrefix := "[WARN] "
	if issue.Severity == validator.SeverityError {
		severityPrefix = "[ERROR]"
	}
	line := issue.Line
	if line <= 0 {
		line = 1
	}
	if issue.RuleID != "" {
		return fmt.Sprintf("  %s %s:%d: %s [%s]", severityPrefix, issue.Path, line, issue.Message, issue.RuleID)
	}
	return fmt.Sprintf("  %s %s:%d: %s", severityPrefix, issue.Path, line, issue.Message)
}

func buildSARIFLog(issues []validator.Issue) sarifLog {
	ruleSet := make(map[string]struct{})
	results := make([]sarifResult, 0, len(issues))

	for _, issue := range issues {
		if issue.RuleID != "" {
			ruleSet[issue.RuleID] = struct{}{}
		}
		level := "warning"
		if issue.Severity == validator.SeverityError {
			level = "error"
		}
		line := issue.Line
		if line <= 0 {
			line = 1
		}
		results = append(results, sarifResult{
			RuleID:  issue.RuleID,
			Level:   level,
			Message: sarifMessage{Text: issue.Message},
			Locations: []sarifLocation{
				{
					PhysicalLocation: sarifPhysicalLocation{
						ArtifactLocation: sarifArtifactLocation{
							URI: normalizeSlashPath(issue.Path),
						},
						Region: sarifRegion{
							StartLine: line,
						},
					},
				},
			},
		})
	}

	rules := make([]sarifRule, 0, len(ruleSet))
	for id := range ruleSet {
		rules = append(rules, sarifRule{ID: id})
	}
	sort.Slice(rules, func(i, j int) bool {
		return rules[i].ID < rules[j].ID
	})

	return sarifLog{
		Schema:  "https://json.schemastore.org/sarif-2.1.0.json",
		Version: "2.1.0",
		Runs: []sarifRun{
			{
				Tool: sarifTool{
					Driver: sarifDriver{
						Name:           "okf",
						Version:        Version,
						InformationURI: "https://github.com/abcubed3/okf",
						Rules:          rules,
					},
				},
				Results: results,
			},
		},
	}
}

// RunLint executes the linting check on a specified target bundle path.
func RunLint(args []string) error {
	bundlePath := "."
	host := ""
	apiKey := ""
	strict := false
	migrateV03 := false
	dryRun := false
	configPath := ""
	noGitignore := false
	var ignorePatterns stringSliceFlag
	format := "text"

	fs := flag.NewFlagSet("lint", flag.ContinueOnError)
	fs.StringVar(&host, "host", "", "OKF Hub host URL for remote resolution (overrides okf.yaml, OKF_HUB_HOST, and ~/.okf/config.json)")
	fs.StringVar(&apiKey, "api-key", "", "OKF Hub API Key for remote resolution")
	fs.BoolVar(&strict, "strict", false, "Treat validation warnings as errors")
	fs.BoolVar(&migrateV03, "migrate-v03", false, "Migrate bundle in-place to OKF v0.3 conformance before linting")
	fs.BoolVar(&dryRun, "dry-run", false, "Preview --migrate-v03 changes without writing files to disk")
	fs.StringVar(&configPath, "config", "", "Path to okf.yaml project configuration file")
	fs.Var(&ignorePatterns, "ignore", "Additional gitignore-style pattern to exclude (repeatable)")
	fs.BoolVar(&noGitignore, "no-gitignore", false, "Disable .gitignore matching during bundle traversal")
	fs.StringVar(&format, "format", "text", "Output format: text, json, or sarif")
	positional, err := parseFlagsInterspersed(fs, args)
	if err != nil {
		return err
	}

	format = strings.ToLower(strings.TrimSpace(format))
	switch format {
	case "text", "json", "sarif":
	default:
		return fmt.Errorf("unsupported lint format %q (expected text, json, or sarif)", format)
	}
	structured := format == "json" || format == "sarif"

	setFlags := flagSetMap(fs)
	bundleExplicit := len(positional) > 0
	var projCfg *projectconfig.Config
	if bundleExplicit {
		bundlePath = positional[0]
	} else {
		projCfg, err = projectconfig.Load(".", configPath)
		if err != nil {
			return err
		}
		if projCfg.Bundle != "" {
			bundlePath = projCfg.ResolvePath(projCfg.Bundle)
		}
	}

	localPath, cleanup, err := parser.ResolvePath(bundlePath)
	if err != nil {
		if !parser.IsGitURL(bundlePath) && errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("failed to parse bundle: %w", err)
		}
		return fmt.Errorf("failed to resolve bundle path: %w", err)
	}
	defer cleanup()

	absPath, err := filepath.Abs(localPath)
	if err != nil {
		return fmt.Errorf("failed to resolve absolute path: %w", err)
	}

	if projCfg == nil {
		projCfg, err = projectconfig.Load(absPath, configPath)
		if err != nil {
			return err
		}
	}

	if !setFlags["strict"] && projCfg.Lint.Strict != nil {
		strict = *projCfg.Lint.Strict
	}
	if !setFlags["host"] && projCfg.Lint.Host != "" {
		host = projCfg.Lint.Host
	}

	host = config.GetHost(host)
	if _, err := hubclient.ValidateHubHostURL(host); err != nil {
		return err
	}
	apiKey = config.GetAPIKey(apiKey)

	parseOpts := buildParseOptions(projCfg, setFlags, noGitignore, ignorePatterns)

	if !structured {
		fmt.Printf("Linting OKF bundle at: %s...\n", absPath)
	}

	b, err := parser.ParseBundleWithOptions(context.Background(), absPath, parseOpts)
	if err != nil {
		return fmt.Errorf("failed to parse bundle: %w", err)
	}

	if migrateV03 {
		if parser.IsGitURL(bundlePath) && !dryRun {
			return fmt.Errorf("--migrate-v03 cannot write directly to remote Git URL %q (clone locally or pass --dry-run)", bundlePath)
		}
		report, migErr := bundle.MigrateBundleToV03(b, dryRun)
		if migErr != nil {
			return fmt.Errorf("failed to migrate bundle to OKF v0.3: %w", migErr)
		}
		migOut := os.Stdout
		if structured {
			migOut = os.Stderr
		}
		if report.Updated == 0 {
			_, _ = fmt.Fprintln(migOut, "Migration check: bundle already conforms to OKF v0.3 conventions (0 files modified).")
		} else {
			prefix := "Migrated"
			if dryRun {
				prefix = "[DRY RUN] Would migrate"
			}
			_, _ = fmt.Fprintf(migOut, "%s %d file(s) to OKF v0.3:\n", prefix, report.Updated)
			for _, f := range report.Files {
				for _, act := range f.Actions {
					_, _ = fmt.Fprintf(migOut, "  - %s: %s\n", f.Path, act)
				}
			}
			if !dryRun {
				b, err = parser.ParseBundleWithOptions(context.Background(), absPath, parseOpts)
				if err != nil {
					return fmt.Errorf("failed to re-parse migrated bundle: %w", err)
				}
			}
		}
	}

	opts := validator.Options{
		Host:   host,
		APIKey: apiKey,
	}
	issues := validator.ValidateBundle(b, opts)

	errorsCount := 0
	warningsCount := 0

	for _, issue := range issues {
		if issue.Severity == validator.SeverityError {
			errorsCount++
		} else {
			warningsCount++
		}
	}

	// Summarize OKF v0.3 Trust Signal metrics
	verCount := 0
	staleCount := 0
	deprecatedCount := 0
	now := time.Now()

	for _, c := range b.Concepts {
		if c.IsVerified() {
			verCount++
		}
		if c.IsStale(now) {
			staleCount++
		}
		if c.IsDeprecated() {
			deprecatedCount++
		}
	}

	targetVer := b.OKFVersion
	if targetVer == "" {
		targetVer = "0.3 (default)"
	}

	switch format {
	case "json":
		jsonIssues := make([]validator.Issue, 0, len(issues))
		jsonIssues = append(jsonIssues, issues...)
		report := lintJSONReport{
			BundlePath: absPath,
			OKFVersion: targetVer,
			Valid:      errorsCount == 0 && (!strict || warningsCount == 0),
			Strict:     strict,
			Summary: lintJSONSummary{
				Errors:       errorsCount,
				Warnings:     warningsCount,
				TotalIssues:  len(jsonIssues),
				Concepts:     len(b.Concepts),
				Verified:     verCount,
				Stale:        staleCount,
				Deprecated:   deprecatedCount,
				SkippedFiles: len(b.SkippedFiles),
			},
			Issues: jsonIssues,
		}
		encoded, marshalErr := json.MarshalIndent(report, "", "  ")
		if marshalErr != nil {
			return fmt.Errorf("failed to encode JSON lint report: %w", marshalErr)
		}
		fmt.Println(string(encoded))
	case "sarif":
		sarifPayload := buildSARIFLog(issues)
		encoded, marshalErr := json.MarshalIndent(sarifPayload, "", "  ")
		if marshalErr != nil {
			return fmt.Errorf("failed to encode SARIF lint report: %w", marshalErr)
		}
		fmt.Println(string(encoded))
	default:
		for _, issue := range issues {
			fmt.Println(formatLintIssueText(issue))
		}

		fmt.Println()
		if len(b.SkippedFiles) > 0 {
			fmt.Printf("Bundle Summary [OKF v%s]: %d concepts total (%d verified, %d stale, %d deprecated, %d non-concept .md skipped)\n",
				targetVer, len(b.Concepts), verCount, staleCount, deprecatedCount, len(b.SkippedFiles))
		} else {
			fmt.Printf("Bundle Summary [OKF v%s]: %d concepts total (%d verified, %d stale, %d deprecated)\n",
				targetVer, len(b.Concepts), verCount, staleCount, deprecatedCount)
		}

		if errorsCount > 0 || warningsCount > 0 {
			fmt.Printf("Validation complete: %d errors, %d warnings found.\n", errorsCount, warningsCount)
		} else {
			fmt.Println("Validation complete: OKF bundle is perfectly valid! 🎉")
		}
	}

	if errorsCount > 0 || (strict && warningsCount > 0) {
		if strict && warningsCount > 0 && errorsCount == 0 {
			return fmt.Errorf("validation failed with %d warnings (strict mode)", warningsCount)
		}
		if strict && warningsCount > 0 {
			return fmt.Errorf("validation failed with %d errors and %d warnings (strict mode)", errorsCount, warningsCount)
		}
		return fmt.Errorf("validation failed with %d errors", errorsCount)
	}
	return nil
}

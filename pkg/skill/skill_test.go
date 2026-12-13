package skill_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/abcubed3/okf/pkg/bundle"
	"github.com/abcubed3/okf/pkg/skill"
)

func createTestBundle() *bundle.Bundle {
	b := bundle.NewBundle("/test/bundle")

	// 1. Metric concept
	b.Concepts["metrics/mrr"] = &bundle.Concept{
		ID:   "metrics/mrr",
		Path: "/test/bundle/metrics/mrr.md",
		Frontmatter: bundle.Frontmatter{
			Type:       "Metric",
			Title:      "Monthly Recurring Revenue",
			Desc:       "Normalized monthly revenue from active customer subscriptions.",
			Resource:   "analytics.mrr_daily",
			Tags:       []string{"finance", "revenue"},
			Status:     bundle.ConceptLifecycleStable,
			StaleAfter: "2027-01-01T00:00:00Z",
			Verified: []bundle.ActorInfo{
				{By: "human:alice@company.com", At: "2026-08-01T12:00:00Z"},
			},
		},
		Body: "## Business Logic\nOnly active subscriptions count.",
	}

	// 2. Attestation concept
	b.Concepts["attestations/mrr_query"] = &bundle.Concept{
		ID:   "attestations/mrr_query",
		Path: "/test/bundle/attestations/mrr_query.md",
		Frontmatter: bundle.Frontmatter{
			Type:   "Attestation",
			Title:  "Sanctioned MRR Calculation Query",
			Desc:   "Audited query for MRR calculation.",
			Tags:   []string{"finance", "sql"},
			Status: bundle.ConceptLifecycleStable,
			Attestation: &bundle.Attestation{
				Query:    "SELECT SUM(amount) AS total_mrr FROM subscriptions WHERE status = 'active';",
				Executor: "BigQuery",
				Attester: "finance-team@company.com",
			},
			Verified: []bundle.ActorInfo{
				{By: "human:bob@company.com", At: "2026-08-01T12:00:00Z"},
			},
		},
		Body: "Sanctioned computation query.",
	}

	// 3. Table concept
	b.Concepts["tables/users"] = &bundle.Concept{
		ID:   "tables/users",
		Path: "/test/bundle/tables/users.md",
		Frontmatter: bundle.Frontmatter{
			Type:   "PostgreSQL Table",
			Title:  "Users Table",
			Desc:   "User account entities.",
			Tags:   []string{"core", "users"},
			Status: bundle.ConceptLifecycleStable,
		},
		Body: "| id | email | status |",
	}

	// 4. OKF v0.2 Attested Computation concept
	b.Concepts["computations/revenue"] = &bundle.Concept{
		ID:   "computations/revenue",
		Path: "/test/bundle/computations/revenue.md",
		Frontmatter: bundle.Frontmatter{
			Type:     "Attested Computation",
			Title:    "Revenue for Fiscal Year",
			Desc:     "Recognized revenue for a fiscal year.",
			Tags:     []string{"finance", "revenue"},
			Status:   bundle.ConceptLifecycleStable,
			Runtime:  "bigquery",
			Executor: &bundle.Executor{Resource: "references/skills/run-on-bq.md"},
			Attester: &bundle.Attester{Resource: "references/attesters/revenue.py"},
		},
		Body: "# Computation\n\n    SELECT SUM(amount) AS revenue\n    FROM finance.recognized_revenue\n    WHERE fiscal_year = @year\n",
	}

	return b
}

func TestExportBundleToSkill(t *testing.T) {
	b := createTestBundle()

	opts := skill.ExportOptions{
		Name:                "finance-knowledge",
		Description:         "Finance metrics and sanctioned queries.",
		IncludeAttestations: true,
	}

	content, err := skill.ExportBundleToSkill(b, opts)
	if err != nil {
		t.Fatalf("ExportBundleToSkill failed: %v", err)
	}

	// Verify frontmatter
	if !strings.Contains(content, "name: finance-knowledge") {
		t.Errorf("Expected skill frontmatter to contain 'name: finance-knowledge', got:\n%s", content)
	}
	if !strings.Contains(content, "description: Finance metrics and sanctioned queries.") {
		t.Errorf("Expected skill frontmatter description, got:\n%s", content)
	}

	// Verify Attested Computations section
	if !strings.Contains(content, "## 📐 Sanctioned Computations & Attested Queries") {
		t.Errorf("Expected sanctioned computations section")
	}
	if !strings.Contains(content, "SELECT SUM(amount) AS total_mrr") {
		t.Errorf("Expected attested SQL query to be included")
	}
	if !strings.Contains(content, "SELECT SUM(amount) AS revenue") {
		t.Errorf("Expected OKF v0.2 Attested Computation SQL query to be included, got:\n%s", content)
	}
	if !strings.Contains(content, "**Target Runtime / Engine:** `bigquery`") {
		t.Errorf("Expected OKF v0.2 Runtime metadata to be included, got:\n%s", content)
	}

	// Verify Concepts Catalog
	if !strings.Contains(content, "## 📚 Domain Concepts & Schema Catalog") {
		t.Errorf("Expected domain concepts catalog section")
	}
	if !strings.Contains(content, "Monthly Recurring Revenue (`metrics/mrr`)") {
		t.Errorf("Expected MRR concept in catalog")
	}
	if !strings.Contains(content, "Users Table (`tables/users`)") {
		t.Errorf("Expected Users Table concept in catalog")
	}
}

func TestExportBundleToSkill_Filtering(t *testing.T) {
	b := createTestBundle()

	// Filter by tag: finance
	opts := skill.ExportOptions{
		Name: "finance-only",
		Tags: []string{"finance"},
	}

	content, err := skill.ExportBundleToSkill(b, opts)
	if err != nil {
		t.Fatalf("ExportBundleToSkill failed: %v", err)
	}

	if !strings.Contains(content, "Monthly Recurring Revenue") {
		t.Errorf("Expected finance metric to be included")
	}
	if strings.Contains(content, "Users Table") {
		t.Errorf("Expected non-finance concept 'Users Table' to be excluded")
	}

	// Filter by type: Metric
	optsType := skill.ExportOptions{
		Name:  "metrics-only",
		Types: []string{"Metric"},
	}

	contentMetric, err := skill.ExportBundleToSkill(b, optsType)
	if err != nil {
		t.Fatalf("ExportBundleToSkill failed: %v", err)
	}

	if !strings.Contains(contentMetric, "Monthly Recurring Revenue") {
		t.Errorf("Expected Metric concept to be included")
	}
	if strings.Contains(contentMetric, "Sanctioned MRR Calculation Query") {
		t.Errorf("Expected Attestation concept to be excluded when filtering by type=Metric")
	}
}

func TestInstallOfficialSkill(t *testing.T) {
	tmpDir := t.TempDir()
	targetDir := filepath.Join(tmpDir, "skills", "okf")

	installedPath, err := skill.InstallOfficialSkill(skill.InstallOptions{
		TargetDir: targetDir,
	})
	if err != nil {
		t.Fatalf("InstallOfficialSkill failed: %v", err)
	}

	if installedPath != targetDir {
		t.Errorf("Expected installed path %s, got %s", targetDir, installedPath)
	}

	skillFile := filepath.Join(targetDir, "SKILL.md")
	data, err := os.ReadFile(skillFile)
	if err != nil {
		t.Fatalf("Failed to read installed SKILL.md: %v", err)
	}

	if !strings.Contains(string(data), "name: okf") {
		t.Errorf("Expected installed SKILL.md to contain 'name: okf'")
	}

	for _, refName := range []string{"spec-v03.md", "spec-v02.md"} {
		refFile := filepath.Join(targetDir, "references", refName)
		if _, err := os.Stat(refFile); os.IsNotExist(err) {
			t.Errorf("Expected reference file %s to exist", refName)
		}
	}

	cheatFile := filepath.Join(targetDir, "references", "cli-cheatsheet.md")
	if _, err := os.Stat(cheatFile); os.IsNotExist(err) {
		t.Errorf("Expected reference file cli-cheatsheet.md to exist")
	}

	exampleFile := filepath.Join(targetDir, "examples", "attestations", "mrr_query.md")
	if _, err := os.Stat(exampleFile); os.IsNotExist(err) {
		t.Errorf("Expected example file attestations/mrr_query.md to exist")
	}
}

func TestOfficialSkillNoScannerPatterns(t *testing.T) {
	tmpDir := t.TempDir()
	targetDir := filepath.Join(tmpDir, "skills", "okf")

	if _, err := skill.InstallOfficialSkill(skill.InstallOptions{
		TargetDir: targetDir,
	}); err != nil {
		t.Fatalf("InstallOfficialSkill failed: %v", err)
	}

	forbiddenSubstrings := []string{
		"@latest",
		"user:pass@",
		"$DB_URL",
		"exec.Command",
		"subprocess.run",
		"--api-key",
		"GOOGLE_APPLICATION_CREDENTIALS",
		"<!-- no-shell-exec -->",
		"<!-- no-credential-access -->",
	}
	curlPipeShellRe := regexp.MustCompile(`(?i)curl[^\n]*\|\s*(ba)?sh\b`)

	scannedFiles := 0
	seen := make(map[string]bool)

	err := filepath.WalkDir(targetDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}

		rel, err := filepath.Rel(targetDir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		seen[rel] = true
		scannedFiles++

		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		content := string(data)

		if match := curlPipeShellRe.FindString(content); match != "" {
			t.Errorf("embedded skill file %q contains forbidden piped shell installer pattern %q", rel, match)
		}
		for _, pattern := range forbiddenSubstrings {
			if strings.Contains(content, pattern) {
				t.Errorf("embedded skill file %q contains forbidden scanner pattern %q", rel, pattern)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir failed: %v", err)
	}

	if scannedFiles == 0 {
		t.Fatal("expected at least one embedded skill file to be scanned")
	}
	for _, required := range []string{"SKILL.md", "references/cli-cheatsheet.md"} {
		if !seen[required] {
			t.Errorf("expected embedded skill file %q to be scanned", required)
		}
	}
}

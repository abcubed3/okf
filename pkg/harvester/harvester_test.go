package harvester

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/abcubed3/okf/pkg/bundle"
)

func TestWriteConceptsWithOptions_DryRunIsolation(t *testing.T) {
	outputDir := filepath.Join(t.TempDir(), "nested-concepts")
	concepts := []*bundle.Concept{
		{
			ID:   "tables/users",
			Path: "tables/users.md",
			Frontmatter: bundle.Frontmatter{
				Type:  "PostgreSQL Table",
				Title: "users",
			},
			Body: "# users\n\nFreshly harvested.",
		},
	}

	summary, err := WriteConceptsWithOptions(concepts, outputDir, WriteOptions{DryRun: true})
	if err != nil {
		t.Fatalf("WriteConceptsWithOptions(DryRun: true) unexpected error: %v", err)
	}
	if !summary.DryRun {
		t.Errorf("expected summary.DryRun=true, got false")
	}
	if summary.Created != 1 || summary.Skipped != 0 || summary.Overwritten != 0 {
		t.Errorf("unexpected summary counts: %+v", summary)
	}
	if len(summary.Actions) != 1 || summary.Actions[0].Action != WriteActionCreate || summary.Actions[0].RelPath != "tables/users.md" {
		t.Errorf("unexpected summary actions: %+v", summary.Actions)
	}

	// Output directory and target file must not have been created.
	if _, err := os.Stat(outputDir); !os.IsNotExist(err) {
		t.Fatalf("expected outputDir %q not to exist after dry-run, stat err=%v", outputDir, err)
	}

	// Concept frontmatter should not be mutated during dry-run.
	if concepts[0].Frontmatter.Generated != nil {
		t.Errorf("expected Frontmatter.Generated to remain nil during dry-run, got %+v", concepts[0].Frontmatter.Generated)
	}
	if concepts[0].Frontmatter.Status != "" {
		t.Errorf("expected Frontmatter.Status to remain empty during dry-run, got %q", concepts[0].Frontmatter.Status)
	}
}

func TestWriteConceptsWithOptions_DryRunPathContainment(t *testing.T) {
	outputDir := t.TempDir()
	concepts := []*bundle.Concept{
		{
			ID:   "escape",
			Path: "../outside.md",
			Body: "should fail",
		},
	}

	_, err := WriteConceptsWithOptions(concepts, outputDir, WriteOptions{DryRun: true})
	if err == nil {
		t.Fatalf("expected path containment error during dry-run, got nil")
	}
	if !strings.Contains(err.Error(), "escapes output directory") {
		t.Errorf("expected escapes output directory error, got %v", err)
	}
}

func TestWriteConceptsWithOptions_DefaultSkipsExistingAndHighlightsVerified(t *testing.T) {
	outputDir := t.TempDir()
	tablesDir := filepath.Join(outputDir, "tables")
	if err := os.MkdirAll(tablesDir, 0755); err != nil {
		t.Fatalf("failed to create tables dir: %v", err)
	}

	unverifiedContent := "---\ntype: PostgreSQL Table\ntitle: users\n---\n\n# Curated Users\n"
	verifiedListContent := "---\ntype: PostgreSQL Table\ntitle: orders\nverified:\n  - by: human:alice\n    at: \"2026-01-15T10:00:00Z\"\n---\n\n# Curated Orders\n"
	verifiedSingleContent := "---\ntype: PostgreSQL Table\ntitle: payments\nverified:\n  by: team:finops\n  at: \"2026-02-01T12:00:00Z\"\n---\n\n# Curated Payments\n"

	files := map[string]string{
		"tables/users.md":    unverifiedContent,
		"tables/orders.md":   verifiedListContent,
		"tables/payments.md": verifiedSingleContent,
	}
	for rel, content := range files {
		if err := os.WriteFile(filepath.Join(outputDir, rel), []byte(content), 0644); err != nil {
			t.Fatalf("failed to seed %s: %v", rel, err)
		}
	}

	concepts := []*bundle.Concept{
		{ID: "tables/users", Path: "tables/users.md", Frontmatter: bundle.Frontmatter{Title: "users"}, Body: "HARVESTED USERS"},
		{ID: "tables/orders", Path: "tables/orders.md", Frontmatter: bundle.Frontmatter{Title: "orders"}, Body: "HARVESTED ORDERS"},
		{ID: "tables/payments", Path: "tables/payments.md", Frontmatter: bundle.Frontmatter{Title: "payments"}, Body: "HARVESTED PAYMENTS"},
		{ID: "tables/invoices", Path: "tables/invoices.md", Frontmatter: bundle.Frontmatter{Title: "invoices"}, Body: "HARVESTED INVOICES"},
	}

	summary, err := WriteConceptsWithOptions(concepts, outputDir, WriteOptions{})
	if err != nil {
		t.Fatalf("WriteConceptsWithOptions unexpected error: %v", err)
	}

	if summary.Created != 1 || summary.Skipped != 3 || summary.Overwritten != 0 {
		t.Fatalf("unexpected counts: %+v", summary)
	}
	if summary.VerifiedSkipped != 2 || summary.VerifiedOverwritten != 0 {
		t.Fatalf("expected VerifiedSkipped=2 VerifiedOverwritten=0, got %+v", summary)
	}

	actionByPath := make(map[string]WriteAction, len(summary.Actions))
	for _, a := range summary.Actions {
		actionByPath[a.RelPath] = a
	}

	if a := actionByPath["tables/invoices.md"]; a.Action != WriteActionCreate || a.Verified {
		t.Errorf("unexpected action for invoices.md: %+v", a)
	}
	if a := actionByPath["tables/users.md"]; a.Action != WriteActionSkip || a.Verified {
		t.Errorf("unexpected action for users.md: %+v", a)
	}
	if a := actionByPath["tables/orders.md"]; a.Action != WriteActionSkip || !a.Verified {
		t.Errorf("unexpected action for orders.md: %+v", a)
	}
	if a := actionByPath["tables/payments.md"]; a.Action != WriteActionSkip || !a.Verified {
		t.Errorf("unexpected action for payments.md: %+v", a)
	}

	// Verify existing files were untouched.
	for rel, want := range files {
		got, err := os.ReadFile(filepath.Join(outputDir, rel))
		if err != nil {
			t.Fatalf("failed to read %s: %v", rel, err)
		}
		if string(got) != want {
			t.Errorf("existing file %s was modified!\ngot:\n%s\nwant:\n%s", rel, string(got), want)
		}
	}

	// Verify new file was created.
	gotInvoices, err := os.ReadFile(filepath.Join(outputDir, "tables/invoices.md"))
	if err != nil {
		t.Fatalf("expected tables/invoices.md to be created: %v", err)
	}
	if !strings.Contains(string(gotInvoices), "HARVESTED INVOICES") {
		t.Errorf("unexpected content in tables/invoices.md: %s", string(gotInvoices))
	}
}

func TestWriteConceptsWithOptions_DryRunForceAndActualForceOverwrite(t *testing.T) {
	outputDir := t.TempDir()
	tablesDir := filepath.Join(outputDir, "tables")
	if err := os.MkdirAll(tablesDir, 0755); err != nil {
		t.Fatalf("failed to create tables dir: %v", err)
	}

	verifiedContent := "---\ntype: PostgreSQL Table\ntitle: orders\nverified:\n  - by: human:alice\n    at: \"2026-01-15T10:00:00Z\"\n---\n\n# Curated Orders\n"
	ordersPath := filepath.Join(outputDir, "tables/orders.md")
	if err := os.WriteFile(ordersPath, []byte(verifiedContent), 0644); err != nil {
		t.Fatalf("failed to seed orders.md: %v", err)
	}

	concepts := []*bundle.Concept{
		{ID: "tables/orders", Path: "tables/orders.md", Frontmatter: bundle.Frontmatter{Title: "orders"}, Body: "FRESH ORDERS"},
		{ID: "tables/items", Path: "tables/items.md", Frontmatter: bundle.Frontmatter{Title: "items"}, Body: "FRESH ITEMS"},
	}

	// 1. Dry-run + Force should preview overwrite & create without changing disk.
	drySummary, err := WriteConceptsWithOptions(concepts, outputDir, WriteOptions{DryRun: true, Force: true})
	if err != nil {
		t.Fatalf("WriteConceptsWithOptions(DryRun: true, Force: true) error: %v", err)
	}
	if drySummary.Created != 1 || drySummary.Overwritten != 1 || drySummary.Skipped != 0 || drySummary.VerifiedOverwritten != 1 {
		t.Fatalf("unexpected dry-run+force summary: %+v", drySummary)
	}
	if data, err := os.ReadFile(ordersPath); err != nil || string(data) != verifiedContent {
		t.Fatalf("orders.md changed during dry-run+force: err=%v content=%q", err, string(data))
	}
	if _, err := os.Stat(filepath.Join(outputDir, "tables/items.md")); !os.IsNotExist(err) {
		t.Fatalf("items.md should not exist after dry-run+force")
	}

	// 2. Actual Force overwrite replaces existing file and creates missing file.
	forceSummary, err := WriteConceptsWithOptions(concepts, outputDir, WriteOptions{Force: true})
	if err != nil {
		t.Fatalf("WriteConceptsWithOptions(Force: true) error: %v", err)
	}
	if forceSummary.Created != 1 || forceSummary.Overwritten != 1 || forceSummary.Skipped != 0 || forceSummary.VerifiedOverwritten != 1 {
		t.Fatalf("unexpected force summary: %+v", forceSummary)
	}

	gotOrders, err := os.ReadFile(ordersPath)
	if err != nil {
		t.Fatalf("failed to read overwritten orders.md: %v", err)
	}
	if !strings.Contains(string(gotOrders), "FRESH ORDERS") {
		t.Errorf("expected overwritten orders.md to contain FRESH ORDERS, got:\n%s", string(gotOrders))
	}
	gotItems, err := os.ReadFile(filepath.Join(outputDir, "tables/items.md"))
	if err != nil {
		t.Fatalf("failed to read created items.md: %v", err)
	}
	if !strings.Contains(string(gotItems), "FRESH ITEMS") {
		t.Errorf("expected created items.md to contain FRESH ITEMS, got:\n%s", string(gotItems))
	}
}

func TestWriteConcepts_BackwardCompatibleOverwrite(t *testing.T) {
	outputDir := t.TempDir()
	target := filepath.Join(outputDir, "tables/users.md")
	if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	if err := os.WriteFile(target, []byte("OLD CONTENT"), 0644); err != nil {
		t.Fatalf("seed write failed: %v", err)
	}

	concepts := []*bundle.Concept{
		{ID: "tables/users", Path: "tables/users.md", Frontmatter: bundle.Frontmatter{Title: "users"}, Body: "NEW CONTENT"},
	}
	if err := WriteConcepts(concepts, outputDir); err != nil {
		t.Fatalf("WriteConcepts unexpected error: %v", err)
	}

	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read failed: %v", err)
	}
	if !strings.Contains(string(got), "NEW CONTENT") {
		t.Errorf("expected WriteConcepts to preserve unconditional overwrite, got:\n%s", string(got))
	}
}

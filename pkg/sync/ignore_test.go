package sync

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/abcubed3/okf/pkg/bundle"
	"github.com/abcubed3/okf/pkg/projectconfig"
)

type recordingConnector struct {
	name   string
	pushed []*bundle.Concept
}

func (r *recordingConnector) Name() string                              { return r.name }
func (r *recordingConnector) Initialize(context.Context, *Config) error { return nil }
func (r *recordingConnector) Pull(context.Context) ([]*bundle.Concept, error) {
	return nil, nil
}
func (r *recordingConnector) Push(_ context.Context, concepts []*bundle.Concept) error {
	r.pushed = append(r.pushed, concepts...)
	return nil
}

func TestLoadConfig_BackwardCompatibleWithConnectorsOnlyAndSharedOKFYAML(t *testing.T) {
	dir := t.TempDir()

	connectorsOnly := filepath.Join(dir, "connectors_only.yaml")
	if err := os.WriteFile(connectorsOnly, []byte(`
connectors:
  google_drive:
    type: google_drive
    folder_id: "folder-123"
    resolve_linked_resources: true
`), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadConfig(connectorsOnly)
	if err != nil {
		t.Fatalf("LoadConfig(connectors_only) failed: %v", err)
	}
	if cfg.Connectors.GoogleDrive == nil || cfg.Connectors.GoogleDrive.FolderID != "folder-123" {
		t.Fatalf("unexpected GoogleDrive config: %+v", cfg.Connectors.GoogleDrive)
	}

	shared := filepath.Join(dir, "shared.yaml")
	if err := os.WriteFile(shared, []byte(`
bundle: ./knowledge
ignore:
  patterns:
    - "vendor/"
lint:
  strict: true
connectors:
  notion:
    token: "tok-1"
    parent_id: "page-1"
`), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg2, err := LoadConfig(shared)
	if err != nil {
		t.Fatalf("LoadConfig(shared) failed: %v", err)
	}
	if cfg2.Connectors.Notion == nil || cfg2.Connectors.Notion.ParentID != "page-1" {
		t.Fatalf("unexpected Notion config: %+v", cfg2.Connectors.Notion)
	}
}

func TestEngine_SyncOnceAppliesProjectIgnoreRules(t *testing.T) {
	dir := t.TempDir()

	writeFile := func(rel, content string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeFile("okf.yaml", `
ignore:
  patterns:
    - "generated/"
`)
	writeFile(".gitignore", "vendor/\n")
	writeFile("keep.md", "---\ntype: Concept\ntitle: Keep\ndescription: Kept\n---\n# Keep\n")
	writeFile("vendor/skip.md", "---\ntype: Concept\ntitle: Skip\ndescription: Ignored by gitignore\n---\n# Skip\n")
	writeFile("generated/skip2.md", "---\ntype: Concept\ntitle: Skip2\ndescription: Ignored by okf.yaml\n---\n# Skip2\n")

	projCfg, err := projectconfig.LoadFile(filepath.Join(dir, "okf.yaml"))
	if err != nil {
		t.Fatalf("projectconfig.LoadFile failed: %v", err)
	}
	parseOpts := projCfg.ParseOptions()

	rec := &recordingConnector{name: "mock"}
	eng := &Engine{
		bundlePath: dir,
		config:     &Config{},
		parseOpts:  &parseOpts,
		state:      NewStateManager(dir),
	}
	eng.Register(rec)

	if err := eng.syncOnce(context.Background()); err != nil {
		t.Fatalf("syncOnce failed: %v", err)
	}

	if len(rec.pushed) != 1 || rec.pushed[0].ID != "keep" {
		ids := make([]string, 0, len(rec.pushed))
		for _, c := range rec.pushed {
			ids = append(ids, c.ID)
		}
		t.Fatalf("expected only [keep] to be synced, got %v", ids)
	}
}

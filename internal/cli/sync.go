package cli

import (
	"flag"
	"fmt"
	"path/filepath"

	"github.com/abcubed3/okf/pkg/parser"
	"github.com/abcubed3/okf/pkg/projectconfig"
	okfsync "github.com/abcubed3/okf/pkg/sync"
)

// RunSync handles the 'sync' subcommand to start the bi-directional knowledge sync daemon.
func RunSync(args []string) error {
	fs := flag.NewFlagSet("sync", flag.ContinueOnError)
	bundlePath := fs.String("bundle", ".", "Path to the OKF knowledge bundle directory")
	configPath := fs.String("config", "okf.yaml", "Path to the sync configuration file")
	daemon := fs.Bool("daemon", false, "Run continuously as a daemon")
	interval := fs.Int("interval", 300, "Sync interval in seconds (when running as daemon)")
	dryRun := fs.Bool("dry-run", false, "Preview sync actions without writing to remote APIs or local files")
	if err := fs.Parse(args); err != nil {
		return err
	}

	setFlags := flagSetMap(fs)
	targetBundle := *bundlePath
	effectiveConfig := *configPath
	var projCfg *projectconfig.Config
	var err error

	if !setFlags["bundle"] {
		if setFlags["config"] {
			projCfg, err = projectconfig.LoadIfExists(*configPath)
		} else {
			projCfg, err = projectconfig.Load(".", "")
		}
		if err != nil {
			return err
		}
		if projCfg.Bundle != "" {
			targetBundle = projCfg.ResolvePath(projCfg.Bundle)
		}
		if !setFlags["config"] && projCfg.Path != "" {
			effectiveConfig = projCfg.Path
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
		if setFlags["config"] {
			projCfg, err = projectconfig.LoadIfExists(*configPath)
		} else {
			projCfg, err = projectconfig.Load(absBundlePath, "")
		}
		if err != nil {
			return err
		}
		if !setFlags["config"] && projCfg.Path != "" {
			effectiveConfig = projCfg.Path
		}
	}

	parseOpts := projCfg.ParseOptions()

	fmt.Printf("Starting OKF Sync Engine for bundle at %s (Config: %s)\n", absBundlePath, effectiveConfig)
	if err := okfsync.RunWithOptions(okfsync.SyncOptions{
		BundlePath:   absBundlePath,
		ConfigPath:   effectiveConfig,
		Daemon:       *daemon,
		Interval:     *interval,
		DryRun:       *dryRun,
		ParseOptions: &parseOpts,
	}); err != nil {
		return fmt.Errorf("sync engine failed: %w", err)
	}

	return nil
}

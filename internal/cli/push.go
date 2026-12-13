package cli

import (
	"flag"
	"fmt"

	"github.com/abcubed3/okf/pkg/config"
	"github.com/abcubed3/okf/pkg/publish"
)

// RunPush handles the push CLI command for iterative/incremental updates
func RunPush(args []string) error {
	bundlePath := "."
	host := ""
	apiKey := ""
	bundleID := ""

	fs := flag.NewFlagSet("push", flag.ContinueOnError)
	fs.StringVar(&host, "host", "", "OKF Hub host URL (overrides OKF_HUB_HOST and ~/.okf/config.json)")
	fs.StringVar(&apiKey, "api-key", "", "OKF Hub API Key (overrides env and config)")
	fs.StringVar(&bundleID, "id", "", "Canonical Hub bundle ID (<org>/<bundle>)")
	positional, err := parseFlagsInterspersed(fs, args)
	if err != nil {
		return err
	}

	if len(positional) > 0 {
		bundlePath = positional[0]
	}

	host = config.GetHost(host)
	apiKey = config.GetAPIKey(apiKey)
	if apiKey == "" {
		return fmt.Errorf("API Key is required for pushing. Use --api-key, OKF_HUB_API_KEY, or run `okf auth login`")
	}

	if err := publish.PushBundleWithID(bundlePath, bundleID, host, apiKey); err != nil {
		return fmt.Errorf("error pushing bundle: %w", err)
	}
	return nil
}

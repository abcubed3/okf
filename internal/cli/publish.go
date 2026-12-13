package cli

import (
	"flag"
	"fmt"

	"github.com/abcubed3/okf/pkg/config"
	"github.com/abcubed3/okf/pkg/publish"
	"github.com/abcubed3/okf/pkg/pull"
)

// RunPublish handles the publish CLI command
func RunPublish(args []string) error {
	bundlePath := "."
	host := ""
	apiKey := ""
	bundleID := ""

	fs := flag.NewFlagSet("publish", flag.ContinueOnError)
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
		return fmt.Errorf("API Key is required for publishing. Use --api-key, OKF_HUB_API_KEY, or run `okf auth login`")
	}

	if err := publish.PublishBundleWithID(bundlePath, bundleID, host, apiKey); err != nil {
		return fmt.Errorf("error publishing bundle: %w", err)
	}
	return nil
}

// RunPull handles the pull CLI command
func RunPull(args []string) error {
	hubURI := ""
	host := ""
	apiKey := ""

	fs := flag.NewFlagSet("pull", flag.ContinueOnError)
	fs.StringVar(&host, "host", "", "OKF Hub host URL (overrides OKF_HUB_HOST and ~/.okf/config.json)")
	fs.StringVar(&apiKey, "api-key", "", "OKF Hub API Key (overrides env and config)")
	positional, err := parseFlagsInterspersed(fs, args)
	if err != nil {
		return err
	}

	if len(positional) > 0 {
		hubURI = positional[0]
	}

	if hubURI == "" {
		return fmt.Errorf("a hub:// URI is required. Example: okf pull hub://stripe/api")
	}

	host = config.GetHost(host)
	apiKey = config.GetAPIKey(apiKey)

	if err := pull.PullBundle(hubURI, host, apiKey); err != nil {
		return fmt.Errorf("error pulling bundle: %w", err)
	}
	return nil
}

package cli

import (
	"flag"
	"fmt"
	"strings"

	"github.com/abcubed3/okf/pkg/config"
	"github.com/abcubed3/okf/pkg/search"
)

// RunSearch handles the search CLI command
func RunSearch(args []string) error {
	query := ""
	tag := ""
	host := ""
	apiKey := ""

	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	fs.StringVar(&tag, "tag", "", "Filter search by tag")
	fs.StringVar(&host, "host", "", "OKF Hub host URL (overrides OKF_HUB_HOST and ~/.okf/config.json)")
	fs.StringVar(&apiKey, "api-key", "", "OKF Hub API Key")
	positional, err := parseFlagsInterspersed(fs, args)
	if err != nil {
		return err
	}

	if len(positional) > 0 {
		query = positional[0]
	}

	host = config.GetHost(host)
	apiKey = config.GetAPIKey(apiKey)

	results, err := search.SearchBundles(query, tag, host, apiKey)
	if err != nil {
		return fmt.Errorf("search failed: %w", err)
	}

	if len(results) == 0 {
		fmt.Println("No matching OKF knowledge bundles found.")
		return nil
	}

	fmt.Printf("🔍 Found %d matching OKF knowledge bundle(s):\n\n", len(results))
	for _, b := range results {
		privacy := "public"
		if b.IsPrivate {
			privacy = "private"
		}
		tagsStr := ""
		if len(b.Tags) > 0 {
			tagsStr = fmt.Sprintf(" [%s]", strings.Join(b.Tags, ", "))
		}
		fmt.Printf("📦 hub://%s (v%s) (%s)%s\n", b.ID, b.Version, privacy, tagsStr)
		fmt.Printf("   %s\n", b.Name)
		fmt.Printf("   %s\n\n", b.Description)
	}

	return nil
}

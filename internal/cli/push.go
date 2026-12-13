package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"path/filepath"
	"time"

	"github.com/abcubed3/okf/pkg/config"
	"github.com/abcubed3/okf/pkg/hubclient"
	"github.com/abcubed3/okf/pkg/parser"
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
	if _, err := hubclient.ValidateHubHostURL(host); err != nil {
		return err
	}

	apiKey = config.GetAPIKey(apiKey)
	if apiKey == "" {
		return fmt.Errorf("API Key is required for pushing. Use --api-key, OKF_HUB_API_KEY, or run `okf auth login`")
	}

	// Resolve bundle
	localPath, cleanup, err := parser.ResolvePath(bundlePath)
	if err != nil {
		return fmt.Errorf("failed to resolve bundle path: %w", err)
	}
	defer cleanup()

	absPath, err := filepath.Abs(localPath)
	if err != nil {
		return fmt.Errorf("failed to resolve absolute path: %w", err)
	}

	fmt.Printf("Pushing incremental OKF bundle at: %s to %s...\n", absPath, host)

	// Parse local bundle
	b, err := parser.ParseBundle(context.Background(), absPath)
	if err != nil {
		return fmt.Errorf("failed to parse bundle: %w", err)
	}

	canonicalID, err := publish.ResolveBundleID(b, bundleID)
	if err != nil {
		return err
	}

	// For an incremental push, we construct a patch payload
	// In a full implementation, we would diff against the remote bundle.
	// For this prototype, we send the parsed concepts to the /api/bundles/push endpoint as a patch.
	payload := publish.PublishPayload{
		Bundle: publish.BundlePayload{
			ID:          canonicalID,
			Name:        canonicalID,
			Description: "Incremental push for: " + canonicalID,
			Concepts:    make([]publish.PublishConcept, 0, len(b.Concepts)),
		},
	}

	for id, c := range b.Concepts {
		if c == nil || c.ParseError != "" {
			continue
		}
		payload.Bundle.Concepts = append(payload.Bundle.Concepts, publish.PublishConcept{
			ID:          id,
			Type:        c.Frontmatter.Type,
			Title:       c.Frontmatter.Title,
			Description: c.Frontmatter.Desc,
			Resource:    c.Frontmatter.Resource,
		})
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to serialize push payload: %w", err)
	}

	req, err := hubclient.NewRequest(context.Background(), http.MethodPost, host, "/api/bundles/push", apiKey, bytes.NewBuffer(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := hubclient.Do(nil, req, 30*time.Second)
	if err != nil {
		return fmt.Errorf("network error during push: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body := hubclient.ReadErrorBody(resp.Body)
		if body != "" {
			return fmt.Errorf("server returned error %d: %s", resp.StatusCode, body)
		}
		return fmt.Errorf("server returned error code: %d", resp.StatusCode)
	}

	fmt.Println("🚀 Successfully pushed incremental updates to the OKF Hub!")
	return nil
}

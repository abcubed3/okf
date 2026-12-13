// Package search queries an OKF Hub registry for bundles matching text and tag filters.
package search

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/abcubed3/okf/pkg/config"
	"github.com/abcubed3/okf/pkg/hubclient"
)

type BundleResult struct {
	ID          string   `json:"id"`
	URN         string   `json:"urn,omitempty"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Namespace   string   `json:"namespace"`
	IsPrivate   bool     `json:"is_private"`
	Version     string   `json:"version,omitempty"`
	Tags        []string `json:"tags,omitempty"`
}

// SearchBundles queries the OKF Hub for bundles matching query and optional tag filters.
func SearchBundles(query, tag, host, apiKey string) ([]BundleResult, error) {
	return SearchBundlesWithClient(query, tag, host, apiKey, &http.Client{Timeout: 10 * time.Second})
}

// SearchBundlesWithClient allows querying using a custom http.Client.
func SearchBundlesWithClient(query, tag, host, apiKey string, client *http.Client) ([]BundleResult, error) {
	host = config.GetHost(host)

	params := url.Values{}
	if query != "" {
		params.Set("q", query)
	}
	if tag != "" {
		params.Set("tag", tag)
	}

	pathAndQuery := fmt.Sprintf("/api/bundles?%s", params.Encode())
	req, err := hubclient.NewRequest(context.Background(), http.MethodGet, host, pathAndQuery, apiKey, nil)
	if err != nil {
		return nil, err
	}

	resp, err := hubclient.Do(client, req, 10*time.Second)
	if err != nil {
		return nil, fmt.Errorf("network error during search: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("hub returned status code: %d", resp.StatusCode)
	}

	bodyBytes, err := hubclient.ReadBounded(resp.Body, hubclient.MaxResponseBytes)
	if err != nil {
		return nil, fmt.Errorf("failed to read search response: %w", err)
	}

	var bundles []BundleResult
	if err := json.Unmarshal(bodyBytes, &bundles); err != nil {
		return nil, fmt.Errorf("failed to parse search response: %w", err)
	}

	return bundles, nil
}

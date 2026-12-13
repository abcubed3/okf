// Package publish uploads parsed OKF bundles and concept link graphs to an OKF Hub registry.
package publish

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/abcubed3/okf/pkg/assembly"
	"github.com/abcubed3/okf/pkg/bundle"
	"github.com/abcubed3/okf/pkg/hubclient"
	"github.com/abcubed3/okf/pkg/internal/links"
	"github.com/abcubed3/okf/pkg/parser"
)

// PublishPayload matches the protobuf structure for the wire format
type PublishPayload struct {
	Bundle BundlePayload `json:"bundle"`
}

type BundlePayload struct {
	ID          string           `json:"id"`
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Concepts    []PublishConcept `json:"concepts"`
	Links       []GraphEdge      `json:"links"`
}

type GraphEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type PublishConcept struct {
	ID          string `json:"id"`
	Type        string `json:"type"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Resource    string `json:"resource"`
}

// PublishBundle validates, packages, and pushes a bundle to the OKF Hub.
func PublishBundle(bundlePath, host, apiKey string) error {
	return PublishBundleWithID(bundlePath, "", host, apiKey)
}

// ResolveBundleID determines and validates the canonical <org>/<bundle> Hub ID
// from an explicit flag value or the root index.md frontmatter 'id' field.
func ResolveBundleID(b *bundle.Bundle, explicitID string) (string, error) {
	rawID := strings.TrimSpace(explicitID)
	if rawID == "" && b != nil {
		if idx, ok := b.IndexFiles["index.md"]; ok && idx != nil && idx.Frontmatter.Extra != nil {
			if idVal, ok := idx.Frontmatter.Extra["id"].(string); ok {
				rawID = strings.TrimSpace(idVal)
			}
		}
	}
	if rawID == "" {
		return "", fmt.Errorf("bundle ID is required in canonical <org>/<bundle> format: pass --id <org/bundle> or set 'id: <org/bundle>' in root index.md")
	}
	canonicalID, err := links.ParseBundleID(rawID)
	if err != nil {
		return "", fmt.Errorf("%w (pass --id <org/bundle> or set 'id: <org/bundle>' in root index.md)", err)
	}
	return canonicalID, nil
}

type uploadMode struct {
	endpoint          string
	includeLinks      bool
	useBundleMetadata bool
	descPrefix        string
	progressFormat    string
	networkErrVerb    string
	successMessage    string
}

var (
	publishUploadMode = uploadMode{
		endpoint:          "/api/bundles",
		includeLinks:      true,
		useBundleMetadata: true,
		descPrefix:        "Published OKF Bundle: ",
		progressFormat:    "Publishing OKF bundle at: %s to %s...\n",
		networkErrVerb:    "publish",
		successMessage:    "🎉 Successfully published bundle to the OKF Hub!",
	}
	pushUploadMode = uploadMode{
		endpoint:          "/api/bundles/push",
		includeLinks:      false,
		useBundleMetadata: false,
		descPrefix:        "Incremental push for: ",
		progressFormat:    "Pushing incremental OKF bundle at: %s to %s...\n",
		networkErrVerb:    "push",
		successMessage:    "🚀 Successfully pushed incremental updates to the OKF Hub!",
	}
)

// PublishBundleWithID validates, packages, and pushes a bundle to the OKF Hub using an explicit
// or root index.md-declared canonical <org>/<bundle> ID.
func PublishBundleWithID(bundlePath, bundleID, host, apiKey string) error {
	return uploadBundle(bundlePath, bundleID, host, apiKey, publishUploadMode)
}

// PushBundleWithID validates, packages, and pushes incremental concept updates for a bundle
// to the OKF Hub using an explicit or root index.md-declared canonical <org>/<bundle> ID.
func PushBundleWithID(bundlePath, bundleID, host, apiKey string) error {
	return uploadBundle(bundlePath, bundleID, host, apiKey, pushUploadMode)
}

func buildUploadPayload(b *bundle.Bundle, canonicalID string, mode uploadMode) PublishPayload {
	bundleName := canonicalID
	bundleDesc := mode.descPrefix + canonicalID
	if mode.useBundleMetadata {
		if title := strings.TrimSpace(b.Title); title != "" {
			bundleName = title
		}
		if desc := strings.TrimSpace(b.Description); desc != "" {
			bundleDesc = desc
		}
	}

	payload := PublishPayload{
		Bundle: BundlePayload{
			ID:          canonicalID,
			Name:        bundleName,
			Description: bundleDesc,
			Concepts:    make([]PublishConcept, 0, len(b.Concepts)),
		},
	}

	hasNilConcept := false
	for _, id := range slices.Sorted(maps.Keys(b.Concepts)) {
		c := b.Concepts[id]
		if c == nil {
			hasNilConcept = true
			continue
		}
		if c.ParseError != "" {
			continue
		}
		payload.Bundle.Concepts = append(payload.Bundle.Concepts, PublishConcept{
			ID:          id,
			Type:        c.Frontmatter.Type,
			Title:       c.Frontmatter.Title,
			Description: c.Frontmatter.Desc,
			Resource:    c.Frontmatter.Resource,
		})
	}

	if mode.includeLinks {
		payload.Bundle.Links = make([]GraphEdge, 0)
		graphBundle := b
		if hasNilConcept {
			filtered := *b
			filtered.Concepts = make(map[string]*bundle.Concept, len(b.Concepts))
			for id, c := range b.Concepts {
				if c != nil {
					filtered.Concepts[id] = c
				}
			}
			graphBundle = &filtered
		}
		graph := assembly.BuildGraph(graphBundle)
		for _, fromID := range slices.Sorted(maps.Keys(graph.Nodes)) {
			node := graph.Nodes[fromID]
			for _, toID := range node.OutLinks {
				payload.Bundle.Links = append(payload.Bundle.Links, GraphEdge{From: fromID, To: toID})
			}
		}
	}

	return payload
}

func uploadBundle(bundlePath, bundleID, host, apiKey string, mode uploadMode) error {
	if _, err := hubclient.ValidateHubHostURL(host); err != nil {
		return err
	}

	localPath, cleanup, err := parser.ResolvePath(bundlePath)
	if err != nil {
		return fmt.Errorf("failed to resolve bundle path: %w", err)
	}
	defer cleanup()

	absPath, err := filepath.Abs(localPath)
	if err != nil {
		return fmt.Errorf("failed to resolve absolute path: %w", err)
	}

	fmt.Printf(mode.progressFormat, absPath, host)

	// 1. Parse the bundle locally
	b, err := parser.ParseBundle(context.Background(), absPath)
	if err != nil {
		return fmt.Errorf("failed to parse bundle: %w", err)
	}

	canonicalID, err := ResolveBundleID(b, bundleID)
	if err != nil {
		return err
	}

	// 2. Map to PublishPayload (matches proto structure)
	payload := buildUploadPayload(b, canonicalID, mode)

	// 3. Serialize payload
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to serialize payload: %w", err)
	}

	// 4. Send HTTP POST with a 30-second timeout to prevent infinite hangs.
	req, err := hubclient.NewRequest(context.Background(), http.MethodPost, host, mode.endpoint, apiKey, bytes.NewBuffer(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := hubclient.Do(nil, req, 30*time.Second)
	if err != nil {
		return fmt.Errorf("network error during %s: %w", mode.networkErrVerb, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body := hubclient.ReadErrorBody(resp.Body)
		if body != "" {
			return fmt.Errorf("server returned error %d: %s", resp.StatusCode, body)
		}
		return fmt.Errorf("server returned error code: %d", resp.StatusCode)
	}

	fmt.Println(mode.successMessage)
	return nil
}

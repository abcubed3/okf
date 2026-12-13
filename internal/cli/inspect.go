package cli

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/abcubed3/okf/pkg/bundle"
	"github.com/abcubed3/okf/pkg/parser"
)

const staleWindow30Days = 30 * 24 * time.Hour

type inspectMode string

const (
	inspectModeSummary inspectMode = "summary"
	inspectModeFilter  inspectMode = "filter"
)

var (
	errUnknownFilter      = errors.New("unknown filter")
	errInvalidFilterValue = errors.New("invalid filter value")
)

// conceptFilter evaluates a single metadata predicate against a parsed OKF concept.
type conceptFilter interface {
	Name() string
	Description() string
	Match(c *bundle.Concept, asOf time.Time) bool
}

type filterDescriptor struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type inspectEnvelope struct {
	Mode       inspectMode        `json:"mode"`
	AsOf       string             `json:"as_of"`
	Summary    *inspectSummary    `json:"summary,omitzero"`
	Filters    []filterDescriptor `json:"filters,omitzero"`
	MatchCount *int               `json:"match_count,omitzero"`
	Concepts   []conceptMatch     `json:"concepts,omitzero"`
}

type inspectSummary struct {
	TotalConcepts     int               `json:"total_concepts"`
	Types             map[string]int    `json:"types"`
	Draft             int               `json:"draft"`
	Deprecated        int               `json:"deprecated"`
	Unverified        int               `json:"unverified"`
	ExtensionKeys     []string          `json:"extension_keys"`
	Superseded        int               `json:"superseded"`
	StaleWithin30Days int               `json:"stale_within_30_days"`
	Stale             int               `json:"stale"`
	UnableToParse     []parseErrorEntry `json:"unable_to_parse"`
}

type parseErrorEntry struct {
	ID    string `json:"id"`
	Path  string `json:"path"`
	Error string `json:"error"`
}

type conceptMatch struct {
	ID   string `json:"id"`
	Path string `json:"path"`
}

type inspectOptions struct {
	Filters []conceptFilter
	AsOf    time.Time
}

// --- Concrete filter implementations ---

type typeFilter struct {
	value string
}

func byType(value string) conceptFilter {
	return typeFilter{value: strings.TrimSpace(value)}
}

func (f typeFilter) Name() string        { return "type" }
func (f typeFilter) Description() string { return fmt.Sprintf("concept type equals %q", f.value) }
func (f typeFilter) Match(c *bundle.Concept, _ time.Time) bool {
	return c != nil && strings.TrimSpace(c.Frontmatter.Type) == f.value
}

type statusFilter struct {
	status bundle.ConceptLifecycleStatus
}

func byStatus(status bundle.ConceptLifecycleStatus) conceptFilter {
	return statusFilter{status: status}
}

func (f statusFilter) Name() string { return "status" }
func (f statusFilter) Description() string {
	return fmt.Sprintf("concept lifecycle status is %s", f.status)
}
func (f statusFilter) Match(c *bundle.Concept, _ time.Time) bool {
	return c != nil && effectiveConceptStatus(c) == f.status
}

type trustTierFilter struct {
	tier string
}

func byTrustTier(tier string) conceptFilter {
	return trustTierFilter{tier: tier}
}

func (f trustTierFilter) Name() string        { return "trust_tier" }
func (f trustTierFilter) Description() string { return fmt.Sprintf("trust tier is %s", f.tier) }
func (f trustTierFilter) Match(c *bundle.Concept, _ time.Time) bool {
	return c != nil && c.TrustTier() == f.tier
}

type extensionKeyFilter struct {
	key string
}

func byExtensionKey(key string) conceptFilter {
	return extensionKeyFilter{key: key}
}

func (f extensionKeyFilter) Name() string { return "extension_key" }
func (f extensionKeyFilter) Description() string {
	return fmt.Sprintf("concept has top-level extension key %q", f.key)
}
func (f extensionKeyFilter) Match(c *bundle.Concept, _ time.Time) bool {
	if c == nil || len(c.Frontmatter.Extra) == 0 {
		return false
	}
	_, ok := c.Frontmatter.Extra[f.key]
	return ok
}

type supersededFilter struct{}

func superseded() conceptFilter { return supersededFilter{} }

func (supersededFilter) Name() string        { return "superseded" }
func (supersededFilter) Description() string { return "concept declares superseded_by" }
func (supersededFilter) Match(c *bundle.Concept, _ time.Time) bool {
	return c != nil && strings.TrimSpace(c.Frontmatter.SupersededBy) != ""
}

type staleFilter struct{}

func stale() conceptFilter { return staleFilter{} }

func (staleFilter) Name() string        { return "stale" }
func (staleFilter) Description() string { return "concept is already stale as of as_of" }
func (staleFilter) Match(c *bundle.Concept, asOf time.Time) bool {
	return c != nil && c.IsStale(asOf)
}

type staleWithinFilter struct {
	name   string
	window time.Duration
}

func staleWithin30Days() conceptFilter {
	return staleWithinFilter{
		name:   "stale_within_30_days",
		window: staleWindow30Days,
	}
}

func (f staleWithinFilter) Name() string { return f.name }
func (f staleWithinFilter) Description() string {
	return "stale_after falls within [as_of, as_of + 30 days]"
}
func (f staleWithinFilter) Match(c *bundle.Concept, asOf time.Time) bool {
	return isStaleWithin(c, asOf, f.window)
}

// --- Helpers & evaluation ---

// effectiveConceptStatus returns the concept's lifecycle status per OKF spec,
// treating an omitted or empty status as "stable".
func effectiveConceptStatus(c *bundle.Concept) bundle.ConceptLifecycleStatus {
	raw := strings.ToLower(strings.TrimSpace(string(c.Frontmatter.Status)))
	if raw == "" {
		return bundle.ConceptLifecycleStable
	}
	return bundle.ConceptLifecycleStatus(raw)
}

// isStaleWithin reports whether c has a parseable stale_after timestamp within
// the inclusive window [asOf, asOf+window].
func isStaleWithin(c *bundle.Concept, asOf time.Time, window time.Duration) bool {
	if c == nil || strings.TrimSpace(c.Frontmatter.StaleAfter) == "" {
		return false
	}
	staleAt, ok := bundle.ParseOKFTimestamp(c.Frontmatter.StaleAfter)
	if !ok {
		return false
	}
	end := asOf.Add(window)
	return !staleAt.Before(asOf) && !staleAt.After(end)
}

func parseFilter(raw string) (conceptFilter, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: filter expression cannot be empty", errInvalidFilterValue)
	}

	name, value, hasValue := strings.Cut(trimmed, "=")
	name = strings.ToLower(strings.TrimSpace(name))
	value = strings.TrimSpace(value)

	switch name {
	case "type":
		if !hasValue || value == "" {
			return nil, fmt.Errorf("%w: filter %q requires a non-empty value (e.g. type=Metric)", errInvalidFilterValue, name)
		}
		return byType(value), nil

	case "status":
		if !hasValue || value == "" {
			return nil, fmt.Errorf("%w: filter %q requires one of stable, draft, deprecated", errInvalidFilterValue, name)
		}
		switch strings.ToLower(value) {
		case string(bundle.ConceptLifecycleStable):
			return byStatus(bundle.ConceptLifecycleStable), nil
		case string(bundle.ConceptLifecycleDraft):
			return byStatus(bundle.ConceptLifecycleDraft), nil
		case string(bundle.ConceptLifecycleDeprecated):
			return byStatus(bundle.ConceptLifecycleDeprecated), nil
		default:
			return nil, fmt.Errorf("%w: unsupported status %q (expected stable, draft, or deprecated)", errInvalidFilterValue, value)
		}

	case "trust_tier":
		if !hasValue || value == "" {
			return nil, fmt.Errorf("%w: filter %q requires one of unverified, machine-confirmed, human-reviewed", errInvalidFilterValue, name)
		}
		switch strings.ToLower(value) {
		case bundle.TrustTierUnverified:
			return byTrustTier(bundle.TrustTierUnverified), nil
		case bundle.TrustTierMachineConfirmed:
			return byTrustTier(bundle.TrustTierMachineConfirmed), nil
		case bundle.TrustTierHumanReviewed:
			return byTrustTier(bundle.TrustTierHumanReviewed), nil
		default:
			return nil, fmt.Errorf("%w: unsupported trust_tier %q (expected unverified, machine-confirmed, or human-reviewed)", errInvalidFilterValue, value)
		}

	case "extension_key":
		if !hasValue || value == "" {
			return nil, fmt.Errorf("%w: filter %q requires an x-* key (e.g. extension_key=x-team-owner)", errInvalidFilterValue, name)
		}
		if !isValidExtensionKey(value) {
			return nil, fmt.Errorf("%w: extension_key %q must start with \"x-\"", errInvalidFilterValue, value)
		}
		return byExtensionKey(value), nil

	case "stable":
		if hasValue {
			return nil, fmt.Errorf("%w: filter %q does not accept a value", errInvalidFilterValue, name)
		}
		return byStatus(bundle.ConceptLifecycleStable), nil

	case "draft":
		if hasValue {
			return nil, fmt.Errorf("%w: filter %q does not accept a value", errInvalidFilterValue, name)
		}
		return byStatus(bundle.ConceptLifecycleDraft), nil

	case "deprecated":
		if hasValue {
			return nil, fmt.Errorf("%w: filter %q does not accept a value", errInvalidFilterValue, name)
		}
		return byStatus(bundle.ConceptLifecycleDeprecated), nil

	case "unverified":
		if hasValue {
			return nil, fmt.Errorf("%w: filter %q does not accept a value", errInvalidFilterValue, name)
		}
		return byTrustTier(bundle.TrustTierUnverified), nil

	case "superseded":
		if hasValue {
			return nil, fmt.Errorf("%w: filter %q does not accept a value", errInvalidFilterValue, name)
		}
		return superseded(), nil

	case "stale":
		if hasValue {
			return nil, fmt.Errorf("%w: filter %q does not accept a value", errInvalidFilterValue, name)
		}
		return stale(), nil

	case "stale_within_30_days":
		if hasValue {
			return nil, fmt.Errorf("%w: filter %q does not accept a value", errInvalidFilterValue, name)
		}
		return staleWithin30Days(), nil

	default:
		return nil, fmt.Errorf("%w: %q", errUnknownFilter, name)
	}
}

func matchAllFilters(c *bundle.Concept, filters []conceptFilter, asOf time.Time) bool {
	for _, f := range filters {
		if !f.Match(c, asOf) {
			return false
		}
	}
	return true
}

func inspectBundle(b *bundle.Bundle, opts inspectOptions) inspectEnvelope {
	asOf := opts.AsOf
	if asOf.IsZero() {
		asOf = time.Now().UTC()
	} else {
		asOf = asOf.UTC()
	}

	env := inspectEnvelope{
		AsOf: asOf.Format(time.RFC3339),
	}

	if len(opts.Filters) > 0 {
		env.Mode = inspectModeFilter
		env.Filters = make([]filterDescriptor, 0, len(opts.Filters))
		for _, f := range opts.Filters {
			env.Filters = append(env.Filters, filterDescriptor{
				Name:        f.Name(),
				Description: f.Description(),
			})
		}

		matches := make([]conceptMatch, 0)
		if b != nil {
			for _, c := range b.Concepts {
				if c == nil || c.ParseError != "" {
					continue
				}
				if matchAllFilters(c, opts.Filters, asOf) {
					matches = append(matches, conceptMatch{
						ID:   c.ID,
						Path: filepath.ToSlash(c.Path),
					})
				}
			}
		}

		sort.Slice(matches, func(i, j int) bool {
			if matches[i].ID != matches[j].ID {
				return matches[i].ID < matches[j].ID
			}
			return matches[i].Path < matches[j].Path
		})

		count := len(matches)
		env.MatchCount = &count
		env.Concepts = matches
		return env
	}

	env.Mode = inspectModeSummary
	summary := &inspectSummary{
		Types:         make(map[string]int),
		ExtensionKeys: make([]string, 0),
		UnableToParse: make([]parseErrorEntry, 0),
	}

	extKeySet := make(map[string]struct{})

	if b != nil {
		for _, c := range b.Concepts {
			if c == nil {
				continue
			}
			if c.ParseError != "" {
				summary.UnableToParse = append(summary.UnableToParse, parseErrorEntry{
					ID:    c.ID,
					Path:  filepath.ToSlash(c.Path),
					Error: c.ParseError,
				})
				continue
			}

			summary.TotalConcepts++

			if typeKey := strings.TrimSpace(c.Frontmatter.Type); typeKey != "" {
				summary.Types[typeKey]++
			}

			switch effectiveConceptStatus(c) {
			case bundle.ConceptLifecycleDraft:
				summary.Draft++
			case bundle.ConceptLifecycleDeprecated:
				summary.Deprecated++
			}

			if c.TrustTier() == bundle.TrustTierUnverified {
				summary.Unverified++
			}

			for k := range c.Frontmatter.Extra {
				if isValidExtensionKey(k) {
					extKeySet[k] = struct{}{}
				}
			}

			if strings.TrimSpace(c.Frontmatter.SupersededBy) != "" {
				summary.Superseded++
			}

			if isStaleWithin(c, asOf, staleWindow30Days) {
				summary.StaleWithin30Days++
			}

			if c.IsStale(asOf) {
				summary.Stale++
			}
		}
	}

	for k := range extKeySet {
		summary.ExtensionKeys = append(summary.ExtensionKeys, k)
	}
	slices.Sort(summary.ExtensionKeys)

	sort.Slice(summary.UnableToParse, func(i, j int) bool {
		if summary.UnableToParse[i].ID != summary.UnableToParse[j].ID {
			return summary.UnableToParse[i].ID < summary.UnableToParse[j].ID
		}
		return summary.UnableToParse[i].Path < summary.UnableToParse[j].Path
	})

	env.Summary = summary
	return env
}

func marshalInspectEnvelope(env inspectEnvelope) ([]byte, error) {
	return json.Marshal(&env, json.Deterministic(true), jsontext.WithIndent("  "))
}

// filterFlagList collects repeatable --filter flag values.
type filterFlagList []string

func (f *filterFlagList) String() string {
	return strings.Join(*f, ",")
}

func (f *filterFlagList) Set(value string) error {
	*f = append(*f, value)
	return nil
}

func isValidExtensionKey(key string) bool {
	return strings.HasPrefix(key, "x-") && len(key) > 2
}

func partitionInspectArgs(args []string) ([]string, []string) {
	var flags []string
	var positional []string

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			if strings.Contains(arg, "=") {
				flags = append(flags, arg)
				continue
			}
			if arg == "-filter" || arg == "--filter" {
				flags = append(flags, arg)
				if i+1 < len(args) {
					i++
					flags = append(flags, args[i])
				}
				continue
			}
			flags = append(flags, arg)
			continue
		}
		positional = append(positional, arg)
	}
	return flags, positional
}

// RunInspect inspects an OKF bundle and prints summary metrics or filtered concept matches as JSON.
func RunInspect(args []string) error {
	bundlePath := "."
	var rawFilters filterFlagList

	flagArgs, positional := partitionInspectArgs(args)
	fs := flag.NewFlagSet("inspect", flag.ContinueOnError)
	fs.Var(&rawFilters, "filter", "Filter concepts (repeatable, combined with AND): type=<v>, status=<stable|draft|deprecated>, trust_tier=<unverified|machine-confirmed|human-reviewed>, extension_key=<x-...>, stable, draft, deprecated, unverified, superseded, stale, stale_within_30_days")
	if err := fs.Parse(flagArgs); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	positional = append(positional, fs.Args()...)
	if len(positional) > 1 {
		return fmt.Errorf("unexpected extra arguments: %s (expected at most one bundle path)", strings.Join(positional[1:], " "))
	}
	if len(positional) == 1 {
		bundlePath = positional[0]
	}

	filters := make([]conceptFilter, 0, len(rawFilters))
	for _, raw := range rawFilters {
		f, err := parseFilter(raw)
		if err != nil {
			return err
		}
		filters = append(filters, f)
	}

	localPath, cleanup, err := parser.ResolvePath(bundlePath)
	if err != nil {
		if !parser.IsGitURL(bundlePath) && errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("failed to parse bundle: %w", err)
		}
		return fmt.Errorf("failed to resolve bundle path: %w", err)
	}
	defer cleanup()

	absPath, err := filepath.Abs(localPath)
	if err != nil {
		return fmt.Errorf("failed to resolve absolute path: %w", err)
	}

	b, err := parser.ParseBundle(context.Background(), absPath)
	if err != nil {
		return fmt.Errorf("failed to parse bundle: %w", err)
	}

	env := inspectBundle(b, inspectOptions{
		Filters: filters,
		AsOf:    time.Now().UTC(),
	})

	out, err := marshalInspectEnvelope(env)
	if err != nil {
		return fmt.Errorf("failed to encode inspect output: %w", err)
	}

	fmt.Println(string(out))
	return nil
}

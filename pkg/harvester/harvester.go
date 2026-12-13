// Package harvester defines metadata harvesting abstractions and files generation utilities for OKF.
package harvester

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/abcubed3/okf/pkg/bundle"
	"github.com/abcubed3/okf/pkg/markdown"
	"golang.org/x/sync/errgroup"
)

// Harvester defines the contract for metadata extraction components.
type Harvester interface {
	// Harvest extracts metadata from a source and converts it into OKF Concepts.
	Harvest(ctx context.Context) ([]*bundle.Concept, error)
}

// WriteActionType classifies the filesystem action planned or performed for a concept file.
type WriteActionType string

const (
	// WriteActionCreate indicates a new concept file that does not yet exist on disk.
	WriteActionCreate WriteActionType = "create"
	// WriteActionSkip indicates an existing concept file preserved because Force is false.
	WriteActionSkip WriteActionType = "skip"
	// WriteActionOverwrite indicates an existing concept file replaced because Force is true.
	WriteActionOverwrite WriteActionType = "overwrite"
)

// WriteOptions configures overwrite protection and dry-run behavior when writing harvested concepts.
type WriteOptions struct {
	// DryRun previews planned create, skip, and overwrite actions without creating directories or writing files.
	DryRun bool
	// Force overwrites existing concept files instead of skipping them.
	Force bool
}

// WriteAction records the planned or executed action for a single concept file.
type WriteAction struct {
	ConceptID  string
	RelPath    string
	TargetPath string
	Action     WriteActionType
	// Verified is true when an existing target file contains verified: attestations in its frontmatter.
	Verified bool
}

// WriteSummary aggregates planned or executed actions across all harvested concepts.
type WriteSummary struct {
	DryRun              bool
	Actions             []WriteAction
	Created             int
	Skipped             int
	Overwritten         int
	VerifiedSkipped     int
	VerifiedOverwritten int
}

// WriteConcepts writes a slice of concept documents to the target base directory.
// It creates the parent directories if necessary, formats the frontmatter block, and writes each concept to disk concurrently.
func WriteConcepts(concepts []*bundle.Concept, outputDir string) error {
	_, err := WriteConceptsWithOptions(concepts, outputDir, WriteOptions{Force: true})
	return err
}

// WriteConceptsWithOptions writes or previews a slice of concept documents under outputDir according to opts.
// Path-containment checks run in both dry-run and normal modes. When opts.DryRun is true, no directories are
// created and no files are written. When opts.Force is false, existing files are skipped and reported in the
// returned WriteSummary along with whether they contain verified: frontmatter attestations.
func WriteConceptsWithOptions(concepts []*bundle.Concept, outputDir string, opts WriteOptions) (*WriteSummary, error) {
	absOutputDir, err := filepath.Abs(outputDir)
	if err != nil {
		return nil, fmt.Errorf("failed to get absolute path of output directory: %w", err)
	}

	actions := make([]WriteAction, len(concepts))
	var g errgroup.Group

	for i, c := range concepts {
		i, c := i, c // capture range variables
		g.Go(func() error {
			if c == nil {
				return fmt.Errorf("concept at index %d is nil", i)
			}

			// Output path is relative to the output directory using the concept's relative path (c.Path).
			targetPath := filepath.Join(absOutputDir, c.Path)
			if !strings.HasPrefix(targetPath, absOutputDir+string(os.PathSeparator)) {
				return fmt.Errorf("concept path %q escapes output directory", c.Path)
			}

			exists := false
			info, statErr := os.Stat(targetPath)
			if statErr == nil {
				if info.IsDir() {
					return fmt.Errorf("target path %q is a directory", targetPath)
				}
				exists = true
			} else if !errors.Is(statErr, os.ErrNotExist) {
				return fmt.Errorf("failed to inspect concept file %q: %w", targetPath, statErr)
			}

			action := WriteActionCreate
			verified := false
			if exists {
				verified = hasVerifiedAttestation(targetPath, c.Path)
				if opts.Force {
					action = WriteActionOverwrite
				} else {
					action = WriteActionSkip
				}
			}

			actions[i] = WriteAction{
				ConceptID:  c.ID,
				RelPath:    filepath.ToSlash(c.Path),
				TargetPath: targetPath,
				Action:     action,
				Verified:   verified,
			}

			if opts.DryRun || action == WriteActionSkip {
				return nil
			}

			// Create target parent directory if it doesn't exist
			parentDir := filepath.Dir(targetPath)
			if err := os.MkdirAll(parentDir, 0755); err != nil {
				return fmt.Errorf("failed to create directory %q: %w", parentDir, err)
			}

			// Ensure OKF v0.3 Trust Signal defaults for harvested concepts
			if c.Frontmatter.Generated == nil {
				at := time.Now().UTC().Format(time.RFC3339)
				if strings.TrimSpace(c.Frontmatter.Timestamp) != "" {
					at = c.Frontmatter.Timestamp
					c.Frontmatter.Timestamp = ""
				}
				c.Frontmatter.Generated = &bundle.ActorInfo{
					By: "okf-harvester/v0.3",
					At: at,
				}
			}
			if c.Frontmatter.Status == "" {
				c.Frontmatter.Status = bundle.ConceptLifecycleStable
			}

			// Format the concept file
			rendered, err := markdown.Render(c.Frontmatter, c.Body)
			if err != nil {
				return fmt.Errorf("failed to marshal frontmatter for concept %q: %w", c.ID, err)
			}

			// Write to disk
			if err := os.WriteFile(targetPath, []byte(rendered), 0644); err != nil {
				return fmt.Errorf("failed to write concept file %q: %w", targetPath, err)
			}

			return nil
		})
	}

	if err := g.Wait(); err != nil {
		return nil, err
	}

	sort.Slice(actions, func(i, j int) bool {
		if actions[i].RelPath != actions[j].RelPath {
			return actions[i].RelPath < actions[j].RelPath
		}
		return actions[i].ConceptID < actions[j].ConceptID
	})

	summary := &WriteSummary{
		DryRun:  opts.DryRun,
		Actions: actions,
	}
	for _, act := range actions {
		switch act.Action {
		case WriteActionCreate:
			summary.Created++
		case WriteActionSkip:
			summary.Skipped++
			if act.Verified {
				summary.VerifiedSkipped++
			}
		case WriteActionOverwrite:
			summary.Overwritten++
			if act.Verified {
				summary.VerifiedOverwritten++
			}
		}
	}

	return summary, nil
}

func hasVerifiedAttestation(targetPath, relPath string) bool {
	doc, err := markdown.ParseFile[bundle.Frontmatter](targetPath, relPath)
	if err != nil || doc == nil || !doc.HasFrontmatter {
		return false
	}
	for _, v := range doc.Frontmatter.Verified {
		if strings.TrimSpace(v.By) != "" || strings.TrimSpace(v.At) != "" {
			return true
		}
	}
	return false
}

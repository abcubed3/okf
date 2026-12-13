package sync

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/abcubed3/okf/pkg/bundle"
	"github.com/abcubed3/okf/pkg/markdown"
	"github.com/abcubed3/okf/pkg/parser"
	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/transport"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"
	gitssh "github.com/go-git/go-git/v5/plumbing/transport/ssh"
	"golang.org/x/crypto/ssh"
)

type GitConnector struct {
	state        *StateManager
	config       *GitConfig
	repo         *git.Repository
	clonePath    string
	tempCloneDir string
	auth         transport.AuthMethod
}

func NewGitConnector(state *StateManager) *GitConnector {
	return &GitConnector{
		state: state,
	}
}

func (c *GitConnector) Name() string {
	return "git"
}

// Close cleans up any temporary clone directory created by Initialize.
func (c *GitConnector) Close() error {
	if c.tempCloneDir == "" {
		return nil
	}
	dir := c.tempCloneDir
	c.tempCloneDir = ""
	if c.clonePath == dir {
		c.clonePath = ""
	}
	c.repo = nil
	return os.RemoveAll(dir)
}

func (c *GitConnector) Initialize(ctx context.Context, cfg *Config) error {
	if cfg.Connectors.Git == nil {
		return fmt.Errorf("git configuration missing")
	}
	c.config = cfg.Connectors.Git

	if c.config.Repo == "" {
		return fmt.Errorf("git configuration requires a non-empty 'repo' URL")
	}

	if _, err := resolveGitSubpathName(c.config.Path); err != nil {
		return fmt.Errorf("invalid git path configuration: %w", err)
	}

	// Clean up any previous temporary clone directory if re-initialized.
	if err := c.Close(); err != nil {
		return fmt.Errorf("failed to clean up previous git clone directory: %w", err)
	}

	// 1. Configure authentication
	if c.config.PrivateKeyPath != "" {
		sshAuth, err := gitssh.NewPublicKeysFromFile("git", c.config.PrivateKeyPath, "")
		if err != nil {
			return fmt.Errorf("failed to load private key file %s: %w", c.config.PrivateKeyPath, err)
		}

		if c.config.InsecureSkipVerify {
			// Only allowed when user has explicitly opted in via config.
			log.Printf("[git] WARNING: SSH host key verification is disabled (insecure_skip_verify=true). This is a security risk.")
			sshAuth.HostKeyCallback = ssh.InsecureIgnoreHostKey() //nolint:gosec
		} else {
			// Use the system's known_hosts file for host key verification.
			knownHostsPath := filepath.Join(os.Getenv("HOME"), ".ssh", "known_hosts")
			hostKeyCallback, err := gitssh.NewKnownHostsCallback(knownHostsPath)
			if err != nil {
				return fmt.Errorf("failed to load known_hosts from %s (use insecure_skip_verify: true to bypass): %w", knownHostsPath, err)
			}
			sshAuth.HostKeyCallback = hostKeyCallback
		}
		c.auth = sshAuth
	} else if c.config.Token != "" {
		c.auth = &githttp.BasicAuth{
			Username: "token",
			Password: c.config.Token,
		}
	}

	// 2. Create a private per-run temporary directory (0700) for cloning
	clonePath, err := os.MkdirTemp("", "okf-sync-git-*")
	if err != nil {
		return fmt.Errorf("failed to create temporary git clone directory: %w", err)
	}

	branchName := c.config.Branch
	if branchName == "" {
		branchName = "main"
	}
	refName := plumbing.NewBranchReferenceName(branchName)

	log.Printf("[git] Initializing connector: repo=%s, branch=%s, path=%s", c.config.Repo, branchName, clonePath)

	// 3. Clone into the isolated temporary directory
	repo, err := git.PlainClone(clonePath, false, &git.CloneOptions{
		URL:           c.config.Repo,
		ReferenceName: refName,
		SingleBranch:  true,
		Auth:          c.auth,
		Progress:      nil,
	})
	if err != nil {
		_ = os.RemoveAll(clonePath)
		return fmt.Errorf("failed to clone git repository: %w", err)
	}
	c.clonePath = clonePath
	c.tempCloneDir = clonePath
	c.repo = repo

	return nil
}

func (c *GitConnector) Push(ctx context.Context, concepts []*bundle.Concept) error {
	if c.config == nil || c.repo == nil {
		return nil
	}
	if strings.TrimSpace(c.clonePath) == "" {
		return fmt.Errorf("git clone path is not initialized")
	}

	log.Printf("[git] Preparing to push %d concepts...", len(concepts))

	// Validate configured output subpath against clone root
	subpath, err := resolveGitSubpathName(c.config.Path)
	if err != nil {
		return fmt.Errorf("invalid git path configuration: %w", err)
	}
	absClonePath, err := filepath.Abs(c.clonePath)
	if err != nil {
		return fmt.Errorf("failed to resolve git clone path: %w", err)
	}
	if _, err := resolveSafeGitPath(absClonePath, subpath, false, false); err != nil {
		return fmt.Errorf("invalid git subpath %q: %w", subpath, err)
	}

	w, err := c.repo.Worktree()
	if err != nil {
		return err
	}

	var stagedCount int
	for _, concept := range concepts {
		if concept == nil {
			continue
		}
		cleanConceptPath, err := validateGitRelativePath(concept.Path, "concept path")
		if err != nil {
			return fmt.Errorf("invalid concept path %q: %w", concept.Path, err)
		}
		relInRepo := filepath.Join(subpath, cleanConceptPath)
		targetPath, err := resolveSafeGitPath(absClonePath, relInRepo, true, true)
		if err != nil {
			return fmt.Errorf("unsafe concept target path %q: %w", concept.Path, err)
		}

		// Format concept frontmatter and body
		rendered, err := markdown.Render(concept.Frontmatter, concept.Body)
		if err != nil {
			log.Printf("failed to marshal YAML frontmatter for %s: %v", concept.ID, err)
			continue
		}

		// Write file to the cloned git directory
		if err := os.WriteFile(targetPath, []byte(rendered), 0644); err != nil {
			return fmt.Errorf("failed to write concept file to repository: %w", err)
		}

		gitRelPath, err := filepath.Rel(absClonePath, targetPath)
		if err != nil {
			return err
		}

		_, err = w.Add(filepath.ToSlash(gitRelPath))
		if err != nil {
			return fmt.Errorf("failed to stage file in git repo: %w", err)
		}
		stagedCount++
	}

	if stagedCount == 0 {
		return nil
	}

	// Commit
	commitMsg := fmt.Sprintf("okf sync: update %d concepts", stagedCount)
	_, err = w.Commit(commitMsg, &git.CommitOptions{
		Author: &object.Signature{
			Name:  "OKF Sync Engine",
			Email: "sync@okf.io",
			When:  time.Now(),
		},
	})
	if err != nil && err != git.ErrEmptyCommit {
		return fmt.Errorf("failed to commit: %w", err)
	}

	if err == git.ErrEmptyCommit {
		log.Printf("[git] No modifications. Skipping push.")
		return nil
	}

	// Push
	log.Printf("[git] Pushing changes to remote...")
	err = c.repo.PushContext(ctx, &git.PushOptions{
		RemoteName: "origin",
		Auth:       c.auth,
	})
	if err != nil && err != git.NoErrAlreadyUpToDate {
		return fmt.Errorf("failed to push to remote: %w", err)
	}

	log.Printf("[git] Push complete.")
	return nil
}

func (c *GitConnector) Pull(ctx context.Context) ([]*bundle.Concept, error) {
	if c.config == nil || c.repo == nil {
		return nil, nil
	}
	if strings.TrimSpace(c.clonePath) == "" {
		return nil, fmt.Errorf("git clone path is not initialized")
	}

	subpath, err := resolveGitSubpathName(c.config.Path)
	if err != nil {
		return nil, fmt.Errorf("invalid git path configuration: %w", err)
	}

	log.Printf("[git] Pulling latest changes from remote origin...")

	w, err := c.repo.Worktree()
	if err != nil {
		return nil, err
	}

	err = w.PullContext(ctx, &git.PullOptions{
		RemoteName: "origin",
		Auth:       c.auth,
	})
	if err != nil && err != git.NoErrAlreadyUpToDate {
		return nil, fmt.Errorf("failed to pull updates from git remote: %w", err)
	}

	pullDir, err := resolveSafeGitPath(c.clonePath, subpath, false, false)
	if err != nil {
		return nil, fmt.Errorf("invalid git pull path %q: %w", subpath, err)
	}

	// If the subfolder doesn't exist, return empty list
	if _, err := os.Lstat(pullDir); os.IsNotExist(err) {
		return nil, nil
	}

	// Parse all concepts in the pulled bundle subfolder
	b, err := parser.ParseBundle(ctx, pullDir)
	if err != nil {
		return nil, fmt.Errorf("failed to parse pulled bundle from %s: %w", pullDir, err)
	}

	var concepts []*bundle.Concept
	for _, concept := range b.Concepts {
		if concept.ParseError == "" {
			concepts = append(concepts, concept)
		}
	}

	log.Printf("[git] Successfully pulled %d concepts from git remote.", len(concepts))
	return concepts, nil
}

// resolveGitSubpathName returns the validated relative subpath within the cloned repository,
// defaulting an empty config path to "concepts".
func resolveGitSubpathName(configPath string) (string, error) {
	if configPath == "" {
		return "concepts", nil
	}
	return validateGitRelativePath(configPath, "git path")
}

// validateGitRelativePath validates that relPath is a clean, non-empty relative path
// that does not escape its base directory and does not reference ".git" metadata.
func validateGitRelativePath(relPath, label string) (string, error) {
	if strings.TrimSpace(relPath) == "" {
		return "", fmt.Errorf("%s cannot be empty", label)
	}
	if strings.ContainsRune(relPath, '\x00') {
		return "", fmt.Errorf("%s %q contains invalid null byte", label, relPath)
	}
	if filepath.VolumeName(relPath) != "" || filepath.IsAbs(relPath) || strings.HasPrefix(relPath, "/") || strings.HasPrefix(relPath, "\\") {
		return "", fmt.Errorf("%s %q must be a relative path within the repository", label, relPath)
	}

	cleaned := filepath.Clean(filepath.FromSlash(relPath))
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("%s %q escapes repository directory", label, relPath)
	}
	if hasGitMetadataSegment(cleaned) {
		return "", fmt.Errorf("%s %q cannot reference .git metadata", label, relPath)
	}

	return cleaned, nil
}

func hasGitMetadataSegment(relPath string) bool {
	for seg := range strings.SplitSeq(relPath, string(os.PathSeparator)) {
		if strings.EqualFold(seg, ".git") {
			return true
		}
	}
	return false
}

// resolveSafeGitPath verifies that relPath resolves strictly within cloneRoot without
// traversing symlinks or targeting .git metadata. Modeled on bundle.ensureSafeWriteTarget.
func resolveSafeGitPath(cloneRoot, relPath string, createParents, requireFile bool) (string, error) {
	cleanedRel, err := validateGitRelativePath(relPath, "repository path")
	if err != nil {
		return "", err
	}

	absRoot, err := filepath.Abs(cloneRoot)
	if err != nil {
		return "", fmt.Errorf("failed to resolve clone root %q: %w", cloneRoot, err)
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return "", fmt.Errorf("failed to resolve clone root symlinks %q: %w", absRoot, err)
	}

	targetPath := filepath.Join(absRoot, cleanedRel)
	rel, err := filepath.Rel(absRoot, targetPath)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("path %q escapes clone directory", relPath)
	}
	if hasGitMetadataSegment(rel) {
		return "", fmt.Errorf("path %q cannot reference .git metadata", relPath)
	}

	parentDir := filepath.Dir(targetPath)
	// Walk every existing ancestor strictly inside absRoot to reject symlink hops.
	for ancestor := parentDir; ancestor != absRoot && len(ancestor) > len(absRoot); {
		if linfo, lerr := os.Lstat(ancestor); lerr == nil {
			if linfo.Mode()&os.ModeSymlink != 0 {
				return "", fmt.Errorf("refusing to traverse symlink directory %q for %q", ancestor, relPath)
			}
			realAnc, evalErr := filepath.EvalSymlinks(ancestor)
			if evalErr != nil {
				return "", fmt.Errorf("failed to resolve directory %q for %q: %w", ancestor, relPath, evalErr)
			}
			ancRel, relErr := filepath.Rel(realRoot, realAnc)
			if relErr != nil || ancRel == ".." || strings.HasPrefix(ancRel, ".."+string(os.PathSeparator)) || hasGitMetadataSegment(ancRel) {
				return "", fmt.Errorf("directory for %q escapes clone directory via symlink", relPath)
			}
		} else if !os.IsNotExist(lerr) {
			return "", fmt.Errorf("failed to inspect directory %q for %q: %w", ancestor, relPath, lerr)
		}
		next := filepath.Dir(ancestor)
		if next == ancestor {
			break
		}
		ancestor = next
	}

	if createParents {
		if err := os.MkdirAll(parentDir, 0755); err != nil {
			return "", fmt.Errorf("failed to create directory in git repository %q: %w", parentDir, err)
		}
		realParent, err := filepath.EvalSymlinks(parentDir)
		if err != nil {
			return "", fmt.Errorf("failed to resolve directory for %q: %w", relPath, err)
		}
		parentRel, err := filepath.Rel(realRoot, realParent)
		if err != nil || parentRel == ".." || strings.HasPrefix(parentRel, ".."+string(os.PathSeparator)) || hasGitMetadataSegment(parentRel) {
			return "", fmt.Errorf("directory for %q escapes clone directory via symlink", relPath)
		}
	}

	if linfo, lerr := os.Lstat(targetPath); lerr == nil {
		if linfo.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("refusing to access symlink %q", relPath)
		}
		if requireFile && linfo.IsDir() {
			return "", fmt.Errorf("target path %q is a directory, not a file", relPath)
		}
		realTarget, evalErr := filepath.EvalSymlinks(targetPath)
		if evalErr != nil {
			return "", fmt.Errorf("failed to resolve target path %q: %w", relPath, evalErr)
		}
		targetRel, relErr := filepath.Rel(realRoot, realTarget)
		if relErr != nil || targetRel == "." || targetRel == ".." || strings.HasPrefix(targetRel, ".."+string(os.PathSeparator)) || hasGitMetadataSegment(targetRel) {
			return "", fmt.Errorf("target path %q escapes clone directory via symlink", relPath)
		}
	} else if !os.IsNotExist(lerr) {
		return "", fmt.Errorf("failed to inspect target path %q: %w", relPath, lerr)
	}

	return targetPath, nil
}

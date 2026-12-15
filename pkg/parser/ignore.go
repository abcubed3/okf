package parser

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/abcubed3/okf/pkg/internal/links"
	"github.com/go-git/go-git/v5/plumbing/format/gitignore"
)

// IgnoreMatcher evaluates bundle-relative paths against .gitignore, .okfignore,
// and custom glob patterns while enforcing symlink containment via links.BundleRoot.
type IgnoreMatcher struct {
	bundleRoot     *links.BundleRoot
	useGitignore   bool
	useOKFIgnore   bool
	gitPatterns    []gitignore.Pattern
	okfPatterns    []gitignore.Pattern
	customPatterns []gitignore.Pattern
	matcher        gitignore.Matcher
}

// NewIgnoreMatcher creates an IgnoreMatcher anchored at bundleRoot for opts and
// loads any root-level ignore files enabled in opts.
func NewIgnoreMatcher(bundleRoot *links.BundleRoot, opts ParseOptions) (*IgnoreMatcher, error) {
	m := &IgnoreMatcher{
		bundleRoot:   bundleRoot,
		useGitignore: opts.UseGitignore,
		useOKFIgnore: opts.UseOKFIgnore,
	}
	for _, raw := range opts.IgnorePatterns {
		if pat := parseIgnoreLine(raw, nil); pat != nil {
			m.customPatterns = append(m.customPatterns, pat)
		}
	}
	if err := m.LoadDir(""); err != nil {
		return nil, err
	}
	m.rebuild()
	return m, nil
}

// LoadDir reads .gitignore and .okfignore files (when enabled) from relDir inside
// the bundle root. relDir should be "" or "." for the bundle root, or a bundle-relative
// directory path such as "sub/dir".
func (m *IgnoreMatcher) LoadDir(relDir string) error {
	if m == nil || m.bundleRoot == nil {
		return nil
	}
	if !m.useGitignore && !m.useOKFIgnore {
		return nil
	}

	normDir := normalizeRelDir(relDir)
	var domain []string
	if normDir != "" {
		domain = strings.Split(normDir, "/")
	}

	changed := false
	if m.useGitignore {
		pats, err := m.readIgnoreFile(normDir, ".gitignore", domain)
		if err != nil {
			return err
		}
		if len(pats) > 0 {
			m.gitPatterns = append(m.gitPatterns, pats...)
			changed = true
		}
	}
	if m.useOKFIgnore {
		pats, err := m.readIgnoreFile(normDir, ".okfignore", domain)
		if err != nil {
			return err
		}
		if len(pats) > 0 {
			m.okfPatterns = append(m.okfPatterns, pats...)
			changed = true
		}
	}
	if changed {
		m.rebuild()
	}
	return nil
}

// Match reports whether the bundle-relative path (file or directory) is ignored.
func (m *IgnoreMatcher) Match(relPath string, isDir bool) bool {
	if m == nil || m.matcher == nil {
		return false
	}
	norm := normalizeRelDir(relPath)
	if norm == "" {
		return false
	}
	parts := strings.Split(norm, "/")
	return m.matcher.Match(parts, isDir)
}

func (m *IgnoreMatcher) rebuild() {
	total := len(m.gitPatterns) + len(m.okfPatterns) + len(m.customPatterns)
	if total == 0 {
		m.matcher = nil
		return
	}
	combined := make([]gitignore.Pattern, 0, total)
	combined = append(combined, m.gitPatterns...)
	combined = append(combined, m.okfPatterns...)
	combined = append(combined, m.customPatterns...)
	m.matcher = gitignore.NewMatcher(combined)
}

func (m *IgnoreMatcher) readIgnoreFile(normDir, filename string, domain []string) ([]gitignore.Pattern, error) {
	relFile := filename
	if normDir != "" {
		relFile = path.Join(normDir, filename)
	}
	data, err := m.bundleRoot.ReadFile(filepath.FromSlash(relFile))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, links.ErrPathEscapesRoot) {
			return nil, nil
		}
		return nil, err
	}

	var patterns []gitignore.Pattern
	for line := range strings.SplitSeq(string(data), "\n") {
		if pat := parseIgnoreLine(line, domain); pat != nil {
			patterns = append(patterns, pat)
		}
	}
	return patterns, nil
}

func parseIgnoreLine(line string, domain []string) gitignore.Pattern {
	line = strings.TrimSuffix(line, "\r")
	if strings.TrimSpace(line) == "" {
		return nil
	}
	if strings.HasPrefix(line, "#") {
		return nil
	}
	return gitignore.ParsePattern(line, domain)
}

func normalizeRelDir(rel string) string {
	slash := filepath.ToSlash(rel)
	slash = strings.TrimPrefix(slash, "./")
	slash = strings.Trim(slash, "/")
	if slash == "." {
		return ""
	}
	return slash
}

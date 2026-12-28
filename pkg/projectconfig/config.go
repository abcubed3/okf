// Package projectconfig loads repository-scoped okf.yaml configuration shared across OKF CLI commands.
package projectconfig

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/abcubed3/okf/pkg/parser"
	"go.yaml.in/yaml/v4"
)

// DefaultFileName is the standard repository-level OKF configuration filename.
const DefaultFileName = "okf.yaml"

// Config represents the shared project-level okf.yaml configuration.
type Config struct {
	// Path is the resolved filesystem path from which this config was loaded.
	// It is empty when no config file was found.
	Path string `yaml:"-"`

	Bundle     string         `yaml:"bundle,omitempty"`
	Ignore     IgnoreConfig   `yaml:"ignore,omitempty"`
	Lint       LintConfig     `yaml:"lint,omitempty"`
	Assemble   AssembleConfig `yaml:"assemble,omitempty"`
	Doc        DocConfig      `yaml:"doc,omitempty"`
	Connectors yaml.Node      `yaml:"connectors,omitempty"`
}

// IgnoreConfig configures bundle traversal ignore matching.
type IgnoreConfig struct {
	UseGitignore *bool    `yaml:"use_gitignore,omitempty"`
	UseOKFIgnore *bool    `yaml:"use_okfignore,omitempty"`
	Patterns     []string `yaml:"patterns,omitempty"`
}

// LintConfig configures defaults for `okf lint`.
type LintConfig struct {
	Strict *bool  `yaml:"strict,omitempty"`
	Host   string `yaml:"host,omitempty"`
}

// AssembleConfig configures defaults for `okf assemble`.
type AssembleConfig struct {
	Depth         *int   `yaml:"depth,omitempty"`
	MaxTokens     *int   `yaml:"max_tokens,omitempty"`
	MaxChars      *int   `yaml:"max_chars,omitempty"`
	TokenEncoding string `yaml:"token_encoding,omitempty"`
	Direction     string `yaml:"direction,omitempty"`
	Format        string `yaml:"format,omitempty"`
	Monitor       *bool  `yaml:"monitor,omitempty"`
}

// DocConfig configures defaults for `okf doc` and `okf doc serve`.
type DocConfig struct {
	Output  string `yaml:"output,omitempty"`
	Host    string `yaml:"host,omitempty"`
	Port    *int   `yaml:"port,omitempty"`
	NoOpen  *bool  `yaml:"no_open,omitempty"`
	NoWatch *bool  `yaml:"no_watch,omitempty"`
}

// Discover searches upward from startDir for an okf.yaml file, stopping at the
// repository root (the first directory containing a .git or .jj entry) or filesystem root.
// It returns an empty string and nil error when no okf.yaml is found.
func Discover(startDir string) (string, error) {
	if strings.TrimSpace(startDir) == "" {
		startDir = "."
	}

	absDir, err := filepath.Abs(startDir)
	if err != nil {
		return "", fmt.Errorf("failed to resolve search directory %q: %w", startDir, err)
	}

	if info, err := os.Stat(absDir); err == nil && !info.IsDir() {
		absDir = filepath.Dir(absDir)
	}

	dir := absDir
	for {
		candidate := filepath.Join(dir, DefaultFileName)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}

		// Stop searching once we have checked the repository root.
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return "", nil
		}
		if _, err := os.Stat(filepath.Join(dir, ".jj")); err == nil {
			return "", nil
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			return "", nil
		}
		dir = parent
	}
}

// LoadFile reads and parses a specific okf.yaml file path.
func LoadFile(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read config %s: %w", path, err)
	}

	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("failed to parse config %s: %w", path, err)
	}

	absPath, err := filepath.Abs(path)
	if err == nil {
		cfg.Path = absPath
	} else {
		cfg.Path = path
	}
	return &cfg, nil
}

// Load loads okf.yaml from explicitPath if non-empty, or searches upward from startDir
// up to the repository root. When explicitPath is empty and no okf.yaml is found,
// an empty Config and nil error are returned.
func Load(startDir, explicitPath string) (*Config, error) {
	if strings.TrimSpace(explicitPath) != "" {
		return LoadFile(explicitPath)
	}

	found, err := Discover(startDir)
	if err != nil {
		return nil, err
	}
	if found == "" {
		return &Config{}, nil
	}
	return LoadFile(found)
}

// LoadIfExists loads okf.yaml from path, returning an empty Config and nil error
// when the file does not exist. Syntax or type errors are still returned.
func LoadIfExists(path string) (*Config, error) {
	cfg, err := LoadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &Config{}, nil
		}
		return nil, err
	}
	return cfg, nil
}

// ParseOptions builds parser.ParseOptions from the project's ignore configuration,
// starting from parser.DefaultParseOptions().
func (c *Config) ParseOptions() parser.ParseOptions {
	opts := parser.DefaultParseOptions()
	if c == nil {
		return opts
	}
	if c.Ignore.UseGitignore != nil {
		opts.UseGitignore = *c.Ignore.UseGitignore
	}
	if c.Ignore.UseOKFIgnore != nil {
		opts.UseOKFIgnore = *c.Ignore.UseOKFIgnore
	}
	if len(c.Ignore.Patterns) > 0 {
		opts.IgnorePatterns = append([]string(nil), c.Ignore.Patterns...)
	}
	return opts
}

// ResolvePath resolves a relative path from okf.yaml against the directory containing
// the loaded config file. Absolute paths, remote URLs, or paths when c.Path is empty
// are returned unchanged.
func (c *Config) ResolvePath(p string) string {
	if c == nil || c.Path == "" || p == "" || filepath.IsAbs(p) || parser.IsGitURL(p) {
		return p
	}
	return filepath.Join(filepath.Dir(c.Path), p)
}

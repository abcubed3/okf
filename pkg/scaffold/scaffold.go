// Package scaffold generates starter OKF v0.3 knowledge bundles, sync configs,
// and repository ignore files from embedded templates.
package scaffold

import (
	"bytes"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"text/template"
	"time"
)

//go:embed templates
var templatesFS embed.FS

// Built-in starter template names.
const (
	TemplateMinimal   = "minimal"
	TemplateAnalytics = "analytics"
	TemplateService   = "service"

	defaultLicense = "Apache-2.0"
)

// Options configures bundle scaffolding behavior.
type Options struct {
	// Dir is the target directory to initialize. Defaults to ".".
	Dir string
	// Template selects a built-in starter template: minimal, analytics, or service.
	// Defaults to minimal.
	Template string
	// Title overrides the root index.md title.
	Title string
	// Description overrides the root index.md description.
	Description string
	// License overrides the root index.md license. Defaults to Apache-2.0.
	License string
	// WithConfig writes a commented okf.yaml alongside the bundle files.
	WithConfig bool
	// ConfigOnly writes only okf.yaml (and .gitignore if WithGitignore is set)
	// without generating bundle Markdown files.
	ConfigOnly bool
	// WithGitignore writes a .gitignore file excluding .okf/, .env, and docs/.
	WithGitignore bool
	// Force permits overwriting existing files.
	Force bool
	// Now optionally overrides the UTC clock used for generated timestamps and log.md dates.
	Now time.Time
}

// Result describes the files created by Init.
type Result struct {
	// Dir is the resolved target directory.
	Dir string
	// Files lists the relative slash-separated paths of written files in sorted order.
	Files []string
}

type templateData struct {
	Title       string
	Description string
	License     string
	Date        string
	GeneratedAt string
	StaleAfter  string
}

type plannedFile struct {
	relPath string
	content []byte
}

// ValidTemplates returns the list of supported built-in template names.
func ValidTemplates() []string {
	return []string{TemplateMinimal, TemplateAnalytics, TemplateService}
}

// IsValidTemplate reports whether name is a recognized built-in template.
func IsValidTemplate(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case TemplateMinimal, TemplateAnalytics, TemplateService:
		return true
	default:
		return false
	}
}

// Init scaffolds an OKF v0.3 bundle and/or configuration files according to opts.
// It checks for existing files before writing anything so that conflicts never
// leave behind partially written files unless opts.Force is true.
func Init(opts Options) (*Result, error) {
	dir := strings.TrimSpace(opts.Dir)
	if dir == "" {
		dir = "."
	}

	tmplName := strings.ToLower(strings.TrimSpace(opts.Template))
	if tmplName == "" {
		tmplName = TemplateMinimal
	}
	if !opts.ConfigOnly && !IsValidTemplate(tmplName) {
		return nil, fmt.Errorf("unknown template %q (valid templates: %s)", opts.Template, strings.Join(ValidTemplates(), ", "))
	}

	now := opts.Now
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	data := buildTemplateData(tmplName, opts, now)

	var planned []plannedFile

	if !opts.ConfigOnly {
		bundleFiles, err := renderTemplateDir(path.Join("templates", tmplName), data)
		if err != nil {
			return nil, err
		}
		planned = append(planned, bundleFiles...)
	}

	if opts.WithConfig || opts.ConfigOnly {
		content, err := renderTemplateFile("templates/common/okf.yaml.tmpl", data)
		if err != nil {
			return nil, err
		}
		planned = append(planned, plannedFile{
			relPath: "okf.yaml",
			content: content,
		})
	}

	if opts.WithGitignore {
		content, err := renderTemplateFile("templates/common/gitignore.tmpl", data)
		if err != nil {
			return nil, err
		}
		planned = append(planned, plannedFile{
			relPath: ".gitignore",
			content: content,
		})
	}

	sort.Slice(planned, func(i, j int) bool {
		return planned[i].relPath < planned[j].relPath
	})

	// Check if dir exists and is not a directory.
	if info, err := os.Stat(dir); err == nil {
		if !info.IsDir() {
			return nil, fmt.Errorf("target path %q exists and is not a directory", dir)
		}
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("failed to inspect target directory %q: %w", dir, err)
	}

	// Pre-flight overwrite check so we never modify files on conflict.
	if !opts.Force {
		var existing []string
		for _, pf := range planned {
			dest := filepath.Join(dir, filepath.FromSlash(pf.relPath))
			if _, err := os.Stat(dest); err == nil {
				existing = append(existing, pf.relPath)
			} else if !os.IsNotExist(err) {
				return nil, fmt.Errorf("failed to check existing file %q: %w", dest, err)
			}
		}
		if len(existing) > 0 {
			return nil, fmt.Errorf("refusing to overwrite existing file(s) in %s: %s (pass --force to overwrite)", dir, strings.Join(existing, ", "))
		}
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("failed to create directory %q: %w", dir, err)
	}

	written := make([]string, 0, len(planned))
	for _, pf := range planned {
		dest := filepath.Join(dir, filepath.FromSlash(pf.relPath))
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return nil, fmt.Errorf("failed to create parent directory for %q: %w", pf.relPath, err)
		}
		if err := os.WriteFile(dest, pf.content, 0o644); err != nil {
			return nil, fmt.Errorf("failed to write %q: %w", dest, err)
		}
		written = append(written, pf.relPath)
	}

	return &Result{
		Dir:   dir,
		Files: written,
	}, nil
}

func buildTemplateData(tmplName string, opts Options, now time.Time) templateData {
	defaultTitle, defaultDesc := templateDefaults(tmplName)

	title := strings.TrimSpace(opts.Title)
	if title == "" {
		title = defaultTitle
	}
	desc := strings.TrimSpace(opts.Description)
	if desc == "" {
		desc = defaultDesc
	}
	license := strings.TrimSpace(opts.License)
	if license == "" {
		license = defaultLicense
	}

	return templateData{
		Title:       title,
		Description: desc,
		License:     license,
		Date:        now.Format("2006-01-02"),
		GeneratedAt: now.Format(time.RFC3339),
		StaleAfter:  now.AddDate(1, 0, 0).Format(time.RFC3339),
	}
}

func templateDefaults(tmplName string) (title, description string) {
	switch tmplName {
	case TemplateAnalytics:
		return "Analytics Knowledge Bundle", "OKF v0.3 analytics knowledge bundle documenting warehouse tables and business metrics."
	case TemplateService:
		return "Service Knowledge Bundle", "OKF v0.3 service knowledge bundle documenting APIs and operational runbooks."
	default:
		return "OKF Knowledge Bundle", "OKF v0.3 knowledge bundle for structured, version-controlled context."
	}
}

func renderTemplateDir(root string, data templateData) ([]plannedFile, error) {
	var files []plannedFile
	err := fs.WalkDir(templatesFS, root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		rel := strings.TrimPrefix(p, root+"/")
		rel = strings.TrimSuffix(rel, ".tmpl")

		rendered, err := renderTemplateFile(p, data)
		if err != nil {
			return err
		}
		files = append(files, plannedFile{
			relPath: rel,
			content: rendered,
		})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to render template %q: %w", root, err)
	}
	return files, nil
}

var templateFuncs = template.FuncMap{
	"yamlQuote": strconv.Quote,
}

func renderTemplateFile(embedPath string, data templateData) ([]byte, error) {
	raw, err := templatesFS.ReadFile(embedPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read embedded template %q: %w", embedPath, err)
	}
	tmpl, err := template.New(path.Base(embedPath)).Funcs(templateFuncs).Parse(string(raw))
	if err != nil {
		return nil, fmt.Errorf("failed to parse template %q: %w", embedPath, err)
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return nil, fmt.Errorf("failed to execute template %q: %w", embedPath, err)
	}
	return buf.Bytes(), nil
}

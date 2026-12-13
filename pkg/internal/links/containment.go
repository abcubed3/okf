package links

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ErrPathEscapesRoot is returned when a bundle-relative path or symlink resolves outside the bundle root.
var ErrPathEscapesRoot = errors.New("path escapes bundle root")

// BundleRoot enforces lexical and symlink containment for read operations under a bundle directory.
// It resolves symlinked bundle root directories once (for example /var -> /private/var on macOS)
// and holds an os.Root capability handle to mitigate TOCTOU symlink-swap races between validation and open.
type BundleRoot struct {
	absRoot  string
	realRoot string
	root     *os.Root
}

// OpenBundleRoot resolves bundleRoot and opens an os.Root handle anchored at the resolved directory.
func OpenBundleRoot(bundleRoot string) (*BundleRoot, error) {
	absRoot, err := filepath.Abs(bundleRoot)
	if err != nil {
		return nil, fmt.Errorf("resolve bundle root: %w", err)
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return nil, fmt.Errorf("resolve bundle root: %w", err)
	}
	root, err := os.OpenRoot(realRoot)
	if err != nil {
		return nil, fmt.Errorf("open bundle root: %w", err)
	}
	return &BundleRoot{
		absRoot:  absRoot,
		realRoot: realRoot,
		root:     root,
	}, nil
}

// Close closes the underlying os.Root handle.
func (r *BundleRoot) Close() error {
	if r == nil || r.root == nil {
		return nil
	}
	return r.root.Close()
}

// RealRoot returns the symlink-resolved absolute path of the bundle root directory.
func (r *BundleRoot) RealRoot() string {
	if r == nil {
		return ""
	}
	return r.realRoot
}

// ResolveContainedRelPath validates that relPath stays within the bundle root both lexically
// and after resolving symlinks, returning the symlink-resolved path relative to the resolved root.
// Error messages report only the bundle-relative path and never expose resolved host paths outside the bundle.
func (r *BundleRoot) ResolveContainedRelPath(relPath string) (string, error) {
	if r == nil || r.root == nil {
		return "", errors.New("bundle root is not open")
	}

	displayRel := filepath.ToSlash(filepath.Clean(relPath))
	if strings.TrimSpace(relPath) == "" {
		return "", fmt.Errorf("path %q: %w", displayRel, ErrPathEscapesRoot)
	}

	cleanOS := filepath.FromSlash(filepath.ToSlash(relPath))
	if filepath.IsAbs(cleanOS) || filepath.VolumeName(cleanOS) != "" {
		return "", fmt.Errorf("path %q: %w", displayRel, ErrPathEscapesRoot)
	}

	fullTarget := filepath.Join(r.absRoot, cleanOS)
	lexRel, err := filepath.Rel(r.absRoot, fullTarget)
	if err != nil || lexRel == ".." || strings.HasPrefix(lexRel, ".."+string(os.PathSeparator)) || filepath.IsAbs(lexRel) {
		return "", fmt.Errorf("path %q: %w", displayRel, ErrPathEscapesRoot)
	}

	realTarget, err := filepath.EvalSymlinks(fullTarget)
	if err != nil {
		return "", sanitizePathError("open", displayRel, err)
	}

	realRel, err := filepath.Rel(r.realRoot, realTarget)
	if err != nil || realRel == ".." || strings.HasPrefix(realRel, ".."+string(os.PathSeparator)) || filepath.IsAbs(realRel) {
		return "", fmt.Errorf("symlink %q: %w", displayRel, ErrPathEscapesRoot)
	}

	return realRel, nil
}

// Open validates symlink containment for relPath and opens the resolved target via os.Root.
func (r *BundleRoot) Open(relPath string) (*os.File, error) {
	realRel, err := r.ResolveContainedRelPath(relPath)
	if err != nil {
		return nil, err
	}

	f, err := r.root.Open(realRel)
	if err != nil {
		displayRel := filepath.ToSlash(filepath.Clean(relPath))
		return nil, sanitizePathError("open", displayRel, err)
	}
	return f, nil
}

// ReadFile validates symlink containment for relPath and reads the file via os.Root.
func (r *BundleRoot) ReadFile(relPath string) ([]byte, error) {
	f, err := r.Open(relPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(f)
	if err != nil {
		displayRel := filepath.ToSlash(filepath.Clean(relPath))
		return nil, sanitizePathError("read", displayRel, err)
	}
	return data, nil
}

// ReadContainedFile opens bundleRoot, validates symlink containment for relPath, and reads the file.
func ReadContainedFile(bundleRoot, relPath string) ([]byte, error) {
	root, err := OpenBundleRoot(bundleRoot)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()

	return root.ReadFile(relPath)
}

func sanitizePathError(op, displayRel string, err error) error {
	if pathErr, ok := errors.AsType[*os.PathError](err); ok {
		if strings.Contains(pathErr.Err.Error(), "escapes from parent") {
			return fmt.Errorf("symlink %q: %w", displayRel, ErrPathEscapesRoot)
		}
		return fmt.Errorf("%s %q: %w", op, displayRel, pathErr.Err)
	}
	if linkErr, ok := errors.AsType[*os.LinkError](err); ok {
		return fmt.Errorf("%s %q: %w", op, displayRel, linkErr.Err)
	}
	if strings.Contains(err.Error(), "escapes from parent") {
		return fmt.Errorf("symlink %q: %w", displayRel, ErrPathEscapesRoot)
	}
	return fmt.Errorf("%s %q: %w", op, displayRel, err)
}

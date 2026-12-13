package cli

import (
	"errors"
	"flag"
	"io"
	"reflect"
	"strings"
	"testing"
)

func newTestFlagSet() (*flag.FlagSet, *bool, *string, *int, *filterFlagList) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	strict := fs.Bool("strict", false, "strict mode")
	bundle := fs.String("bundle", ".", "bundle path")
	depth := fs.Int("depth", 2, "traversal depth")
	var filters filterFlagList
	fs.Var(&filters, "filter", "repeatable filter")
	return fs, strict, bundle, depth, &filters
}

func TestParseFlagsInterspersed_PostPositionalBoolAndValueFlags(t *testing.T) {
	tests := []struct {
		name        string
		args        []string
		wantPos     []string
		wantStrict  bool
		wantBundle  string
		wantDepth   int
		wantFilters []string
	}{
		{
			name:       "pre-positional flags unchanged",
			args:       []string{"--strict", "--bundle", "/tmp/b", "--depth", "4", "pos1"},
			wantPos:    []string{"pos1"},
			wantStrict: true,
			wantBundle: "/tmp/b",
			wantDepth:  4,
		},
		{
			name:       "post-positional bool flag",
			args:       []string{"./bundle", "--strict"},
			wantPos:    []string{"./bundle"},
			wantStrict: true,
			wantBundle: ".",
			wantDepth:  2,
		},
		{
			name:       "single-dash long flags after positional",
			args:       []string{"./bundle", "-strict", "-depth", "5"},
			wantPos:    []string{"./bundle"},
			wantStrict: true,
			wantBundle: ".",
			wantDepth:  5,
		},
		{
			name:       "post-positional value flag separated and equals syntax",
			args:       []string{"concept-id", "--bundle", "/data/kb", "--depth=3", "--strict=true"},
			wantPos:    []string{"concept-id"},
			wantStrict: true,
			wantBundle: "/data/kb",
			wantDepth:  3,
		},
		{
			name:       "interspersed flags between multiple positional args",
			args:       []string{"src", "--bundle=/out", "dst", "--strict", "--depth", "1"},
			wantPos:    []string{"src", "dst"},
			wantStrict: true,
			wantBundle: "/out",
			wantDepth:  1,
		},
		{
			name:        "repeatable custom value flag after positional",
			args:        []string{"/kb", "--filter", "type=Metric", "--filter=draft"},
			wantPos:     []string{"/kb"},
			wantStrict:  false,
			wantBundle:  ".",
			wantDepth:   2,
			wantFilters: []string{"type=Metric", "draft"},
		},
		{
			name:       "double-dash terminator treats following tokens as positional",
			args:       []string{"pos1", "--strict", "--", "--bundle", "not-a-flag", "--bogus"},
			wantPos:    []string{"pos1", "--bundle", "not-a-flag", "--bogus"},
			wantStrict: true,
			wantBundle: ".",
			wantDepth:  2,
		},
		{
			name:       "standalone single dash treated as positional",
			args:       []string{"-", "--strict", "other"},
			wantPos:    []string{"-", "other"},
			wantStrict: true,
			wantBundle: ".",
			wantDepth:  2,
		},
		{
			name:       "bool flag with equals false after positional",
			args:       []string{"pos1", "--strict=false"},
			wantPos:    []string{"pos1"},
			wantStrict: false,
			wantBundle: ".",
			wantDepth:  2,
		},
		{
			name:       "value flag consuming dash-prefixed value",
			args:       []string{"pos1", "--bundle", "-weird-dir"},
			wantPos:    []string{"pos1"},
			wantStrict: false,
			wantBundle: "-weird-dir",
			wantDepth:  2,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fs, strict, bundle, depth, filters := newTestFlagSet()
			pos, err := parseFlagsInterspersed(fs, tc.args)
			if err != nil {
				t.Fatalf("parseFlagsInterspersed(%v) unexpected error: %v", tc.args, err)
			}
			if !reflect.DeepEqual(pos, tc.wantPos) {
				t.Errorf("positional = %v, want %v", pos, tc.wantPos)
			}
			if *strict != tc.wantStrict {
				t.Errorf("strict = %v, want %v", *strict, tc.wantStrict)
			}
			if *bundle != tc.wantBundle {
				t.Errorf("bundle = %q, want %q", *bundle, tc.wantBundle)
			}
			if *depth != tc.wantDepth {
				t.Errorf("depth = %d, want %d", *depth, tc.wantDepth)
			}
			if len(tc.wantFilters) > 0 && !reflect.DeepEqual([]string(*filters), tc.wantFilters) {
				t.Errorf("filters = %v, want %v", *filters, tc.wantFilters)
			}
		})
	}
}

func TestParseFlagsInterspersed_Errors(t *testing.T) {
	t.Run("unknown trailing flag", func(t *testing.T) {
		fs, _, _, _, _ := newTestFlagSet()
		_, err := parseFlagsInterspersed(fs, []string{"./bundle", "--bogus-flag"})
		if err == nil {
			t.Fatal("expected error for unknown trailing flag, got nil")
		}
		if !strings.Contains(err.Error(), "flag provided but not defined") {
			t.Errorf("expected undefined flag error, got %v", err)
		}
	})

	t.Run("unknown trailing flag with equals", func(t *testing.T) {
		fs, _, _, _, _ := newTestFlagSet()
		_, err := parseFlagsInterspersed(fs, []string{"./bundle", "--bogus-flag=123"})
		if err == nil {
			t.Fatal("expected error for unknown trailing flag with equals, got nil")
		}
		if !strings.Contains(err.Error(), "flag provided but not defined") {
			t.Errorf("expected undefined flag error, got %v", err)
		}
	})

	t.Run("trailing value flag missing argument", func(t *testing.T) {
		fs, _, _, _, _ := newTestFlagSet()
		_, err := parseFlagsInterspersed(fs, []string{"./bundle", "--bundle"})
		if err == nil {
			t.Fatal("expected error for value flag missing argument, got nil")
		}
		if !strings.Contains(err.Error(), "flag needs an argument") {
			t.Errorf("expected missing argument error, got %v", err)
		}
	})

	t.Run("help flag after positional returns flag.ErrHelp", func(t *testing.T) {
		fs, _, _, _, _ := newTestFlagSet()
		_, err := parseFlagsInterspersed(fs, []string{"./bundle", "--help"})
		if !errors.Is(err, flag.ErrHelp) {
			t.Errorf("expected flag.ErrHelp, got %v", err)
		}
	})
}

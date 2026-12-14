package cli_test

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/abcubed3/okf/internal/cli"
)

func TestRunDoc_StaticGenerationNoLiveReload(t *testing.T) {
	samplePath := filepath.Join("..", "..", "testdata", "bundles", "sample")
	if _, err := os.Stat(samplePath); os.IsNotExist(err) {
		t.Skipf("sample bundle %q not found", samplePath)
	}

	outDir := t.TempDir()
	if err := cli.RunDoc([]string{"--bundle", samplePath, "--output", outDir}); err != nil {
		t.Fatalf("RunDoc static generation failed: %v", err)
	}

	vizBytes, err := os.ReadFile(filepath.Join(outDir, "viz.html"))
	if err != nil {
		t.Fatalf("failed to read generated viz.html: %v", err)
	}
	if strings.Contains(string(vizBytes), "/_okf/events") {
		t.Errorf("static okf doc output must not contain live-reload script")
	}

	if _, err := os.Stat(filepath.Join(outDir, "concepts", "tables", "users.json")); err != nil {
		t.Fatalf("expected concepts/tables/users.json to exist: %v", err)
	}
}

func TestRunDoc_HelpAndFlagValidation(t *testing.T) {
	if err := cli.RunDoc([]string{"help"}); err != nil {
		t.Errorf("RunDoc(help) returned unexpected error: %v", err)
	}
	if err := cli.RunDoc([]string{"--help"}); err != nil {
		t.Errorf("RunDoc(--help) returned unexpected error: %v", err)
	}
	if err := cli.RunDoc([]string{"serve", "--help"}); err != nil {
		t.Errorf("RunDoc(serve --help) returned unexpected error: %v", err)
	}

	if err := cli.RunDoc([]string{"serve", "--port", "99999"}); err == nil {
		t.Errorf("expected error for invalid port 99999, got nil")
	}
	if err := cli.RunDoc([]string{"--serve", "--port", "-1"}); err == nil {
		t.Errorf("expected error for invalid port -1, got nil")
	}
	if err := cli.RunDoc([]string{"serve", "--unknown-flag"}); err == nil {
		t.Errorf("expected error for unknown flag on doc serve, got nil")
	}
}

func TestRunDoc_PositionalAndInterspersedFlags(t *testing.T) {
	samplePath := filepath.Join("..", "..", "testdata", "bundles", "sample")
	if _, err := os.Stat(samplePath); os.IsNotExist(err) {
		t.Skipf("sample bundle %q not found", samplePath)
	}

	cases := []struct {
		name string
		args func(outDir string) []string
	}{
		{
			name: "positional before output flag",
			args: func(outDir string) []string {
				return []string{samplePath, "--output", outDir}
			},
		},
		{
			name: "output flag before positional",
			args: func(outDir string) []string {
				return []string{"--output", outDir, samplePath}
			},
		},
		{
			name: "double dash before single positional",
			args: func(outDir string) []string {
				return []string{"--output", outDir, "--", samplePath}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			outDir := t.TempDir()
			if err := cli.RunDoc(tc.args(outDir)); err != nil {
				t.Fatalf("RunDoc(%v) failed: %v", tc.args(outDir), err)
			}

			if _, err := os.Stat(filepath.Join(outDir, "viz.html")); err != nil {
				t.Fatalf("expected viz.html to exist in %s: %v", outDir, err)
			}
			if _, err := os.Stat(filepath.Join(outDir, "concepts", "tables", "users.json")); err != nil {
				t.Fatalf("expected concepts/tables/users.json to exist in %s: %v", outDir, err)
			}
		})
	}
}

func TestRunDoc_PositionalValidationErrorsAndHelp(t *testing.T) {
	t.Run("help after positional", func(t *testing.T) {
		if err := cli.RunDoc([]string{"./some-bundle", "--help"}); err != nil {
			t.Errorf("RunDoc(positional --help) returned unexpected error: %v", err)
		}
		if err := cli.RunDoc([]string{"serve", "./some-bundle", "--help"}); err != nil {
			t.Errorf("RunDoc(serve positional --help) returned unexpected error: %v", err)
		}
	})

	errCases := []struct {
		name       string
		args       []string
		wantSubstr string
	}{
		{
			name:       "doc bundle flag and positional conflict",
			args:       []string{"--bundle", "./a", "./b"},
			wantSubstr: "cannot specify both --bundle and positional bundle path",
		},
		{
			name:       "doc positional and trailing bundle flag conflict",
			args:       []string{"./a", "--bundle", "./b"},
			wantSubstr: "cannot specify both --bundle and positional bundle path",
		},
		{
			name:       "doc extra positional arguments",
			args:       []string{"./a", "./b"},
			wantSubstr: "unexpected extra arguments",
		},
		{
			name:       "doc double dash extra positional arguments",
			args:       []string{"--", "./a", "./b"},
			wantSubstr: "unexpected extra arguments",
		},
		{
			name:       "doc double dash treats trailing flags as positional",
			args:       []string{"--", "--output", "./out"},
			wantSubstr: "unexpected extra arguments",
		},
		{
			name:       "doc serve bundle flag and positional conflict",
			args:       []string{"serve", "--bundle", "./a", "./b"},
			wantSubstr: "cannot specify both --bundle and positional bundle path",
		},
		{
			name:       "doc serve extra positional arguments",
			args:       []string{"serve", "./a", "./b"},
			wantSubstr: "unexpected extra arguments",
		},
		{
			name:       "doc serve double dash extra positional arguments",
			args:       []string{"serve", "--", "./a", "./b"},
			wantSubstr: "unexpected extra arguments",
		},
		{
			name:       "doc serve positional with trailing invalid port",
			args:       []string{"serve", "./a", "--port", "99999"},
			wantSubstr: "invalid port 99999",
		},
		{
			name:       "doc serve positional with trailing unknown flag",
			args:       []string{"serve", "./a", "--unknown-flag"},
			wantSubstr: "flag provided but not defined",
		},
		{
			name:       "doc positional with trailing serve and invalid port",
			args:       []string{"./a", "--serve", "--port", "-1"},
			wantSubstr: "invalid port -1",
		},
		{
			name:       "doc serve positional non-existent bundle resolves positional path",
			args:       []string{"serve", "/nonexistent/okf/bundle/path", "--no-open", "--no-watch"},
			wantSubstr: "failed to resolve bundle path",
		},
	}

	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			err := cli.RunDoc(tc.args)
			if err == nil {
				t.Fatalf("RunDoc(%v) expected error containing %q, got nil", tc.args, tc.wantSubstr)
			}
			if !strings.Contains(err.Error(), tc.wantSubstr) {
				t.Errorf("RunDoc(%v) error = %q, want substring %q", tc.args, err.Error(), tc.wantSubstr)
			}
		})
	}
}

func TestDocServe_CLIEndToEndAndSIGINT(t *testing.T) {
	samplePath := filepath.Join("..", "..", "testdata", "bundles", "sample")
	if _, err := os.Stat(samplePath); os.IsNotExist(err) {
		t.Skipf("sample bundle %q not found", samplePath)
	}

	binPath := filepath.Join(t.TempDir(), "okf-test")
	buildCmd := exec.Command("go", "build", "-o", binPath, "../../cmd/okf")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("failed to build okf binary: %v\n%s", err, string(out))
	}

	// Pick an available port
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to find free port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	cmd := exec.Command(binPath, "doc", "serve",
		"--bundle", samplePath,
		"--port", fmt.Sprintf("%d", port),
		"--no-open",
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("failed to start okf doc serve: %v", err)
	}
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	}()

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	deadline := time.Now().Add(5 * time.Second)
	var resp *http.Response
	for time.Now().Before(deadline) {
		resp, err = http.Get(baseURL + "/")
		if err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("okf doc serve did not become ready: %v", err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", resp.StatusCode)
	}
	if !strings.Contains(string(body), "/_okf/events") {
		t.Errorf("expected live-reload script in served viz.html")
	}

	cResp, err := http.Get(baseURL + "/concepts/tables/users.json")
	if err != nil {
		t.Fatalf("GET /concepts/tables/users.json failed: %v", err)
	}
	cResp.Body.Close()
	if cResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /concepts/tables/users.json status = %d, want 200", cResp.StatusCode)
	}

	// Send SIGINT and verify clean exit within 5 seconds
	if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatalf("failed to send SIGINT: %v", err)
	}

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- cmd.Wait()
	}()

	select {
	case err := <-waitDone:
		if err != nil {
			t.Fatalf("okf doc serve exited with error after SIGINT: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("okf doc serve did not exit within 5 seconds of SIGINT")
	}
}

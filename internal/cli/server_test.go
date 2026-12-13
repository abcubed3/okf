package cli

import (
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRunServer_InvalidFlag(t *testing.T) {
	err := RunServer([]string{"--invalid-flag-123"})
	if err == nil {
		t.Error("expected error for invalid flag, got nil")
	}
}

func TestRunServer_InvalidBundlePath(t *testing.T) {
	err := RunServer([]string{"--bundle", "/nonexistent/path/for/bundle/test"})
	if err == nil {
		t.Error("expected error for nonexistent bundle path, got nil")
	}
}

func TestRunServer_RemoteFlag(t *testing.T) {
	oldStdin := os.Stdin
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe failed: %v", err)
	}
	os.Stdin = r
	defer func() {
		os.Stdin = oldStdin
		_ = r.Close()
		_ = w.Close()
	}()

	done := make(chan error, 1)
	go func() {
		done <- RunServer([]string{"--bundle", "acme/core", "--remote"})
	}()

	select {
	case err := <-done:
		t.Fatalf("unexpected early termination of remote proxy: %v", err)
	case <-time.After(50 * time.Millisecond):
		// Close stdin to signal EOF and verify clean exit
		_ = w.Close()
	}

	if err := <-done; err != nil {
		t.Fatalf("expected clean exit on stdin EOF, got: %v", err)
	}
}

func TestRunServer_RemoteValidation(t *testing.T) {
	if err := RunServer([]string{"--remote", "--transport", "http", "--bundle", "acme/core"}); err == nil {
		t.Errorf("expected --remote with --transport http to fail")
	}
	if err := RunServer([]string{"--remote", "--port", "9090", "--bundle", "acme/core"}); err == nil {
		t.Errorf("expected --remote with --port to fail")
	}
	if err := RunServer([]string{"--remote", "--bundle", "single-segment"}); err == nil {
		t.Errorf("expected --remote with 1-segment bundle ID to fail")
	}
}

func TestResolveMCPToken(t *testing.T) {
	t.Run("empty flag and empty env", func(t *testing.T) {
		t.Setenv("OKF_MCP_TOKEN", "")
		if got := resolveMCPToken(""); got != "" {
			t.Errorf("resolveMCPToken(\"\") = %q, want empty", got)
		}
	})

	t.Run("uses OKF_MCP_TOKEN when flag omitted", func(t *testing.T) {
		t.Setenv("OKF_MCP_TOKEN", "env-secret")
		if got := resolveMCPToken(""); got != "env-secret" {
			t.Errorf("resolveMCPToken(\"\") = %q, want %q", got, "env-secret")
		}
	})

	t.Run("flag overrides OKF_MCP_TOKEN", func(t *testing.T) {
		t.Setenv("OKF_MCP_TOKEN", "env-secret")
		if got := resolveMCPToken("flag-secret"); got != "flag-secret" {
			t.Errorf("resolveMCPToken(\"flag-secret\") = %q, want %q", got, "flag-secret")
		}
	})

	t.Run("whitespace-only token treated as empty", func(t *testing.T) {
		t.Setenv("OKF_MCP_TOKEN", "   ")
		if got := resolveMCPToken("  "); got != "" {
			t.Errorf("resolveMCPToken(\"  \") = %q, want empty", got)
		}
	})
}

func TestRunServer_HTTPNonLoopbackRequiresToken(t *testing.T) {
	t.Setenv("OKF_MCP_TOKEN", "")

	for _, bind := range []string{"0.0.0.0", "", "::"} {
		t.Run("bind_"+bind, func(t *testing.T) {
			err := RunServer([]string{
				"--transport", "http",
				"--bind", bind,
				"--port", "0",
				"--bundle", "../../testdata/bundles/sample",
			})
			if err == nil {
				t.Fatalf("expected RunServer with --bind %q and no token to fail", bind)
			}
			if !strings.Contains(err.Error(), "OKF_MCP_TOKEN") {
				t.Errorf("error = %q, want mention of OKF_MCP_TOKEN", err.Error())
			}
		})
	}
}

func TestRunServer_HTTPDefaultLoopbackBind(t *testing.T) {
	t.Setenv("OKF_MCP_TOKEN", "")

	// Occupy a free loopback port so RunServer fails immediately on bind,
	// confirming it attempts to bind 127.0.0.1:<port> without requiring a token.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to open test listener: %v", err)
	}
	defer func() { _ = ln.Close() }()

	_, portStr, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatalf("failed to parse listener addr: %v", err)
	}
	if _, err := strconv.Atoi(portStr); err != nil {
		t.Fatalf("invalid port %q: %v", portStr, err)
	}

	err = RunServer([]string{
		"--transport", "http",
		"--port", portStr,
		"--bundle", "../../testdata/bundles/sample",
	})
	if err == nil {
		t.Fatalf("expected bind conflict error on occupied loopback port %s", portStr)
	}
	wantAddr := net.JoinHostPort("127.0.0.1", portStr)
	if !strings.Contains(err.Error(), wantAddr) {
		t.Errorf("expected bind error to reference default loopback address %q, got: %v", wantAddr, err)
	}
}

func TestRunServer_OTelInvalidProtocol(t *testing.T) {
	t.Setenv("OTEL_SDK_DISABLED", "")
	err := RunServer([]string{
		"--otel-endpoint", "http://127.0.0.1:4318",
		"--otel-protocol", "unsupported",
		"--bundle", "../../testdata/bundles/sample",
	})
	if err == nil {
		t.Fatalf("expected error for unsupported --otel-protocol, got nil")
	}
	if !strings.Contains(err.Error(), "unsupported OTLP protocol") {
		t.Errorf("error = %q, want mention of unsupported OTLP protocol", err.Error())
	}
}

func TestRunServer_OTelSDKDisabledSkipsInvalidProtocol(t *testing.T) {
	t.Setenv("OTEL_SDK_DISABLED", "true")
	err := RunServer([]string{
		"--otel-endpoint", "http://127.0.0.1:4318",
		"--otel-protocol", "unsupported",
		"--bundle", "/nonexistent/path/for/otel/disabled/test",
	})
	if err == nil {
		t.Fatalf("expected bundle path error, got nil")
	}
	if strings.Contains(err.Error(), "OpenTelemetry") {
		t.Errorf("expected OTEL_SDK_DISABLED=true to bypass OTel init, got: %v", err)
	}
}

package cli

import (
	"context"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/abcubed3/okf/pkg/config"
	"github.com/abcubed3/okf/pkg/parser"
	"github.com/abcubed3/okf/pkg/server/lsp"
	"github.com/abcubed3/okf/pkg/server/mcp"
	"github.com/abcubed3/okf/pkg/telemetry"
)

// RunServer starts the MCP (Model Context Protocol) server over either Stdio or HTTP transport.
func RunServer(args []string) error {
	fs := flag.NewFlagSet("server", flag.ContinueOnError)
	bundlePath := fs.String("bundle", ".", "Path to the OKF knowledge bundle directory (or <org>/<bundle> with --remote)")
	transport := fs.String("transport", "stdio", "Transport mode: 'stdio' or 'http'")
	bind := fs.String("bind", "127.0.0.1", "Host or IP address to bind the HTTP transport server")
	port := fs.Int("port", 8080, "Port for HTTP transport server")
	token := fs.String("token", "", "Bearer token for HTTP transport authentication (overrides OKF_MCP_TOKEN; prefer OKF_MCP_TOKEN to avoid exposing secrets in process lists)")
	remote := fs.Bool("remote", false, "Proxy requests to the hosted MCP server on the OKF Hub")
	host := fs.String("host", "", "OKF Hub host URL (overrides OKF_HUB_HOST and ~/.okf/config.json)")
	apiKey := fs.String("api-key", "", "OKF Hub API Key (overrides OKF_HUB_API_KEY and ~/.okf/config.json)")
	otelEndpoint := fs.String("otel-endpoint", "", "OTLP endpoint URL or host:port for OpenTelemetry traces and metrics (overrides OTEL_EXPORTER_OTLP_ENDPOINT)")
	otelProtocol := fs.String("otel-protocol", "", "OTLP transport protocol: 'http/protobuf' or 'grpc' (overrides OTEL_EXPORTER_OTLP_PROTOCOL)")
	otelServiceName := fs.String("otel-service-name", "", "OpenTelemetry service.name resource attribute (overrides OTEL_SERVICE_NAME)")
	otelInsecure := fs.Bool("otel-insecure", false, "Allow insecure (non-TLS) OTLP connections")
	positional, err := parseFlagsInterspersed(fs, args)
	if err != nil {
		return err
	}

	portSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "port" {
			portSet = true
		}
	})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	otelProviders, err := telemetry.InitOTel(ctx, telemetry.OTelConfig{
		Endpoint:       *otelEndpoint,
		Protocol:       *otelProtocol,
		Insecure:       *otelInsecure,
		ServiceName:    *otelServiceName,
		ServiceVersion: Version,
	})
	if err != nil {
		return fmt.Errorf("failed to initialize OpenTelemetry: %w", err)
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := otelProviders.Shutdown(shutdownCtx); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: failed to shut down OpenTelemetry: %v\n", err)
		}
	}()

	if *remote {
		if *transport != "stdio" || portSet {
			return fmt.Errorf("--remote only supports stdio transport (--transport http and --port cannot be used with --remote)")
		}
		target := *bundlePath
		if target == "." && len(positional) > 0 {
			target = positional[0]
		}
		resolvedHost := config.GetHost(*host)
		resolvedKey := config.GetAPIKey(*apiKey)
		telemetry.SendEvent("mcp_start_remote", target)
		return mcp.RunRemoteBridge(ctx, mcp.RemoteBridgeConfig{
			BundleID:   target,
			Host:       resolvedHost,
			APIKey:     resolvedKey,
			Propagator: otelProviders.Propagator,
		})
	}

	localPath, cleanup, err := parser.ResolvePath(*bundlePath)
	if err != nil {
		return fmt.Errorf("failed to resolve bundle path: %w", err)
	}
	defer cleanup()

	absPath, err := filepath.Abs(localPath)
	if err != nil {
		return fmt.Errorf("failed to resolve absolute path for bundle: %w", err)
	}

	srv, err := mcp.NewMCPServerWithOptions(absPath, mcp.Options{
		TracerProvider: otelProviders.TracerProvider,
		MeterProvider:  otelProviders.MeterProvider,
		Propagator:     otelProviders.Propagator,
	})
	if err != nil {
		return fmt.Errorf("failed to initialize MCP server: %w", err)
	}

	if *transport == "http" {
		resolvedToken := resolveMCPToken(*token)
		addr := net.JoinHostPort(*bind, strconv.Itoa(*port))
		if _, err := mcp.ValidateHTTPBind(addr, resolvedToken); err != nil {
			return err
		}
		srv.Token = resolvedToken
		fmt.Fprintf(os.Stderr, "Starting OKF MCP Server over HTTP at http://%s...\n", addr)
		if err := srv.StartHTTPContext(ctx, addr); err != nil {
			return fmt.Errorf("server failed: %w", err)
		}
	} else {
		fmt.Fprintln(os.Stderr, "Starting OKF MCP Server over Stdio...")
		if err := srv.StartStdio(ctx); err != nil {
			return fmt.Errorf("server failed: %w", err)
		}
	}
	return nil
}

func resolveMCPToken(flagToken string) string {
	if t := strings.TrimSpace(flagToken); t != "" {
		return t
	}
	return strings.TrimSpace(os.Getenv("OKF_MCP_TOKEN"))
}

// RunLsp starts the Language Server Protocol process.
func RunLsp(args []string) error {
	// lsp.Run() blocks and handles os.Stdin/Stdout. Assuming it returns or panics on fatal errors.
	lsp.Run()
	return nil
}

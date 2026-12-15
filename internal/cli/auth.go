package cli

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/abcubed3/okf/pkg/config"
)

const authLoginTimeout = 5 * time.Minute

const authCallbackSuccessHTML = `<!DOCTYPE html>
<html lang="en">
<head>
	<meta charset="UTF-8">
	<meta name="viewport" content="width=device-width, initial-scale=1">
	<title>OKF Auth Successful</title>
</head>
<body style="font-family: sans-serif; text-align: center; margin-top: 50px; background-color: #ffffff; color: #111111;">
	<main>
		<h1>Login Successful!</h1>
		<p>You may safely close this window.</p>
		<p id="close-fallback" role="status" style="color: #595959; font-size: 0.9em;"></p>
	</main>
	<script>
		// Attempt to auto-close the window
		window.close();
		setTimeout(function() {
			var fallback = document.getElementById('close-fallback');
			if (fallback) {
				fallback.textContent = '(If the window did not close automatically, please close it manually.)';
			}
		}, 500);
	</script>
</body>
</html>
`

func normalizeHubHost(host string) string {
	return strings.TrimRight(strings.TrimSpace(host), "/")
}

func generateOAuthState() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("failed to generate CSRF state: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func buildAuthURL(host string, port int, state string) string {
	baseHost := normalizeHubHost(host)
	return fmt.Sprintf("%s/cli-auth?port=%d&state=%s", baseHost, port, url.QueryEscape(state))
}

func newAuthCallbackHandler(expectedState string, tokenChan chan<- string, errChan chan<- error) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}

		gotState := r.URL.Query().Get("state")
		if gotState == "" || expectedState == "" || subtle.ConstantTimeCompare([]byte(gotState), []byte(expectedState)) != 1 {
			http.Error(w, "Invalid or missing state parameter", http.StatusForbidden)
			return
		}

		t := r.URL.Query().Get("token")
		if t == "" {
			http.Error(w, "Missing token", http.StatusBadRequest)
			select {
			case errChan <- fmt.Errorf("callback received no token"):
			default:
			}
			return
		}

		// Success response with auto-close attempt
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(authCallbackSuccessHTML))
		select {
		case tokenChan <- t:
		default:
		}
	})
	return mux
}

func waitForAuthToken(listenAddr string, expectedState string, onListen func(net.Addr)) (string, error) {
	return waitForAuthTokenWithContext(context.Background(), listenAddr, expectedState, authLoginTimeout, onListen)
}

func waitForAuthTokenWithContext(ctx context.Context, listenAddr string, expectedState string, timeout time.Duration, onListen func(net.Addr)) (string, error) {
	tokenChan := make(chan string, 1)
	errChan := make(chan error, 1)

	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return "", fmt.Errorf("local server error: %w", err)
	}
	if onListen != nil {
		onListen(ln.Addr())
	}

	server := &http.Server{
		Addr:              ln.Addr().String(),
		Handler:           newAuthCallbackHandler(expectedState, tokenChan, errChan),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		if err := server.Serve(ln); err != nil && err != http.ErrServerClosed {
			select {
			case errChan <- fmt.Errorf("local server error: %w", err):
			default:
			}
		}
	}()

	var timerC <-chan time.Time
	if timeout > 0 {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		timerC = timer.C
	}

	shutdownServer := func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			_ = server.Close()
		}
	}

	select {
	case t := <-tokenChan:
		shutdownServer()
		return t, nil
	case err := <-errChan:
		_ = server.Close()
		return "", err
	case <-timerC:
		_ = server.Close()
		return "", fmt.Errorf("login timed out after %s; please try again or use `okf auth login --token <api-key>`", timeout)
	case <-ctx.Done():
		_ = server.Close()
		return "", fmt.Errorf("login canceled")
	}
}

// RunAuth handles the "okf auth" CLI command.
func RunAuth(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("subcommand required: login, logout, status")
	}

	subcommand := args[0]
	cmdArgs := args[1:]

	switch subcommand {
	case "login":
		return RunAuthLogin(cmdArgs)
	case "logout":
		return RunAuthLogout(cmdArgs)
	case "status":
		return RunAuthStatus(cmdArgs)
	default:
		return fmt.Errorf("unknown auth subcommand: %s (expected: login, logout, status)", subcommand)
	}
}

// RunAuthLogin handles the "okf auth login" CLI command.
func RunAuthLogin(args []string) error {
	token := ""
	host := ""
	fs := flag.NewFlagSet("auth login", flag.ContinueOnError)
	fs.StringVar(&token, "token", "", "OKF Hub API Key (if you prefer not to use the interactive prompt)")
	fs.StringVar(&host, "host", "", "OKF Hub host URL (overrides OKF_HUB_HOST and ~/.okf/config.json)")

	if err := fs.Parse(args); err != nil {
		return err
	}

	persistedHost := normalizeHubHost(host)
	resolvedHost := normalizeHubHost(config.GetHost(persistedHost))

	// If token is provided via flag, bypass browser flow
	if token != "" {
		return saveToken(token, persistedHost)
	}

	// Browser-based device login flow
	state, err := generateOAuthState()
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	t, err := waitForAuthTokenWithContext(ctx, "127.0.0.1:0", state, authLoginTimeout, func(addr net.Addr) {
		if tcpAddr, ok := addr.(*net.TCPAddr); ok {
			authURL := buildAuthURL(resolvedHost, tcpAddr.Port, state)
			fmt.Println("To authenticate, please visit the following URL in your web browser:")
			fmt.Printf("\n    %s\n\n", authURL)
			fmt.Println("Waiting for authorization...")
		}
	})
	if err != nil {
		return err
	}
	return saveToken(t, persistedHost)
}

// RunAuthLogout handles the "okf auth logout" CLI command.
func RunAuthLogout(args []string) error {
	fs := flag.NewFlagSet("auth logout", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}

	cfg, err := config.LoadConfig()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	if cfg.APIKey != "" {
		cfg.APIKey = ""
		if err := config.SaveConfig(cfg); err != nil {
			return fmt.Errorf("failed to save config: %w", err)
		}
		configPath, _ := config.GetConfigPath()
		fmt.Printf("Successfully logged out. Cleared saved credentials in %s\n", configPath)
	} else {
		fmt.Println("No local credentials found.")
	}

	if os.Getenv("OKF_HUB_API_KEY") != "" {
		fmt.Println("Note: OKF_HUB_API_KEY is still set in your environment and will continue to be used until unset.")
	}

	return nil
}

// RunAuthStatus handles the "okf auth status" CLI command.
func RunAuthStatus(args []string) error {
	fs := flag.NewFlagSet("auth status", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}

	resolvedHost := normalizeHubHost(config.GetHost(""))

	loggedIn := false
	source := "none"

	if os.Getenv("OKF_HUB_API_KEY") != "" {
		loggedIn = true
		source = "OKF_HUB_API_KEY environment variable"
	} else if cfg, err := config.LoadConfig(); err == nil && cfg.APIKey != "" {
		loggedIn = true
		configPath, pathErr := config.GetConfigPath()
		if pathErr == nil && configPath != "" {
			source = configPath
		} else {
			source = "~/.okf/config.json"
		}
	}

	if loggedIn {
		fmt.Println("Status: Logged in")
	} else {
		fmt.Println("Status: Not logged in")
	}
	fmt.Printf("Source: %s\n", source)
	fmt.Printf("Host:   %s\n", resolvedHost)

	return nil
}

func saveToken(token string, hubHost string) error {
	cfg, err := config.LoadConfig()
	if err != nil {
		// Log the error but don't fail, we can just create a new config
		cfg = &config.Config{}
	}

	cfg.APIKey = token
	if normalizedHost := normalizeHubHost(hubHost); normalizedHost != "" {
		cfg.HubHost = normalizedHost
	}

	if err := config.SaveConfig(cfg); err != nil {
		return fmt.Errorf("failed to save config: %w", err)
	}

	configPath, _ := config.GetConfigPath()
	fmt.Printf("Successfully logged in. Credentials saved to %s\n", configPath)
	return nil
}

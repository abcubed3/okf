package cli

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/abcubed3/okf/pkg/config"
)

const authCallbackPort = 8989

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

func generateOAuthState() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("failed to generate CSRF state: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func buildAuthURL(port int, state string) string {
	return fmt.Sprintf("http://localhost:8080/cli-auth?port=%d&state=%s", port, url.QueryEscape(state))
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
		Addr:              listenAddr,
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

	select {
	case t := <-tokenChan:
		// Shut down server asynchronously after short delay to allow browser response to finish
		go func() {
			time.Sleep(200 * time.Millisecond)
			_ = server.Close()
		}()
		return t, nil
	case err := <-errChan:
		_ = server.Close()
		return "", err
	}
}

// RunAuth handles the "okf auth" CLI command.
func RunAuth(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("subcommand required: login")
	}

	subcommand := args[0]
	cmdArgs := args[1:]

	switch subcommand {
	case "login":
		return RunAuthLogin(cmdArgs)
	default:
		return fmt.Errorf("unknown auth subcommand: %s", subcommand)
	}
}

// RunAuthLogin handles the "okf auth login" CLI command.
func RunAuthLogin(args []string) error {
	token := ""
	fs := flag.NewFlagSet("auth login", flag.ContinueOnError)
	fs.StringVar(&token, "token", "", "OKF Hub API Key (if you prefer not to use the interactive prompt)")

	if err := fs.Parse(args); err != nil {
		return err
	}

	// If token is provided via flag, bypass browser flow
	if token != "" {
		return saveToken(token)
	}

	// Browser-based device login flow
	state, err := generateOAuthState()
	if err != nil {
		return err
	}

	port := authCallbackPort
	authURL := buildAuthURL(port, state)

	fmt.Println("To authenticate, please visit the following URL in your web browser:")
	fmt.Printf("\n    %s\n\n", authURL)
	fmt.Println("Waiting for authorization...")

	t, err := waitForAuthToken(fmt.Sprintf("127.0.0.1:%d", port), state, nil)
	if err != nil {
		return err
	}
	return saveToken(t)
}

func saveToken(token string) error {
	cfg, err := config.LoadConfig()
	if err != nil {
		// Log the error but don't fail, we can just create a new config
		cfg = &config.Config{}
	}

	cfg.APIKey = token

	if err := config.SaveConfig(cfg); err != nil {
		return fmt.Errorf("failed to save config: %w", err)
	}

	configPath, _ := config.GetConfigPath()
	fmt.Printf("Successfully logged in. Credentials saved to %s\n", configPath)
	return nil
}

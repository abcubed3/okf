// Package hubclient provides shared HTTP transport security policy, request construction,
// and bounded response reading helpers for OKF Hub clients.
package hubclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// DefaultTimeout is the default HTTP client timeout when none is specified.
	DefaultTimeout = 30 * time.Second
	// MaxResponseBytes is the maximum allowed size for Hub payload responses (10 MiB).
	MaxResponseBytes int64 = 10 * 1024 * 1024
	// MaxErrorBodyBytes is the maximum number of bytes read from non-2xx error bodies (64 KiB).
	MaxErrorBodyBytes int64 = 64 * 1024
)

// ErrResponseTooLarge is returned when a Hub HTTP response exceeds the configured byte limit.
var ErrResponseTooLarge = errors.New("hub response exceeds maximum allowed size")

// ValidateHubHostURL validates an OKF Hub host URL, enforcing https:// for all non-loopback
// hosts and allowing cleartext http:// only for loopback hosts (localhost, 127.0.0.1, ::1,
// or any IP for which net.IP.IsLoopback reports true). Any scheme other than http or https
// is rejected.
func ValidateHubHostURL(rawHost string) (*url.URL, error) {
	rawHost = strings.TrimSpace(rawHost)
	if rawHost == "" {
		return nil, fmt.Errorf("hub host URL cannot be empty")
	}

	u, err := url.Parse(rawHost)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("invalid hub host URL %q", rawHost)
	}

	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("unsupported URL scheme %q in host %q", u.Scheme, rawHost)
	}

	hostName := strings.TrimSpace(u.Hostname())
	if hostName == "" {
		return nil, fmt.Errorf("invalid hub host URL %q: missing hostname", rawHost)
	}

	if scheme == "http" && !isLoopbackHost(hostName) {
		return nil, fmt.Errorf("hub host %q must use https:// (http:// is only allowed for loopback hosts)", rawHost)
	}

	return u, nil
}

func isLoopbackHost(hostName string) bool {
	if strings.EqualFold(hostName, "localhost") {
		return true
	}
	if ip := net.ParseIP(hostName); ip != nil && ip.IsLoopback() {
		return true
	}
	return false
}

// NewRequest validates rawHost via ValidateHubHostURL, constructs an *http.Request for
// pathAndQuery against the validated host, and attaches the Authorization: Bearer header
// only after URL validation succeeds.
func NewRequest(ctx context.Context, method, rawHost, pathAndQuery, apiKey string, body io.Reader) (*http.Request, error) {
	u, err := ValidateHubHostURL(rawHost)
	if err != nil {
		return nil, err
	}

	base := strings.TrimRight(u.String(), "/")
	if pathAndQuery != "" && !strings.HasPrefix(pathAndQuery, "/") {
		pathAndQuery = "/" + pathAndQuery
	}
	fullURL := base + pathAndQuery

	if ctx == nil {
		ctx = context.Background()
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, body)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	return req, nil
}

// Do executes req using client if non-nil, or a new *http.Client with the given timeout
// (falling back to DefaultTimeout when timeout <= 0).
func Do(client *http.Client, req *http.Request, timeout time.Duration) (*http.Response, error) {
	if client == nil {
		if timeout <= 0 {
			timeout = DefaultTimeout
		}
		client = &http.Client{Timeout: timeout}
	}
	return client.Do(req)
}

// ReadBounded reads at most maxBytes from r using io.LimitReader.
// If r contains more than maxBytes bytes, it returns ErrResponseTooLarge.
func ReadBounded(r io.Reader, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = MaxResponseBytes
	}
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w (limit %d bytes)", ErrResponseTooLarge, maxBytes)
	}
	return data, nil
}

// ReadErrorBody reads up to MaxErrorBodyBytes from r using io.LimitReader for safe error reporting.
func ReadErrorBody(r io.Reader) string {
	data, _ := io.ReadAll(io.LimitReader(r, MaxErrorBodyBytes))
	return strings.TrimSpace(string(data))
}

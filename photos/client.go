package photos

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sync"

	"github.com/jastribl/photosync/config"
	"golang.org/x/oauth2"
)

// Client holds all things for Photos requests. The HTTP client is
// swappable under mu so re-authentication (auth.go) can install a
// fresh token into the running app; every request goes through do,
// which is where a dead refresh token (invalid_grant) is detected
// centrally and remembered for the UI banner.
type Client struct {
	cfg         *config.Config
	oauthConfig *oauth2.Config

	mu          sync.Mutex
	httpClient  *http.Client
	usagePath   string // set by CountUsage; re-wrapped on token swap
	authExpired bool

	// reauthMu serializes browser sign-in flows; reauthGen counts
	// completed ones so a queued second click can no-op.
	reauthMu  sync.Mutex
	reauthGen int

	// Test seams for the sign-in flow; nil means the real thing.
	openURL  func(url string) error
	exchange func(ctx context.Context, code string) (*oauth2.Token, error)
}

// HasToken returns if the user has a token
func HasToken(cfg *config.Config) bool {
	_, err := tokenFromFile(cfg)
	return err == nil
}

// Retrieves a token from a local file.
func tokenFromFile(cfg *config.Config) (*oauth2.Token, error) {
	f, err := os.Open(cfg.TokenFileLocation)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	tok := &oauth2.Token{}
	err = json.NewDecoder(f).Decode(tok)
	return tok, err
}

// SaveToken saves a token given a config (0600: it holds the
// refresh token).
func SaveToken(cfg *config.Config, token *oauth2.Token) error {
	f, err := os.OpenFile(cfg.TokenFileLocation, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return fmt.Errorf("unable to cache oauth token: %w", err)
	}
	defer f.Close()
	return json.NewEncoder(f).Encode(token)
}

// GetAuthConfig returns a new auth config
func GetAuthConfig(cfg *config.Config) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     cfg.ClientID,
		ClientSecret: cfg.ClientSecret,
		Scopes:       cfg.Scopes,
		Endpoint: oauth2.Endpoint{
			AuthURL:  cfg.AuthURL,
			TokenURL: cfg.TokenURL,
		},
		RedirectURL: cfg.RedirectURL,
	}
}

// NewClientForUser gets a new client for a user using the user
// token. With no saved token it runs the browser sign-in flow
// first (blocking, as before). With a saved token whose refresh
// token is dead it still returns a client — the app starts, the UI
// loads, and the auth-expired banner offers Re-authenticate —
// instead of failing obscurely on the first API call.
func NewClientForUser(cfg *config.Config) (*Client, error) {
	client := &Client{cfg: cfg, oauthConfig: GetAuthConfig(cfg)}
	if !HasToken(cfg) {
		if err := client.runAuthFlow(context.Background()); err != nil {
			return nil, err
		}
		return client, nil
	}
	tok, err := tokenFromFile(cfg)
	if err != nil {
		return nil, err
	}
	client.installToken(tok)
	client.probeRefresh(tok)
	return client, nil
}

// do executes one request with the current token. A refresh
// failure (invalid_grant) is classified centrally: the client
// remembers the auth-expired state for the banner and the returned
// error wraps ErrAuthExpired with recovery instructions, so CLI
// tools print something actionable too. A successful request
// clears any stale expired flag.
func (m *Client) do(req *http.Request) (*http.Response, error) {
	m.mu.Lock()
	client := m.httpClient
	m.mu.Unlock()
	resp, err := client.Do(req)
	if err != nil {
		if IsAuthExpired(err) {
			m.setAuthExpired(true)
			return nil, fmt.Errorf("%w (refresh failed: %v)", ErrAuthExpired, err)
		}
		return nil, err
	}
	if m.AuthExpired() {
		m.setAuthExpired(false)
	}
	return resp, nil
}

func (m *Client) get(url string) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	return m.do(req)
}

// DoWithAuth executes a request with the user's OAuth token. Picker
// base URLs need the Authorization header to download — a plain
// browser request to one fails — so the findmissing media proxy
// fetches through here instead of handing the base URL to the page.
func (m *Client) DoWithAuth(req *http.Request) (*http.Response, error) {
	return m.do(req)
}

func (m *Client) postJson(url string, requestBody interface{}, responseObj interface{}) error {
	jsonStr, err := json.Marshal(requestBody)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewBuffer(jsonStr))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := m.do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	return json.NewDecoder(resp.Body).Decode(&responseObj)
}

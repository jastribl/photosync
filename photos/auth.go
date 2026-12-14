package photos

// Token re-authentication. The oauth2 transport refreshes the
// access token from config/token.json's refresh token, which works
// until the refresh token itself goes stale — revoked, unused for
// six months, a password change, or the 7-day expiry Google applies
// to OAuth apps still in testing mode. Then every API call fails
// with invalid_grant and, before this, the only recovery was
// deleting token.json by hand and restarting. Now the client
// detects invalid_grant centrally (every request goes through do),
// remembers the auth-expired state for the UI banner, and can run
// the browser OAuth flow again in-process: Reauthenticate opens the
// consent page, waits for the localhost:8080 callback, saves the
// fresh token, and swaps the transport so the running app recovers
// without a restart. Token values are never logged.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os/exec"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

// ErrAuthExpired marks a dead refresh token (invalid_grant). Errors
// from API calls wrap it, so callers can errors.Is it, and the
// message itself tells a CLI user what to do.
var ErrAuthExpired = errors.New("Google sign-in expired: the saved refresh token is no longer valid — re-authenticate (the web UI shows a Re-authenticate button; for a CLI tool, delete config/token.json and run it again)")

// IsAuthExpired reports whether err is a refresh-token failure
// (invalid_grant), as opposed to any other API or transport error.
// The oauth2 transport surfaces it as a *oauth2.RetrieveError
// carrying the token endpoint's {"error":"invalid_grant"} body; the
// string check covers wrapped forms that lost the type.
func IsAuthExpired(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrAuthExpired) {
		return true
	}
	var retrieveErr *oauth2.RetrieveError
	if errors.As(err, &retrieveErr) {
		// This oauth2 version carries the token endpoint's
		// response body raw: {"error": "invalid_grant", ...}.
		var body struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(retrieveErr.Body, &body) == nil && body.Error == "invalid_grant" {
			return true
		}
	}
	return strings.Contains(err.Error(), "invalid_grant")
}

// AuthExpired reports whether the saved refresh token is known to
// be dead: a request (or the startup refresh probe) failed with
// invalid_grant and no successful re-authentication has happened
// since. The UI banner polls this through the header state.
func (m *Client) AuthExpired() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.authExpired
}

func (m *Client) setAuthExpired(expired bool) {
	m.mu.Lock()
	m.authExpired = expired
	m.mu.Unlock()
}

// authURL is the consent-page URL. ApprovalForce (prompt=consent)
// plus AccessTypeOffline makes Google issue a fresh refresh token
// on every authorization; without it, a repeat authorization for
// the same account may return only an access token, leaving the
// dead refresh token in place.
func (m *Client) authURL() string {
	return m.oauthConfig.AuthCodeURL("state", oauth2.AccessTypeOffline, oauth2.ApprovalForce)
}

// Reauthenticate runs the browser OAuth flow again and swaps in
// the fresh token, so the running app recovers without a restart.
// Concurrent calls are serialized: a second click while one flow
// is in flight waits, and if that flow already fixed the sign-in
// it returns success without opening another consent page. The
// flow gives up after reauthTimeout (user abandonment) and reports
// callback errors (e.g. access_denied) instead of wedging.
func (m *Client) Reauthenticate(ctx context.Context) error {
	m.reauthMu.Lock()
	defer m.reauthMu.Unlock()
	if m.reauthGen > 0 && !m.AuthExpired() {
		// A flow that finished while this call waited already
		// restored the sign-in.
		return nil
	}
	err := m.runAuthFlow(ctx)
	if err == nil {
		m.mu.Lock()
		m.reauthGen++
		m.mu.Unlock()
	}
	return err
}

// reauthTimeout bounds one consent flow: long enough to sign in
// and approve, short enough that an abandoned tab does not hold
// the serialized slot forever.
var reauthTimeout = 5 * time.Minute

// runAuthFlow is the shared browser flow: listen on the redirect
// port, open the consent page, wait for the callback code,
// exchange it, save the token (0600), and rebuild the transport.
// Callers hold reauthMu (or are the startup path, before the
// client is shared).
func (m *Client) runAuthFlow(ctx context.Context) error {
	listener, err := net.Listen("tcp", "localhost:8080")
	if err != nil {
		return fmt.Errorf("cannot listen on localhost:8080 for the sign-in callback (is another photosync tool mid-sign-in?): %w", err)
	}
	type result struct {
		code string
		err  error
	}
	results := make(chan result, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/oauth/callback", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if authErr := query.Get("error"); authErr != "" {
			fmt.Fprint(w, "<p><strong>Sign-in was not completed.</strong></p><p>You can close this tab and try again from photosync.</p>")
			select {
			case results <- result{err: fmt.Errorf("Google sign-in was not completed (%s)", authErr)}:
			default:
			}
			return
		}
		code := query.Get("code")
		if code == "" {
			http.Error(w, "missing authorization code", http.StatusBadRequest)
			select {
			case results <- result{err: errors.New("Google sign-in callback carried no authorization code")}:
			default:
			}
			return
		}
		fmt.Fprint(w, "<p><strong>Success!</strong></p><p>You are authenticated and can now return to photosync.</p>")
		select {
		case results <- result{code: code}:
		default:
		}
	})
	server := &http.Server{Handler: mux}
	go server.Serve(listener)
	defer server.Close()

	open := m.openURL
	if open == nil {
		open = func(url string) error { return exec.Command("open", url).Start() }
	}
	if err := open(m.authURL()); err != nil {
		return fmt.Errorf("cannot open the Google sign-in page: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, reauthTimeout)
	defer cancel()
	var code string
	select {
	case res := <-results:
		if res.err != nil {
			return res.err
		}
		code = res.code
	case <-ctx.Done():
		return errors.New("Google sign-in timed out waiting for the browser callback — try Re-authenticate again")
	}

	exchange := m.exchange
	if exchange == nil {
		exchange = func(ctx context.Context, code string) (*oauth2.Token, error) {
			return m.oauthConfig.Exchange(ctx, code)
		}
	}
	tok, err := exchange(ctx, code)
	if err != nil {
		return fmt.Errorf("exchanging the Google sign-in code failed: %w", err)
	}
	if tok.RefreshToken == "" {
		// prompt=consent should always yield one; if Google
		// omits it anyway, keep the previous refresh token
		// rather than saving a token that cannot refresh.
		if old, err := tokenFromFile(m.cfg); err == nil && old.RefreshToken != "" {
			tok.RefreshToken = old.RefreshToken
		}
	}
	if err := SaveToken(m.cfg, tok); err != nil {
		return err
	}
	m.installToken(tok)
	return nil
}

// installToken rebuilds the HTTP client around a fresh token and
// clears the auth-expired state. The usage-counting wrapper is
// re-applied when CountUsage was called.
func (m *Client) installToken(tok *oauth2.Token) {
	client := m.oauthConfig.Client(context.Background(), tok)
	m.mu.Lock()
	if m.usagePath != "" {
		next := client.Transport
		if next == nil {
			next = http.DefaultTransport
		}
		client.Transport = &CountingTransport{Next: next, Path: m.usagePath}
	}
	m.httpClient = client
	m.authExpired = false
	m.mu.Unlock()
}

// probeRefresh checks a just-loaded token once at startup: if the
// access token has expired, force the refresh now so a dead
// refresh token shows the banner immediately instead of failing
// obscurely on the first API call. A still-valid access token
// needs no probe — its refresh token's health is unknowable until
// it is used, and do() flags invalid_grant then. Other probe
// errors (network down) are ignored: the app starts either way.
func (m *Client) probeRefresh(tok *oauth2.Token) {
	if tok.Valid() {
		return
	}
	source := m.oauthConfig.TokenSource(context.Background(), tok)
	if _, err := source.Token(); IsAuthExpired(err) {
		m.setAuthExpired(true)
	}
}

// ReauthHandler serves POST /api/auth/reauth for the banner's
// Re-authenticate button: it runs the browser flow (blocking until
// it completes, fails, or times out) and answers {ok} or
// {ok:false,error}. A nil client (backup tools without one)
// answers a clear error instead of a banner that cannot work.
func ReauthHandler(client *Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if client == nil {
			json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "no Google sign-in is configured in this tool"})
			return
		}
		if err := client.Reauthenticate(r.Context()); err != nil {
			json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}
}

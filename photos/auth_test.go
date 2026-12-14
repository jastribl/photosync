package photos

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jastribl/photosync/config"
	"golang.org/x/oauth2"
)

func TestIsAuthExpired(t *testing.T) {
	retrieve := &oauth2.RetrieveError{
		Response: &http.Response{Status: "400 Bad Request"},
		Body:     []byte(`{"error": "invalid_grant", "error_description": "Token has been expired or revoked."}`),
	}
	if !IsAuthExpired(retrieve) {
		t.Error("RetrieveError invalid_grant not classified")
	}
	if !IsAuthExpired(fmt.Errorf("wrapped: %w", retrieve)) {
		t.Error("wrapped RetrieveError not classified")
	}
	if !IsAuthExpired(errors.New("oauth2: cannot fetch token: 400\nResponse: {\"error\": \"invalid_grant\"}")) {
		t.Error("string form not classified")
	}
	if IsAuthExpired(errors.New("quota exceeded")) || IsAuthExpired(nil) {
		t.Error("unrelated error classified as auth expired")
	}
	if ClassifyError(retrieve) != KindAuthExpired {
		t.Error("ClassifyError should return KindAuthExpired")
	}
}

func testAuthClient(t *testing.T) (*Client, string) {
	t.Helper()
	tokenPath := filepath.Join(t.TempDir(), "token.json")
	cfg := &config.Config{
		ClientID: "id", ClientSecret: "secret",
		AuthURL: "https://example.com/auth", TokenURL: "https://example.com/token",
		RedirectURL:       "http://localhost:8080/oauth/callback",
		TokenFileLocation: tokenPath,
	}
	return &Client{cfg: cfg, oauthConfig: GetAuthConfig(cfg)}, tokenPath
}

func TestAuthURLForcesConsentAndOffline(t *testing.T) {
	client, _ := testAuthClient(t)
	parsed, err := url.Parse(client.authURL())
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	if query.Get("prompt") != "consent" {
		t.Errorf("prompt = %q, want consent (fresh refresh token every time)", query.Get("prompt"))
	}
	if query.Get("access_type") != "offline" {
		t.Errorf("access_type = %q, want offline", query.Get("access_type"))
	}
}

// The full re-auth flow with the browser and exchange stubbed: the
// opener simulates Google redirecting to the localhost callback.
func TestReauthenticateFlow(t *testing.T) {
	client, tokenPath := testAuthClient(t)
	client.setAuthExpired(true)
	var opened string
	client.openURL = func(rawURL string) error {
		opened = rawURL
		go func() {
			resp, err := http.Get("http://localhost:8080/oauth/callback?code=test-code")
			if err == nil {
				resp.Body.Close()
			}
		}()
		return nil
	}
	client.exchange = func(ctx context.Context, code string) (*oauth2.Token, error) {
		if code != "test-code" {
			t.Errorf("exchange code = %q", code)
		}
		return &oauth2.Token{AccessToken: "fresh-access", RefreshToken: "fresh-refresh", Expiry: time.Now().Add(time.Hour)}, nil
	}
	if err := client.Reauthenticate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(opened, "prompt=consent") {
		t.Errorf("opened URL lacks prompt=consent: %s", opened)
	}
	if client.AuthExpired() {
		t.Error("auth-expired flag should clear after re-auth")
	}
	info, err := os.Stat(tokenPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Errorf("token file mode = %v, want 0600", info.Mode().Perm())
	}
	saved, err := tokenFromFile(client.cfg)
	if err != nil || saved.RefreshToken != "fresh-refresh" {
		t.Errorf("saved token = %+v, %v", saved, err)
	}
	if client.httpClient == nil {
		t.Error("transport should be rebuilt after re-auth")
	}
}

func TestReauthenticateCallbackErrorAndTimeout(t *testing.T) {
	client, _ := testAuthClient(t)
	client.openURL = func(string) error {
		go func() {
			resp, err := http.Get("http://localhost:8080/oauth/callback?error=access_denied")
			if err == nil {
				resp.Body.Close()
			}
		}()
		return nil
	}
	err := client.Reauthenticate(context.Background())
	if err == nil || !strings.Contains(err.Error(), "access_denied") {
		t.Errorf("callback error = %v, want access_denied surfaced", err)
	}

	// Abandonment: nobody completes the flow; it times out and
	// releases the serialized slot for a later retry.
	old := reauthTimeout
	reauthTimeout = 100 * time.Millisecond
	defer func() { reauthTimeout = old }()
	client.openURL = func(string) error { return nil }
	err = client.Reauthenticate(context.Background())
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Errorf("abandoned flow error = %v, want timeout", err)
	}
}

// Concurrent clicks serialize: the second waits, then no-ops
// because the first already restored the sign-in.
func TestReauthenticateConcurrentClicksSerialize(t *testing.T) {
	client, _ := testAuthClient(t)
	client.setAuthExpired(true)
	opens := 0
	var mu sync.Mutex
	client.openURL = func(string) error {
		mu.Lock()
		opens++
		mu.Unlock()
		go func() {
			time.Sleep(50 * time.Millisecond)
			resp, err := http.Get("http://localhost:8080/oauth/callback?code=c")
			if err == nil {
				resp.Body.Close()
			}
		}()
		return nil
	}
	client.exchange = func(ctx context.Context, code string) (*oauth2.Token, error) {
		return &oauth2.Token{AccessToken: "a", RefreshToken: "r", Expiry: time.Now().Add(time.Hour)}, nil
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = client.Reauthenticate(context.Background())
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("click %d: %v", i, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if opens != 1 {
		t.Errorf("consent page opened %d times, want 1", opens)
	}
}

// A request whose refresh fails with invalid_grant flags the
// client auth-expired and returns the actionable wrapped error.
func TestDoFlagsInvalidGrant(t *testing.T) {
	tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"error": "invalid_grant", "error_description": "Token has been expired or revoked."}`))
	}))
	defer tokenServer.Close()
	apiServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{}`))
	}))
	defer apiServer.Close()

	client, _ := testAuthClient(t)
	client.oauthConfig.Endpoint.TokenURL = tokenServer.URL
	client.installToken(&oauth2.Token{
		AccessToken: "stale", RefreshToken: "dead",
		Expiry: time.Now().Add(-time.Hour),
	})
	_, err := client.get(apiServer.URL)
	if !errors.Is(err, ErrAuthExpired) {
		t.Fatalf("error = %v, want ErrAuthExpired wrapped", err)
	}
	if !client.AuthExpired() {
		t.Error("client should be flagged auth-expired")
	}
	// Startup probe: same dead token flags immediately.
	probe, _ := testAuthClient(t)
	probe.oauthConfig.Endpoint.TokenURL = tokenServer.URL
	probe.probeRefresh(&oauth2.Token{AccessToken: "stale", RefreshToken: "dead", Expiry: time.Now().Add(-time.Hour)})
	if !probe.AuthExpired() {
		t.Error("startup probe should flag a dead refresh token")
	}
}

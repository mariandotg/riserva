package provider

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mariandotg/riserva/internal/quota"
)

func TestCodexSuccess(t *testing.T) {
	var account string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		account = r.Header.Get("ChatGPT-Account-Id")
		if r.Header.Get("Authorization") != "Bearer "+codexToken(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)) {
			t.Fatal("missing bearer")
		}
		_, _ = w.Write([]byte(`{
			"rate_limit": {
				"primary_window": {"used_percent": 15, "reset_at": 1735401600, "limit_window_seconds": 18000},
				"secondary_window": {"used_percent": 5, "reset_at": 1735920000, "limit_window_seconds": 604800}
			}
		}`))
	}))
	t.Cleanup(srv.Close)
	file := filepath.Join(t.TempDir(), "auth.json")
	tok := codexToken(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	writeFile(t, file, `{"tokens":{"access_token":"`+tok+`","account_id":"acct-1"}}`)
	got := (&Codex{
		Client:   srv.Client(),
		Endpoint: srv.URL,
		AuthFile: file,
		Now:      func() time.Time { return time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC) },
	}).Fetch(t.Context())
	if got.Status != quota.StatusOK || account != "acct-1" {
		t.Fatalf("%s %s account %q", got.Status, got.Reason, account)
	}
	if len(got.Windows) != 2 || got.Windows[0].Name != "5h" || got.Windows[0].UsedPercent != 15 {
		t.Fatalf("primary: %+v", got.Windows)
	}
	if got.Windows[0].ResetsAt != "2024-12-28T16:00:00Z" {
		t.Fatalf("reset: %s", got.Windows[0].ResetsAt)
	}
	if got.Windows[1].Name != "7d" || got.Windows[1].UsedPercent != 5 {
		t.Fatalf("secondary: %+v", got.Windows[1])
	}
	if strings.Contains(mustJSON(t, got), tok) {
		t.Fatal("report contains the access token")
	}
}

func TestCodexMissingCreds(t *testing.T) {
	got := (&Codex{AuthFile: filepath.Join(t.TempDir(), "nope.json")}).Fetch(t.Context())
	if got.Status != quota.StatusUnknown || got.Reason != "no credentials" {
		t.Fatalf("%s %s", got.Status, got.Reason)
	}
}

func TestCodexUnauthorized(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"secret-body"}`))
	}))
	t.Cleanup(srv.Close)
	file := filepath.Join(t.TempDir(), "auth.json")
	writeFile(t, file, `{"tokens":{"access_token":"opaque-token","account_id":"acct-1"}}`)
	got := (&Codex{Client: srv.Client(), Endpoint: srv.URL, AuthFile: file}).Fetch(t.Context())
	if got.Reason != "http 403" || strings.Contains(got.Reason, "secret-body") {
		t.Fatalf("%s", got.Reason)
	}
}

func TestCodexMalformed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`not-json`))
	}))
	t.Cleanup(srv.Close)
	file := filepath.Join(t.TempDir(), "auth.json")
	writeFile(t, file, `{"tokens":{"access_token":"opaque-token"}}`)
	got := (&Codex{Client: srv.Client(), Endpoint: srv.URL, AuthFile: file}).Fetch(t.Context())
	if got.Reason != "unexpected response" {
		t.Fatalf("%s", got.Reason)
	}
}

func TestCodexExpiredDoesNotCall(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	}))
	t.Cleanup(srv.Close)
	file := filepath.Join(t.TempDir(), "auth.json")
	tok := codexToken(time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC))
	writeFile(t, file, `{"tokens":{"access_token":"`+tok+`"}}`)
	got := (&Codex{
		Client:   srv.Client(),
		Endpoint: srv.URL,
		AuthFile: file,
		Now:      func() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) },
	}).Fetch(t.Context())
	if got.Reason != "expired token" || called {
		t.Fatalf("reason %s called %v", got.Reason, called)
	}
}

func TestUsageURLStripsUserinfoAndQuery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	writeFile(t, path, "chatgpt_base_url = \"https://user:pass@chatgpt.com/backend-api?token=x\"\n")
	got := usageURL(readChatGPTBase(path))
	if strings.Contains(got, "@") || strings.Contains(got, "?") || strings.Contains(got, "pass") || strings.Contains(got, "token") {
		t.Fatal("source contains userinfo or query")
	}
	if got != "https://chatgpt.com/backend-api/wham/usage" {
		t.Fatalf("%s", got)
	}
}

func TestUsageURL(t *testing.T) {
	if usageURL("") != codexUsageURL {
		t.Fatal(usageURL(""))
	}
	if usageURL("https://chatgpt.com/backend-api") != "https://chatgpt.com/backend-api/wham/usage" {
		t.Fatal(usageURL("https://chatgpt.com/backend-api"))
	}
	if usageURL("https://example.test") != "https://example.test/api/codex/usage" {
		t.Fatal(usageURL("https://example.test"))
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	writeFile(t, path, "# chatgpt_base_url = \"https://ignored.example\"\nchatgpt_base_url = \"https://chatgpt.com/backend-api\" # note\n")
	if readChatGPTBase(path) != "https://chatgpt.com/backend-api" {
		t.Fatalf("%q", readChatGPTBase(path))
	}
}

func codexToken(exp time.Time) string {
	return fakeJWT(map[string]any{"exp": exp.Unix()})
}

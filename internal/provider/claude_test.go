package provider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mariandotg/riserva/internal/quota"
)

func TestClaudeSuccess(t *testing.T) {
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		if r.Header.Get("anthropic-beta") != "oauth-2025-04-20" {
			t.Errorf("beta header: %s", r.Header.Get("anthropic-beta"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"five_hour": {"utilization": 12.5, "resets_at": "2026-12-01T03:00:00Z"},
			"seven_day": {"utilization": "nope", "resets_at": "2026-12-07T03:00:00Z"},
			"seven_day_oauth_apps": {"utilization": 4, "resets_at": "2026-12-07T03:00:00.5+00:00"},
			"seven_day_sonnet": {"utilization": 1, "resets_at": "2026-12-07T03:00:00Z"}
		}`))
	}))
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	file := filepath.Join(dir, "credentials.json")
	writeFile(t, file, `{"claudeAiOauth":{"accessToken":"file-token","expiresAt":1000}}`)
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	c := &Claude{
		Client:   srv.Client(),
		Endpoint: srv.URL,
		File:     file,
		Now:      func() time.Time { return now },
		Keychain: func(context.Context) ([]byte, error) {
			return []byte(`{"claudeAiOauth":{"accessToken":"keychain-token","expiresAt":"2026-12-01T00:00:00Z"}}`), nil
		},
	}
	got := c.Fetch(context.Background())
	if got.Status != quota.StatusOK {
		t.Fatalf("status %s reason %s", got.Status, got.Reason)
	}
	if auth != "Bearer keychain-token" {
		t.Fatalf("auth header used the wrong token")
	}
	if strings.Contains(mustJSON(t, got), "keychain-token") || strings.Contains(mustJSON(t, got), "file-token") {
		t.Fatal("report contains a token")
	}
	if len(got.Windows) != 3 || got.Windows[0].Name != "5h" || got.Windows[0].UsedPercent != 12.5 {
		t.Fatalf("windows: %+v", got.Windows)
	}
	if got.Windows[0].ResetsAt != "2026-12-01T03:00:00Z" {
		t.Fatalf("reset: %s", got.Windows[0].ResetsAt)
	}
	if got.Windows[1].Name != "7d" || got.Windows[1].UsedPercent != 4 {
		t.Fatalf("weekly fallback: %+v", got.Windows[1])
	}
	if got.Windows[2].Name != "7d-sonnet" || got.Windows[2].UsedPercent != 1 {
		t.Fatalf("sonnet: %+v", got.Windows[2])
	}
}

func TestClaudeMissingCreds(t *testing.T) {
	c := &Claude{
		File: filepath.Join(t.TempDir(), "missing.json"),
		Now:  func() time.Time { return time.Unix(0, 0) },
		Keychain: func(context.Context) ([]byte, error) {
			return nil, os.ErrNotExist
		},
	}
	got := c.Fetch(context.Background())
	if got.Status != quota.StatusUnknown || got.Reason != "no credentials" {
		t.Fatalf("%s %s", got.Status, got.Reason)
	}
}

func TestClaudeUnauthorized(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"super-secret-body","token":"sk-ant-secret"}`))
	}))
	t.Cleanup(srv.Close)
	file := filepath.Join(t.TempDir(), "credentials.json")
	writeFile(t, file, `{"claudeAiOauth":{"accessToken":"test-access-token"}}`)
	got := (&Claude{Client: srv.Client(), Endpoint: srv.URL, File: file}).Fetch(context.Background())
	if got.Status != quota.StatusUnknown || got.Reason != "http 401" {
		t.Fatalf("%s %s", got.Status, got.Reason)
	}
	if strings.Contains(got.Reason, "super-secret-body") || strings.Contains(got.Reason, "sk-ant-secret") {
		t.Fatal("reason contains the response body")
	}
}

func TestClaudeMalformed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"five_hour":`))
	}))
	t.Cleanup(srv.Close)
	file := filepath.Join(t.TempDir(), "credentials.json")
	writeFile(t, file, `{"accessToken":"test-access-token"}`)
	got := (&Claude{Client: srv.Client(), Endpoint: srv.URL, File: file}).Fetch(context.Background())
	if got.Status != quota.StatusUnknown || got.Reason != "unexpected response" {
		t.Fatalf("%s %s", got.Status, got.Reason)
	}
}

func TestClaudeExpiredFile(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	}))
	t.Cleanup(srv.Close)
	file := filepath.Join(t.TempDir(), "credentials.json")
	writeFile(t, file, `{"claudeAiOauth":{"accessToken":"stale","expiresAt":"2020-01-01T00:00:00Z"}}`)
	now := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	got := (&Claude{Client: srv.Client(), Endpoint: srv.URL, File: file, Now: func() time.Time { return now }}).Fetch(context.Background())
	if got.Reason != "expired token" || called {
		t.Fatalf("reason %s called %v", got.Reason, called)
	}
}

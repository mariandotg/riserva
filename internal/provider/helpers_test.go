package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mariandotg/riserva/internal/quota"
)

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func mustJSON(t *testing.T, report quota.Report) string {
	t.Helper()
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

type partialDeadlineBody struct{ sent bool }

func (b *partialDeadlineBody) Read(p []byte) (int, error) {
	if !b.sent && len(p) > 0 {
		b.sent = true
		p[0] = '{'
		return 1, nil
	}
	return 0, fmt.Errorf("read body: %w", context.DeadlineExceeded)
}

func (b *partialDeadlineBody) Close() error { return nil }

type okDoer struct{ body io.ReadCloser }

func (d okDoer) Do(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Body: d.body, Header: make(http.Header)}, nil
}

func TestDoGETBodyDeadlineIsTimeout(t *testing.T) {
	_, err := doGET(t.Context(), okDoer{body: &partialDeadlineBody{}}, "https://example.test/usage", nil)
	if reason(err) != "timeout" {
		t.Fatalf("reason %q", reason(err))
	}
}

func TestAdapterSourceStripsUserinfo(t *testing.T) {
	const secret = "https://user:pass@example.test/usage?token=x"
	const want = "https://example.test/usage"
	now := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	missing := filepath.Join(t.TempDir(), "missing.json")
	reports := []quota.Report{
		(&Claude{Endpoint: secret, File: missing, Now: clock}).Fetch(t.Context()),
		(&Codex{Endpoint: secret, AuthFile: missing, Now: clock}).Fetch(t.Context()),
		(&Cursor{Endpoint: secret, Now: clock}).Fetch(t.Context()),
	}
	for _, got := range reports {
		if got.Source != want {
			t.Fatalf("%s source", got.Provider)
		}
	}
}

func fakeJWT(claims map[string]any) string {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none"}`))
	payload, err := json.Marshal(claims)
	if err != nil {
		panic(err)
	}
	return header + "." + base64.RawURLEncoding.EncodeToString(payload) + ".sig"
}

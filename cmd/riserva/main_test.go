package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/mariandotg/riserva/internal/quota"
)

type fixed struct{ report quota.Report }

func (f fixed) Name() string                       { return f.report.Provider }
func (f fixed) Source() string                     { return f.report.Source }
func (f fixed) Fetch(context.Context) quota.Report { return f.report }

func TestStatusJSONExitZeroWhenOneProviderFails(t *testing.T) {
	at := time.Date(2026, 11, 30, 20, 0, 0, 0, time.UTC)
	load := func() []quota.Provider {
		return []quota.Provider{
			fixed{quota.OK("claude", "https://api.anthropic.com/api/oauth/usage", at, []quota.Window{{
				Name: "5h", UsedPercent: 12.5, ResetsAt: "2026-12-01T00:00:00Z",
			}})},
			fixed{quota.Unknown("codex", "http 401", "https://chatgpt.com/backend-api/wham/usage", at)},
			fixed{quota.Unknown("cursor", "no credentials", "https://cursor.com/api/usage-summary", at)},
		}
	}
	var stdout, stderr bytes.Buffer
	code := run([]string{"status", "--json"}, &stdout, &stderr, load)
	if code != 0 {
		t.Fatalf("exit %d stderr %s", code, stderr.String())
	}
	var snap quota.Snapshot
	if err := json.Unmarshal(stdout.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if len(snap.Providers) != 3 {
		t.Fatalf("%d providers", len(snap.Providers))
	}
	if snap.Providers[0].Status != "ok" || snap.Providers[1].Reason != "http 401" || snap.Providers[2].Reason != "no credentials" {
		t.Fatalf("%+v", snap.Providers)
	}
	if strings.Contains(stdout.String(), "token") {
		t.Fatal("json contains the word token")
	}

	stdout.Reset()
	code = run([]string{"status"}, &stdout, &stderr, load)
	if code != 0 {
		t.Fatalf("text exit %d", code)
	}
	lines := strings.Split(strings.TrimSuffix(stdout.String(), "\n"), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "claude  ok") || !strings.Contains(lines[1], "http 401") {
		t.Fatalf("lines: %#v", lines)
	}
}

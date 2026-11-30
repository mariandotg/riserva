package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mariandotg/riserva/internal/cache"
	"github.com/mariandotg/riserva/internal/quota"
)

type fixed struct{ report quota.Report }

func (f fixed) Name() string                       { return f.report.Provider }
func (f fixed) Source() string                     { return f.report.Source }
func (f fixed) Fetch(context.Context) quota.Report { return f.report }

type counting struct {
	n      *int
	report quota.Report
}

func (c counting) Name() string   { return c.report.Provider }
func (c counting) Source() string { return c.report.Source }
func (c counting) Fetch(context.Context) quota.Report {
	*c.n++
	return c.report
}

func TestStatusJSONExitZeroWhenOneProviderFails(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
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

func TestStatusCachePolicy(t *testing.T) {
	cases := []struct {
		name       string
		age        time.Duration
		live       bool
		missing    bool
		corrupt    bool
		allUnknown bool
		wantN      int
		want       string
	}{
		{name: "fresh", wantN: 0, want: "from-cache"},
		{name: "stale", age: 16 * time.Minute, wantN: 1, want: "from-live"},
		{name: "live", live: true, wantN: 1, want: "from-live"},
		{name: "missing", missing: true, wantN: 1, want: "from-live"},
		{name: "corrupt", corrupt: true, wantN: 1, want: "from-live"},
		{name: "all-unknown", allUnknown: true, wantN: 1, want: "from-live"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XDG_CACHE_HOME", t.TempDir())
			at := time.Now().Add(-tc.age).UTC().Truncate(time.Second)
			if !tc.missing {
				if tc.corrupt {
					path, err := cache.Path()
					if err != nil {
						t.Fatal(err)
					}
					if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
						t.Fatal(err)
					}
				} else if tc.allUnknown {
					if err := cache.Write(quota.Snapshot{Providers: []quota.Report{
						quota.Unknown("claude", "request failed", "from-cache", at),
						quota.Unknown("codex", "request failed", "from-cache", at),
					}}); err != nil {
						t.Fatal(err)
					}
				} else if err := cache.Write(quota.Snapshot{Providers: []quota.Report{
					quota.OK("claude", "from-cache", at, []quota.Window{{Name: "5h", UsedPercent: 5}}),
				}}); err != nil {
					t.Fatal(err)
				}
			}
			fetches := 0
			load := func() []quota.Provider {
				return []quota.Provider{counting{&fetches, quota.OK("claude", "from-live", time.Now(), []quota.Window{{Name: "5h", UsedPercent: 99}})}}
			}
			args := []string{"status", "--json"}
			if tc.live {
				args = append(args, "--live")
			}
			var stdout, stderr bytes.Buffer
			if code := run(args, &stdout, &stderr, load); code != 0 {
				t.Fatalf("exit %d stderr %s", code, stderr.String())
			}
			if fetches != tc.wantN {
				t.Fatalf("fetches %d", fetches)
			}
			if !strings.Contains(stdout.String(), tc.want) {
				t.Fatalf("stdout %s", stdout.String())
			}
			other := "from-live"
			if tc.want == "from-live" {
				other = "from-cache"
			}
			if strings.Contains(stdout.String(), other) {
				t.Fatalf("stdout has %s: %s", other, stdout.String())
			}
		})
	}
}

func TestFetchWritesCache(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", root)
	at := time.Date(2026, 11, 30, 20, 0, 0, 0, time.UTC)
	load := func() []quota.Provider {
		return []quota.Provider{
			fixed{quota.OK("claude", "https://api.anthropic.com/api/oauth/usage", at, []quota.Window{{
				Name: "5h", UsedPercent: 5, ResetsAt: "2026-12-01T00:00:00Z",
			}})},
			fixed{quota.Unknown("codex", "no credentials", "https://chatgpt.com/backend-api/wham/usage", at)},
		}
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{"fetch"}, &stdout, &stderr, load); code != 0 {
		t.Fatalf("exit %d stderr %s", code, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout %q", stdout.String())
	}
	path := filepath.Join(root, "riserva", "status.json")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("file mode %o", info.Mode().Perm())
	}
	dinfo, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if dinfo.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %o", dinfo.Mode().Perm())
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var snap quota.Snapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatal(err)
	}
	if snap.Providers[0].Status != "ok" || snap.Providers[1].Reason != "no credentials" {
		t.Fatalf("%+v", snap.Providers)
	}
}

func TestFetchExitWhenUnwritable(t *testing.T) {
	root := t.TempDir()
	blocker := filepath.Join(root, "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CACHE_HOME", blocker)
	load := func() []quota.Provider {
		return []quota.Provider{fixed{quota.Unknown("claude", "no credentials", "src", time.Now())}}
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{"fetch"}, &stdout, &stderr, load); code == 0 {
		t.Fatal("expected non-zero exit")
	}
	if stderr.Len() == 0 {
		t.Fatal("expected an error")
	}
}

func TestLineCommand(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	load := func() []quota.Provider {
		t.Fatal("line loaded providers")
		return nil
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{"line"}, &stdout, &stderr, load); code != 0 || stdout.String() != "riserva: no data\n" {
		t.Fatalf("missing code %d out %q err %q", code, stdout.String(), stderr.String())
	}

	path, err := cache.Path()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	if code := run([]string{"line"}, &stdout, &stderr, load); code != 0 || stdout.String() != "riserva: no data\n" {
		t.Fatalf("corrupt code %d out %q", code, stdout.String())
	}

	at := time.Now().UTC().Truncate(time.Second)
	if err := cache.Write(quota.Snapshot{Providers: []quota.Report{
		quota.OK("claude", "from-cache", at, []quota.Window{{
			Name: "5h", UsedPercent: 5, ResetsAt: at.Add(4 * time.Hour).Format(time.RFC3339),
		}}),
	}}); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	if code := run([]string{"line"}, &stdout, &stderr, load); code != 0 {
		t.Fatalf("fresh exit %d", code)
	}
	if strings.Contains(stdout.String(), "(stale)") || !strings.Contains(stdout.String(), "claude 5%") {
		t.Fatalf("fresh %q", stdout.String())
	}

	staleAt := time.Now().Add(-20 * time.Minute).UTC().Truncate(time.Second)
	if err := cache.Write(quota.Snapshot{Providers: []quota.Report{
		quota.OK("claude", "from-cache", staleAt, []quota.Window{{Name: "5h", UsedPercent: 5}}),
	}}); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	if code := run([]string{"line"}, &stdout, &stderr, load); code != 0 || !strings.HasSuffix(stdout.String(), " (stale)\n") {
		t.Fatalf("stale code %d out %q", code, stdout.String())
	}
}

package cache

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mariandotg/riserva/internal/quota"
)

type fixed struct{ report quota.Report }

func (f fixed) Name() string                       { return f.report.Provider }
func (f fixed) Source() string                     { return f.report.Source }
func (f fixed) Fetch(context.Context) quota.Report { return f.report }

func sample(tag string, at time.Time) quota.Snapshot {
	return quota.Snapshot{Providers: []quota.Report{
		quota.OK("claude", tag, at, []quota.Window{{
			Name: "5h", UsedPercent: 5, ResetsAt: at.Add(4 * time.Hour).Format(time.RFC3339),
		}}),
		quota.Unknown("codex", "no credentials", "codex-source", at),
	}}
}

func TestPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", "")
	got, err := Path()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(home, ".cache", "riserva", "status.json")
	if got != want {
		t.Fatalf("path %s", got)
	}

	xdg := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", xdg)
	got, err = Path()
	if err != nil {
		t.Fatal(err)
	}
	want = filepath.Join(xdg, "riserva", "status.json")
	if got != want {
		t.Fatalf("xdg path %s", got)
	}
}

func TestWriteMode(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", root)
	dir := filepath.Join(root, "riserva")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 11, 30, 20, 0, 0, 0, time.UTC)
	snap := sample("from-cache", at)
	if err := Write(snap); err != nil {
		t.Fatal(err)
	}
	path, err := Path()
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("file mode %o", info.Mode().Perm())
	}
	dinfo, err := os.Stat(dir)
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
	want, err := snap.JSON()
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != string(want) {
		t.Fatalf("cache json:\n%s", raw)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "status.json" {
		t.Fatalf("dir entries: %v", entries)
	}
}

func TestWriteAtomic(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	const n = 64 * 1024
	at := time.Now().UTC().Truncate(time.Second)
	makeSnap := func(tag string) quota.Snapshot {
		snap := sample(strings.Repeat(tag, n), at)
		return snap
	}
	a := makeSnap("a")
	b := makeSnap("b")
	if err := Write(a); err != nil {
		t.Fatal(err)
	}
	path, err := Path()
	if err != nil {
		t.Fatal(err)
	}
	errc := make(chan error, 1)
	var wg sync.WaitGroup
	stop := make(chan struct{})
	reader := func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				if os.IsNotExist(err) {
					continue
				}
				select {
				case errc <- err:
				default:
				}
				return
			}
			var snap quota.Snapshot
			if err := json.Unmarshal(raw, &snap); err != nil {
				select {
				case errc <- err:
				default:
				}
				return
			}
			if len(snap.Providers) == 0 {
				select {
				case errc <- os.ErrInvalid:
				default:
				}
				return
			}
			src := snap.Providers[0].Source
			if src != strings.Repeat("a", n) && src != strings.Repeat("b", n) {
				select {
				case errc <- os.ErrInvalid:
				default:
				}
				return
			}
		}
	}
	for range 4 {
		wg.Add(1)
		go reader()
	}
	for i := range 40 {
		var err error
		if i%2 == 0 {
			err = Write(a)
		} else {
			err = Write(b)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	wg.Wait()
	select {
	case err := <-errc:
		t.Fatal(err)
	default:
	}
}

func TestLoadAllUnknownGoesLive(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	at := time.Now().UTC().Truncate(time.Second)
	offline := quota.Snapshot{Providers: []quota.Report{
		quota.Unknown("claude", "request failed", "from-cache", at),
		quota.Unknown("codex", "request failed", "from-cache", at),
	}}
	if err := Write(offline); err != nil {
		t.Fatal(err)
	}
	if got := Show(at); got != "claude ? · codex ?\n" {
		t.Fatalf("line %q", got)
	}
	live := quota.OK("claude", "from-live", at, []quota.Window{{Name: "5h", UsedPercent: 9}})
	got := Load(context.Background(), false, func() []quota.Provider {
		return []quota.Provider{fixed{live}}
	})
	if got.Providers[0].Source != "from-live" {
		t.Fatalf("served all-unknown cache: %+v", got.Providers)
	}

	if err := Write(sample("from-cache", at)); err != nil {
		t.Fatal(err)
	}
	got = Load(context.Background(), false, func() []quota.Provider {
		return []quota.Provider{fixed{live}}
	})
	if got.Providers[0].Source != "from-cache" {
		t.Fatalf("mixed cache: %+v", got.Providers[0])
	}
}

func TestShowCacheStates(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	now := time.Date(2026, 11, 30, 20, 0, 0, 0, time.UTC)

	if got := Show(now); got != "riserva: no data\n" {
		t.Fatalf("missing: %q", got)
	}

	path, err := Path()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := Show(now); got != "riserva: no data\n" {
		t.Fatalf("corrupt: %q", got)
	}

	raw := []byte(`{
  "token": "super-secret-token-value",
  "providers": [
    {
      "provider": "claude",
      "status": "ok",
      "windows": [{"name": "5h", "used_percent": 5, "resets_at": "2026-12-01T00:00:00Z", "extra": 1}],
      "fetched_at": "2026-11-30T20:00:00Z",
      "access_token": "super-secret-token-value"
    },
    {
      "provider": "cursor",
      "status": "unknown",
      "windows": [],
      "fetched_at": "2026-11-30T20:00:00Z",
      "reason": "no credentials"
    }
  ]
}`)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	got := Show(now)
	want := "claude 5% ↻4h · cursor ?\n"
	if got != want {
		t.Fatalf("partial: %q", got)
	}
	if strings.Contains(got, "super-secret-token-value") || strings.Contains(got, "token") {
		t.Fatalf("line leaked cache fields: %q", got)
	}

	stale := sample("from-cache", now.Add(-20*time.Minute))
	if err := Write(stale); err != nil {
		t.Fatal(err)
	}
	got = Show(now)
	if !strings.HasSuffix(got, " (stale)\n") {
		t.Fatalf("stale: %q", got)
	}
	if !strings.Contains(got, "claude 5%") || !strings.Contains(got, "codex ?") {
		t.Fatalf("stale line: %q", got)
	}
	if strings.Contains(got, "↻-") {
		t.Fatalf("negative reset: %q", got)
	}
}

func TestShowWarmUnder5ms(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	now := time.Now().UTC().Truncate(time.Second)
	if err := Write(sample("warm", now)); err != nil {
		t.Fatal(err)
	}
	if Show(now) == "" {
		t.Fatal("empty line")
	}
	const n = 30
	start := time.Now()
	for range n {
		if !strings.Contains(Show(now), "claude") {
			t.Fatal("unexpected line")
		}
	}
	avg := time.Since(start) / n
	t.Logf("warm line average %s", avg)
	if avg >= 5*time.Millisecond {
		t.Fatalf("average %s, want under 5ms", avg)
	}
}

func BenchmarkShowWarm(b *testing.B) {
	b.Setenv("XDG_CACHE_HOME", b.TempDir())
	now := time.Now().UTC().Truncate(time.Second)
	if err := Write(sample("warm", now)); err != nil {
		b.Fatal(err)
	}
	Show(now)
	b.ResetTimer()
	for range b.N {
		Show(now)
	}
}

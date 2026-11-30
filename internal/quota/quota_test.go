package quota

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

type fixed struct{ report Report }

func (f fixed) Name() string                 { return f.report.Provider }
func (f fixed) Source() string               { return f.report.Source }
func (f fixed) Fetch(context.Context) Report { return f.report }

type blocker struct{}

func (blocker) Name() string   { return "slow" }
func (blocker) Source() string { return "slow-source" }

func (blocker) Fetch(ctx context.Context) Report {
	<-ctx.Done()
	return Unknown("slow", "timeout", "slow-source", time.Unix(0, 0).UTC())
}

func TestJSONShape(t *testing.T) {
	at := time.Date(2026, 11, 30, 20, 0, 0, 0, time.UTC)
	snap := Snapshot{Providers: []Report{
		OK("claude", "https://api.anthropic.com/api/oauth/usage", at, []Window{{
			Name: "5h", UsedPercent: 12.5, ResetsAt: "2026-12-01T00:00:00Z",
		}}),
		Unknown("codex", "no credentials", "https://chatgpt.com/backend-api/wham/usage", at),
		OK("cursor", "https://cursor.com/api/usage-summary", at, []Window{{
			Name: "plan", UsedPercent: 40, ResetsAt: "2026-12-15T00:00:00Z",
		}}),
	}}
	raw, err := snap.JSON()
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Providers []struct {
			Provider string `json:"provider"`
			Status   string `json:"status"`
			Windows  []struct {
				Name        string  `json:"name"`
				UsedPercent float64 `json:"used_percent"`
				ResetsAt    string  `json:"resets_at"`
			} `json:"windows"`
			Source    string `json:"source"`
			FetchedAt string `json:"fetched_at"`
			Reason    string `json:"reason"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Providers) != 3 {
		t.Fatalf("providers: %d", len(doc.Providers))
	}
	want := []string{"claude", "codex", "cursor"}
	for i, name := range want {
		if doc.Providers[i].Provider != name {
			t.Fatalf("provider %d: %s", i, doc.Providers[i].Provider)
		}
		if _, err := time.Parse(time.RFC3339, doc.Providers[i].FetchedAt); err != nil {
			t.Fatalf("fetched_at: %v", err)
		}
		if doc.Providers[i].Source == "" {
			t.Fatalf("%s source empty", name)
		}
	}
	if doc.Providers[0].Status != StatusOK || doc.Providers[0].Windows[0].UsedPercent != 12.5 {
		t.Fatalf("claude: %+v", doc.Providers[0])
	}
	if doc.Providers[0].Windows[0].ResetsAt != "2026-12-01T00:00:00Z" {
		t.Fatalf("resets_at: %s", doc.Providers[0].Windows[0].ResetsAt)
	}
	if doc.Providers[1].Status != StatusUnknown || doc.Providers[1].Reason != "no credentials" {
		t.Fatalf("codex: %+v", doc.Providers[1])
	}
	if len(doc.Providers[1].Windows) != 0 {
		t.Fatalf("unknown windows: %+v", doc.Providers[1].Windows)
	}
	text := snap.Text()
	if text != "claude  ok  5h 12.5% resets 2026-12-01T00:00:00Z\ncodex  unknown  no credentials\ncursor  ok  plan 40% resets 2026-12-15T00:00:00Z\n" {
		t.Fatalf("text:\n%s", text)
	}
}

type ignoreCtx struct{ block <-chan struct{} }

func (ignoreCtx) Name() string   { return "stuck" }
func (ignoreCtx) Source() string { return "src" }

func (p ignoreCtx) Fetch(context.Context) Report {
	<-p.block
	return OK("stuck", "src", time.Unix(0, 0).UTC(), []Window{{Name: "5h", UsedPercent: 1}})
}

func TestCollectReturnsWhenProviderIgnoresCtx(t *testing.T) {
	release := make(chan struct{})
	at := time.Date(2026, 11, 30, 20, 0, 0, 0, time.UTC)
	fast := fixed{OK("claude", "src", at, []Window{{Name: "5h", UsedPercent: 1}})}
	done := make(chan Snapshot, 1)
	go func() {
		done <- Collect(context.Background(), 40*time.Millisecond, []Provider{ignoreCtx{release}, fast})
	}()
	select {
	case snap := <-done:
		close(release)
		got := snap.Providers[0]
		if got.Provider != "stuck" || got.Source != "src" || got.Status != StatusUnknown || got.Reason != "timeout" {
			t.Fatalf("stuck: %+v", got)
		}
		if len(snap.Providers[0].Windows) != 0 || snap.Providers[1].Status != StatusOK {
			t.Fatalf("%+v", snap.Providers)
		}
	case <-time.After(time.Second):
		close(release)
		t.Fatal("collect blocked on a provider that ignores ctx")
	}
}

func TestCollectTimeoutDoesNotBlockSibling(t *testing.T) {
	at := time.Date(2026, 11, 30, 20, 0, 0, 0, time.UTC)
	fast := fixed{OK("claude", "src", at, []Window{{Name: "5h", UsedPercent: 1}})}
	start := time.Now()
	snap := Collect(context.Background(), 80*time.Millisecond, []Provider{blocker{}, fast})
	elapsed := time.Since(start)
	if elapsed > time.Second {
		t.Fatalf("collect took %s", elapsed)
	}
	if snap.Providers[0].Reason != "timeout" || snap.Providers[1].Status != StatusOK {
		t.Fatalf("%+v", snap.Providers)
	}
}

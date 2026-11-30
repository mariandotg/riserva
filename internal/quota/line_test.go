package quota

import (
	"testing"
	"time"
)

func TestLineFormat(t *testing.T) {
	now := time.Date(2026, 11, 30, 20, 0, 0, 0, time.UTC)
	snap := Snapshot{Providers: []Report{
		{
			Provider: "claude", Status: StatusOK, FetchedAt: "2026-11-30T20:00:00Z",
			Windows: []Window{
				{Name: "5h", UsedPercent: 5, ResetsAt: "2026-12-01T00:00:00Z"},
				{Name: "7d", UsedPercent: 1, ResetsAt: "2026-12-07T20:00:00Z"},
			},
		},
		{
			Provider: "codex", Status: StatusOK, FetchedAt: "2026-11-30T20:00:00Z",
			Windows: []Window{
				{Name: "5h", UsedPercent: 10, ResetsAt: "2026-11-30T21:00:00Z"},
				{Name: "7d", UsedPercent: 82, ResetsAt: "2026-11-30T21:00:00Z"},
			},
		},
		{
			Provider: "cursor", Status: StatusOK, FetchedAt: "2026-11-30T20:00:00Z",
			Windows: []Window{{Name: "plan", UsedPercent: 45, ResetsAt: "2026-11-30T21:00:00Z"}},
		},
	}}
	got := snap.Line(now)
	want := "claude 5% ↻4h · codex 82% ↻1h · cursor 45% ↻1h"
	if got != want {
		t.Fatalf("line:\n%s", got)
	}
}

func TestLineUnknownAndResetEdges(t *testing.T) {
	now := time.Date(2026, 11, 30, 20, 0, 0, 0, time.UTC)
	snap := Snapshot{Providers: []Report{
		{Provider: "claude", Status: StatusOK, Windows: []Window{{Name: "5h", UsedPercent: 12.5}}},
		{Provider: "codex", Status: StatusUnknown, Reason: "no credentials"},
		{Provider: "cursor", Status: StatusOK, Windows: []Window{{
			Name: "plan", UsedPercent: 9, ResetsAt: "2026-11-30T19:00:00Z",
		}}},
		{Provider: "", Status: StatusOK, Windows: []Window{{Name: "skip", UsedPercent: 99}}},
	}}
	got := snap.Line(now)
	want := "claude 12.5% · codex ? · cursor 9%"
	if got != want {
		t.Fatalf("line:\n%s", got)
	}

	offset := Snapshot{Providers: []Report{{
		Provider: "claude", Status: StatusOK,
		Windows: []Window{{Name: "5h", UsedPercent: 5, ResetsAt: "2026-12-01T01:00:00+01:00"}},
	}}}
	if got := offset.Line(now); got != "claude 5% ↻4h" {
		t.Fatalf("offset: %s", got)
	}

	soon := Snapshot{Providers: []Report{{
		Provider: "claude", Status: StatusOK,
		Windows: []Window{{Name: "5h", UsedPercent: 5, ResetsAt: now.Add(200 * time.Millisecond).Format(time.RFC3339Nano)}},
	}}}
	if got := soon.Line(now); got != "claude 5%" {
		t.Fatalf("subsecond: %s", got)
	}

	minutes := Snapshot{Providers: []Report{{
		Provider: "claude", Status: StatusOK,
		Windows: []Window{{Name: "5h", UsedPercent: 5, ResetsAt: now.Add(90 * time.Minute).Format(time.RFC3339)}},
	}}}
	if got := minutes.Line(now); got != "claude 5% ↻1h" {
		t.Fatalf("90m: %s", got)
	}

	secs := Snapshot{Providers: []Report{{
		Provider: "claude", Status: StatusOK,
		Windows: []Window{{Name: "5h", UsedPercent: 5, ResetsAt: now.Add(45 * time.Second).Format(time.RFC3339)}},
	}}}
	if got := secs.Line(now); got != "claude 5% ↻45s" {
		t.Fatalf("45s: %s", got)
	}

	days := Snapshot{Providers: []Report{{
		Provider: "claude", Status: StatusOK,
		Windows: []Window{{Name: "7d", UsedPercent: 5, ResetsAt: now.Add(36 * time.Hour).Format(time.RFC3339)}},
	}}}
	if got := days.Line(now); got != "claude 5% ↻1d" {
		t.Fatalf("36h: %s", got)
	}

	tie := Snapshot{Providers: []Report{{
		Provider: "claude", Status: StatusOK,
		Windows: []Window{
			{Name: "5h", UsedPercent: 40, ResetsAt: now.Add(2 * time.Hour).Format(time.RFC3339)},
			{Name: "7d", UsedPercent: 40, ResetsAt: now.Add(5 * time.Hour).Format(time.RFC3339)},
		},
	}}}
	if got := tie.Line(now); got != "claude 40% ↻2h" {
		t.Fatalf("tie: %s", got)
	}

	blankStatus := Snapshot{Providers: []Report{{
		Provider: "claude",
		Windows:  []Window{{Name: "5h", UsedPercent: 3, ResetsAt: now.Add(30 * time.Minute).Format(time.RFC3339)}},
	}}}
	if got := blankStatus.Line(now); got != "claude 3% ↻30m" {
		t.Fatalf("blank status: %s", got)
	}
}

func TestFresh(t *testing.T) {
	now := time.Date(2026, 11, 30, 20, 0, 0, 0, time.UTC)
	at := func(d time.Duration) Snapshot {
		return Snapshot{Providers: []Report{
			OK("claude", "s", now.Add(d), []Window{{Name: "5h", UsedPercent: 1}}),
		}}
	}
	if !at(-FreshFor).Fresh(now) {
		t.Fatal("exactly 15m should be fresh")
	}
	if at(-FreshFor - time.Second).Fresh(now) {
		t.Fatal("15m1s should be stale")
	}
	if !at(time.Minute).Fresh(now) {
		t.Fatal("future fetched_at should be fresh")
	}
	missing := at(0)
	missing.Providers[0].FetchedAt = ""
	if missing.Fresh(now) {
		t.Fatal("missing fetched_at should be stale")
	}
	if (Snapshot{}).Fresh(now) {
		t.Fatal("empty snapshot should be stale")
	}
	mixed := Snapshot{Providers: []Report{
		OK("claude", "s", now.Add(-time.Minute), []Window{{Name: "5h", UsedPercent: 1}}),
		OK("codex", "s", now.Add(-20*time.Minute), []Window{{Name: "5h", UsedPercent: 1}}),
	}}
	if mixed.Fresh(now) {
		t.Fatal("oldest fetched_at should decide")
	}
}

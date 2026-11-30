package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/mariandotg/riserva/internal/cache"
	"github.com/mariandotg/riserva/internal/quota"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

type fixed struct{ report quota.Report }

func (f fixed) Name() string                       { return f.report.Provider }
func (f fixed) Source() string                     { return f.report.Source }
func (f fixed) Fetch(context.Context) quota.Report { return f.report }

func TestGetQuotaRoundTrip(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	at := time.Date(2026, 11, 30, 20, 0, 0, 0, time.UTC)
	providers := []quota.Provider{
		fixed{quota.OK("claude", "https://api.anthropic.com/api/oauth/usage", at, []quota.Window{{
			Name: "5h", UsedPercent: 10, ResetsAt: "2026-12-01T00:00:00Z",
		}})},
		fixed{quota.Unknown("codex", "no credentials", "https://chatgpt.com/backend-api/wham/usage", at)},
		fixed{quota.OK("cursor", "https://cursor.com/api/usage-summary", at, []quota.Window{{
			Name: "plan", UsedPercent: 20, ResetsAt: "2026-12-15T00:00:00Z",
		}})},
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	clientTransport, serverTransport := sdkmcp.NewInMemoryTransports()
	errc := make(chan error, 1)
	go func() {
		errc <- NewServer(providers).Run(ctx, serverTransport)
	}()

	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "riserva-test", Version: "v1"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("initialize: %v", err)
	}
	defer session.Close()

	res, err := session.CallTool(ctx, &sdkmcp.CallToolParams{Name: "get_quota"})
	if err != nil {
		t.Fatalf("tools/call: %v", err)
	}
	if res.IsError {
		t.Fatal("tool returned an error")
	}
	if len(res.Content) == 0 {
		t.Fatal("empty tool result")
	}
	text, ok := res.Content[0].(*sdkmcp.TextContent)
	if !ok {
		t.Fatalf("content type %T", res.Content[0])
	}
	var snap quota.Snapshot
	if err := json.Unmarshal([]byte(text.Text), &snap); err != nil {
		t.Fatal(err)
	}
	if len(snap.Providers) != 3 || snap.Providers[0].Provider != "claude" || snap.Providers[1].Reason != "no credentials" {
		t.Fatalf("%+v", snap.Providers)
	}
	if snap.Providers[2].Windows[0].UsedPercent != 20 {
		t.Fatalf("cursor window: %+v", snap.Providers[2].Windows)
	}
}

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

func TestGetQuotaUsesFreshCacheUnlessLive(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	at := time.Now().UTC().Truncate(time.Second)
	if err := cache.Write(quota.Snapshot{Providers: []quota.Report{
		quota.OK("claude", "from-cache", at, []quota.Window{{Name: "5h", UsedPercent: 5}}),
	}}); err != nil {
		t.Fatal(err)
	}
	fetches := 0
	providers := []quota.Provider{counting{&fetches, quota.OK("claude", "from-live", at, []quota.Window{{Name: "5h", UsedPercent: 99}})}}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	clientTransport, serverTransport := sdkmcp.NewInMemoryTransports()
	errc := make(chan error, 1)
	go func() {
		errc <- NewServer(providers).Run(ctx, serverTransport)
	}()
	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "riserva-test", Version: "v1"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	res, err := session.CallTool(ctx, &sdkmcp.CallToolParams{Name: "get_quota"})
	if err != nil {
		t.Fatal(err)
	}
	text := res.Content[0].(*sdkmcp.TextContent).Text
	if fetches != 0 || !strings.Contains(text, "from-cache") {
		t.Fatalf("fetches %d text %s", fetches, text)
	}

	res, err = session.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "get_quota",
		Arguments: map[string]any{"live": true},
	})
	if err != nil {
		t.Fatal(err)
	}
	text = res.Content[0].(*sdkmcp.TextContent).Text
	if fetches != 1 || !strings.Contains(text, "from-live") {
		t.Fatalf("live fetches %d text %s", fetches, text)
	}
}

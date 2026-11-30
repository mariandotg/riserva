package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"runtime"
	"time"

	"github.com/mariandotg/riserva/internal/quota"
)

const claudeUsageURL = "https://api.anthropic.com/api/oauth/usage"

// Claude reads the Claude Code OAuth token and GET /api/oauth/usage.
// shortcut: v1 does not refresh expired OAuth tokens, re-login with the Claude CLI.
type Claude struct {
	Client   doer
	Endpoint string
	File     string
	Keychain func(ctx context.Context) ([]byte, error)
	Now      func() time.Time
}

func NewClaude() *Claude {
	c := &Claude{File: homeJoin(".claude", ".credentials.json")}
	if runtime.GOOS == "darwin" {
		c.Keychain = func(ctx context.Context) ([]byte, error) {
			return readKeychain(ctx, "Claude Code-credentials", "")
		}
	}
	return c
}

func (c *Claude) now() time.Time {
	if c != nil && c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Claude) endpoint() string {
	if c != nil && c.Endpoint != "" {
		return c.Endpoint
	}
	return claudeUsageURL
}

func (c *Claude) Name() string { return "claude" }

func (c *Claude) Source() string { return sourceURL(c.endpoint()) }

func (c *Claude) Fetch(ctx context.Context) quota.Report {
	now := c.now()
	source := c.Source()
	token, err := c.token(ctx, now)
	if err != nil {
		return quota.Unknown(c.Name(), reason(err), source, now)
	}
	header := make(http.Header)
	header.Set("Accept", "application/json")
	header.Set("Content-Type", "application/json")
	header.Set("Authorization", "Bearer "+token)
	header.Set("anthropic-beta", "oauth-2025-04-20")
	header.Set("User-Agent", "claude-cli/1.0.0 (external, cli)")
	body, err := doGET(ctx, c.Client, source, header)
	if err != nil {
		return quota.Unknown(c.Name(), reason(err), source, now)
	}
	windows, err := claudeWindows(body)
	if err != nil {
		return quota.Unknown(c.Name(), reason(err), source, now)
	}
	return quota.OK(c.Name(), source, now, windows)
}

type storedToken struct {
	access    string
	expiresAt time.Time
}

func (c *Claude) token(ctx context.Context, now time.Time) (string, error) {
	var tokens []storedToken
	if c.Keychain != nil {
		raw, err := c.Keychain(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return "", errTimeout
			}
		} else if tok, ok := parseClaudeCreds(raw); ok {
			tokens = append(tokens, tok)
		}
	}
	if c.File != "" {
		raw, err := os.ReadFile(c.File)
		if err != nil {
			if len(tokens) == 0 && !os.IsNotExist(err) {
				return "", errUnreadable
			}
		} else if tok, ok := parseClaudeCreds(raw); ok {
			tokens = append(tokens, tok)
		} else if len(tokens) == 0 {
			return "", errUnreadable
		}
	}
	return pickToken(tokens, now)
}

// pickToken prefers the first unexpired token. Keychain is appended before the file.
func pickToken(tokens []storedToken, now time.Time) (string, error) {
	expired := false
	for _, tok := range tokens {
		if tok.access == "" {
			continue
		}
		if !tok.expiresAt.IsZero() && !tok.expiresAt.After(now) {
			expired = true
			continue
		}
		return tok.access, nil
	}
	if expired {
		return "", errExpired
	}
	return "", errNoCreds
}

func parseClaudeCreds(raw []byte) (storedToken, bool) {
	var body struct {
		AccessToken   string `json:"accessToken"`
		ExpiresAt     stamp  `json:"expiresAt"`
		ClaudeAiOauth *struct {
			AccessToken string `json:"accessToken"`
			ExpiresAt   stamp  `json:"expiresAt"`
		} `json:"claudeAiOauth"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return storedToken{}, false
	}
	tok := storedToken{access: body.AccessToken, expiresAt: expiryTime(body.ExpiresAt.S)}
	if body.ClaudeAiOauth != nil && body.ClaudeAiOauth.AccessToken != "" {
		tok = storedToken{
			access:    body.ClaudeAiOauth.AccessToken,
			expiresAt: expiryTime(body.ClaudeAiOauth.ExpiresAt.S),
		}
	}
	if tok.access == "" {
		return storedToken{}, false
	}
	return tok, true
}

func expiryTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

func claudeWindows(body []byte) ([]quota.Window, error) {
	var payload struct {
		FiveHour          *claudeWindow `json:"five_hour"`
		SevenDay          *claudeWindow `json:"seven_day"`
		SevenDayOAuthApps *claudeWindow `json:"seven_day_oauth_apps"`
		SevenDaySonnet    *claudeWindow `json:"seven_day_sonnet"`
		SevenDayOpus      *claudeWindow `json:"seven_day_opus"`
		SevenDayRoutines  *claudeWindow `json:"seven_day_routines"`
	}
	if json.Unmarshal(body, &payload) != nil {
		return nil, errUnexpected
	}
	var windows []quota.Window
	if w, ok := payload.FiveHour.window("5h"); ok {
		windows = append(windows, w)
	}
	weekly, ok := payload.SevenDay.window("7d")
	if !ok {
		weekly, ok = payload.SevenDayOAuthApps.window("7d")
	}
	if ok {
		windows = append(windows, weekly)
	}
	if w, ok := payload.SevenDaySonnet.window("7d-sonnet"); ok {
		windows = append(windows, w)
	}
	if w, ok := payload.SevenDayOpus.window("7d-opus"); ok {
		windows = append(windows, w)
	}
	if w, ok := payload.SevenDayRoutines.window("7d-routines"); ok {
		windows = append(windows, w)
	}
	if len(windows) == 0 {
		return nil, errUnexpected
	}
	return windows, nil
}

type claudeWindow struct {
	Utilization num   `json:"utilization"`
	ResetsAt    stamp `json:"resets_at"`
}

func (w *claudeWindow) window(name string) (quota.Window, bool) {
	if w == nil || w.Utilization.V == nil {
		return quota.Window{}, false
	}
	return quota.Window{Name: name, UsedPercent: *w.Utilization.V, ResetsAt: w.ResetsAt.S}, true
}

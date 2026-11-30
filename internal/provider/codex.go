package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mariandotg/riserva/internal/quota"
)

const codexUsageURL = "https://chatgpt.com/backend-api/wham/usage"

// Codex reads ~/.codex/auth.json (or $CODEX_HOME) and GET .../wham/usage.
// shortcut: v1 does not refresh expired OAuth tokens, re-login with the Codex CLI.
type Codex struct {
	Client   doer
	Endpoint string
	AuthFile string
	Now      func() time.Time
}

func NewCodex() *Codex {
	dir := os.Getenv("CODEX_HOME")
	if dir == "" {
		dir = homeJoin(".codex")
	}
	return &Codex{
		AuthFile: filepath.Join(dir, "auth.json"),
		Endpoint: usageURL(readChatGPTBase(filepath.Join(dir, "config.toml"))),
	}
}

func (c *Codex) now() time.Time {
	if c != nil && c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Codex) endpoint() string {
	if c != nil && c.Endpoint != "" {
		return c.Endpoint
	}
	return codexUsageURL
}

func (c *Codex) Name() string { return "codex" }

func (c *Codex) Source() string { return sourceURL(c.endpoint()) }

func (c *Codex) Fetch(ctx context.Context) quota.Report {
	now := c.now()
	source := c.Source()
	access, account, err := c.creds(now)
	if err != nil {
		return quota.Unknown(c.Name(), reason(err), source, now)
	}
	header := make(http.Header)
	header.Set("Accept", "application/json")
	header.Set("Authorization", "Bearer "+access)
	header.Set("User-Agent", "codex-cli")
	if account != "" {
		header.Set("ChatGPT-Account-Id", account)
	}
	body, err := doGET(ctx, c.Client, source, header)
	if err != nil {
		return quota.Unknown(c.Name(), reason(err), source, now)
	}
	windows, err := codexWindows(body)
	if err != nil {
		return quota.Unknown(c.Name(), reason(err), source, now)
	}
	return quota.OK(c.Name(), source, now, windows)
}

func (c *Codex) creds(now time.Time) (string, string, error) {
	raw, err := os.ReadFile(c.AuthFile)
	if err != nil {
		if os.IsNotExist(err) {
			return "", "", errNoCreds
		}
		return "", "", errUnreadable
	}
	var body struct {
		Tokens struct {
			AccessToken string `json:"access_token"`
			AccountID   string `json:"account_id"`
		} `json:"tokens"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return "", "", errUnreadable
	}
	access := strings.TrimSpace(body.Tokens.AccessToken)
	if access == "" {
		return "", "", errNoCreds
	}
	if exp, ok := jwtExpiry(access); ok && !exp.After(now) {
		return "", "", errExpired
	}
	return access, strings.TrimSpace(body.Tokens.AccountID), nil
}

func jwtExpiry(token string) (time.Time, bool) {
	payload, ok := jwtPayload(token)
	if !ok {
		return time.Time{}, false
	}
	var claims struct {
		Exp float64 `json:"exp"`
	}
	if json.Unmarshal(payload, &claims) != nil || claims.Exp == 0 {
		return time.Time{}, false
	}
	return time.Unix(int64(claims.Exp), 0), true
}

func jwtPayload(token string) ([]byte, bool) {
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return nil, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		payload, err = base64.URLEncoding.DecodeString(parts[1])
		if err != nil {
			return nil, false
		}
	}
	return payload, true
}

func codexWindows(body []byte) ([]quota.Window, error) {
	var payload struct {
		RateLimit struct {
			Primary   *codexWindow `json:"primary_window"`
			Secondary *codexWindow `json:"secondary_window"`
		} `json:"rate_limit"`
	}
	if json.Unmarshal(body, &payload) != nil {
		return nil, errUnexpected
	}
	var windows []quota.Window
	if w, ok := payload.RateLimit.Primary.window("primary"); ok {
		windows = append(windows, w)
	}
	if w, ok := payload.RateLimit.Secondary.window("secondary"); ok {
		windows = append(windows, w)
	}
	if len(windows) == 0 {
		return nil, errUnexpected
	}
	return windows, nil
}

type codexWindow struct {
	UsedPercent        num `json:"used_percent"`
	ResetAt            num `json:"reset_at"`
	LimitWindowSeconds num `json:"limit_window_seconds"`
}

func (w *codexWindow) window(fallback string) (quota.Window, bool) {
	if w == nil || w.UsedPercent.V == nil {
		return quota.Window{}, false
	}
	name := fallback
	if w.LimitWindowSeconds.V != nil {
		switch int(*w.LimitWindowSeconds.V) {
		case 18000:
			name = "5h"
		case 604800:
			name = "7d"
		case 2592000:
			name = "30d"
		}
	}
	out := quota.Window{Name: name, UsedPercent: *w.UsedPercent.V}
	if w.ResetAt.V != nil {
		out.ResetsAt = formatUnix(*w.ResetAt.V)
	}
	return out, true
}

// usageURL turns Codex's chatgpt_base_url into the usage endpoint the CLI calls.
func usageURL(base string) string {
	base = strings.TrimRight(sourceURL(base), "/")
	switch {
	case base == "":
		return codexUsageURL
	case strings.Contains(base, "/wham/usage"), strings.Contains(base, "/api/codex/usage"):
		return base
	case strings.Contains(base, "/backend-api"):
		return base + "/wham/usage"
	default:
		return base + "/api/codex/usage"
	}
}

func readChatGPTBase(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "#") || !strings.HasPrefix(trim, "chatgpt_base_url") {
			continue
		}
		_, rest, ok := strings.Cut(trim, "=")
		if !ok {
			continue
		}
		v := strings.TrimSpace(rest)
		if i := strings.Index(v, " #"); i >= 0 {
			v = strings.TrimSpace(v[:i])
		}
		v = strings.Trim(v, `"'`)
		if v != "" {
			return v
		}
	}
	return ""
}

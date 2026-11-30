# riserva

CLI and MCP server that report how much of each AI subscription is used, and when that window resets. It informs. It does not choose a provider or route work.

Providers: Claude, Codex, Cursor. v1 reads each provider's own usage endpoint with the credentials that CLI already stored. It does not copy, refresh, or print those credentials.

## Install

```sh
go build -o riserva ./cmd/riserva
```

Go 1.26. The module path is `github.com/mariandotg/riserva`. Code lives in `cmd/riserva` and `internal/`.

## Usage

```sh
riserva status
riserva status --json
riserva mcp
```

`status` prints one line per provider and exits 0 even when a provider has no data. `--json` prints the document below. `mcp` speaks MCP over stdin and stdout and exposes one tool, `get_quota`, which returns the same JSON. A provider that does not answer within 5 seconds is `unknown` with reason `timeout`; the others are not held past their own timeout.

## JSON

```json
{
  "providers": [
    {
      "provider": "claude",
      "status": "ok",
      "windows": [
        {"name": "5h", "used_percent": 12.5, "resets_at": "2026-12-01T03:00:00Z"}
      ],
      "source": "https://api.anthropic.com/api/oauth/usage",
      "fetched_at": "2026-11-30T20:00:00Z"
    },
    {
      "provider": "codex",
      "status": "unknown",
      "windows": [],
      "source": "https://chatgpt.com/backend-api/wham/usage",
      "fetched_at": "2026-11-30T20:00:00Z",
      "reason": "no credentials"
    }
  ]
}
```

`status` is `ok` or `unknown`. `used_percent` is 0–100, rounded to two decimal places. `resets_at` and `fetched_at` are UTC RFC3339. `resets_at` may be absent when the provider does not report it. `source` is the usage endpoint, including when the fetch failed. `reason` is a short phrase: `no credentials`, `unreadable credentials`, `expired token`, `http 401`, `http 403`, `unexpected response`, `timeout`, `request failed`, `keychain unreadable`, `unlimited plan`, or `cursor token is encrypted and could not be decrypted`. Reasons never include response bodies or tokens.

Provider order is `claude`, `codex`, `cursor`.

## Providers

| Provider | Endpoint | Credential source | What cannot be read / fragility |
|---|---|---|---|
| claude | `GET https://api.anthropic.com/api/oauth/usage` | macOS Keychain item `Claude Code-credentials`, then `~/.claude/.credentials.json` (`claudeAiOauth.accessToken`). An unexpired Keychain token wins over the file. | Needs scope `user:profile`. A `claude setup-token` (`user:inference` only) gets HTTP 403. v1 does not refresh OAuth. The Keychain read can prompt and must finish inside the 5s budget. `limits[]` model-scoped rows are not read unless they also appear as `seven_day_sonnet` / `seven_day_opus`. |
| codex | `GET https://chatgpt.com/backend-api/wham/usage` (or `$CODEX_HOME/config.toml` `chatgpt_base_url`) | `~/.codex/auth.json` (`tokens.access_token`, `tokens.account_id`), or `$CODEX_HOME/auth.json` | v1 does not refresh OAuth. A locally expired JWT is `expired token` and is not sent. Only `primary_window` and `secondary_window` are reported (5h / 7d / 30d from `limit_window_seconds`). `additional_rate_limits` are not read. |
| cursor | `GET https://cursor.com/api/usage-summary` | Cursor app token `cursorAuth/accessToken` in `~/Library/Application Support/Cursor/User/globalStorage/state.vscdb`. `cursor-safe-storage:v1:` values are decrypted with the Keychain item `Cursor Safe Storage` (`Cursor Key`, then `Cursor`). Sent as the `WorkosCursorSessionToken` cookie. | v1 does not read browser cookies, does not refresh the token, and does not call team-spend, legacy `/api/usage`, or the Grok weekly endpoint. One `plan` window: `totalPercentUsed`, else auto/api, else used/limit on `plan`, `individualUsage.overall`, or `teamUsage.pooled`. `auto` and `api` are not separate windows. An unlimited plan with no percent is `unlimited plan`. Decryption needs macOS Keychain. |

Window names: Claude `5h`, `7d` (`seven_day`, else `seven_day_oauth_apps`), `7d-sonnet`, `7d-opus`, `7d-routines`. Codex `5h`, `7d`, `30d`, or `primary` / `secondary`. Cursor `plan`.

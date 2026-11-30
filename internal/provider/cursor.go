package provider

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/mariandotg/riserva/internal/quota"
)

const cursorUsageURL = "https://cursor.com/api/usage-summary"

// Cursor reads the Cursor app token and GET /api/usage-summary.
// shortcut: v1 does not read browser cookies or refresh the app token, add that when the app token is missing or expired.
type Cursor struct {
	Client   doer
	Endpoint string
	Token    func(ctx context.Context) (string, error)
	Now      func() time.Time
}

func NewCursor() *Cursor {
	db := cursorDBPath()
	return &Cursor{Token: func(ctx context.Context) (string, error) {
		return loadCursorToken(ctx, db)
	}}
}

func cursorDBPath() string {
	if runtime.GOOS == "darwin" {
		return homeJoin("Library", "Application Support", "Cursor", "User", "globalStorage", "state.vscdb")
	}
	if xdg := os.Getenv("XDG_CONFIG_HOME"); strings.HasPrefix(xdg, "/") {
		return strings.TrimRight(xdg, "/") + "/Cursor/User/globalStorage/state.vscdb"
	}
	return homeJoin(".config", "Cursor", "User", "globalStorage", "state.vscdb")
}

func (c *Cursor) now() time.Time {
	if c != nil && c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Cursor) endpoint() string {
	if c != nil && c.Endpoint != "" {
		return c.Endpoint
	}
	return cursorUsageURL
}

func (c *Cursor) Name() string { return "cursor" }

func (c *Cursor) Source() string { return sourceURL(c.endpoint()) }

func (c *Cursor) Fetch(ctx context.Context) quota.Report {
	now := c.now()
	source := c.Source()
	if c.Token == nil {
		return quota.Unknown(c.Name(), reason(errNoCreds), source, now)
	}
	raw, err := c.Token(ctx)
	if err != nil {
		return quota.Unknown(c.Name(), reason(err), source, now)
	}
	cookie, exp, err := cursorCookie(raw)
	if err != nil {
		return quota.Unknown(c.Name(), reason(err), source, now)
	}
	if !exp.IsZero() && !exp.After(now) {
		return quota.Unknown(c.Name(), reason(errExpired), source, now)
	}
	header := make(http.Header)
	header.Set("Accept", "application/json")
	header.Set("Cookie", cookie)
	header.Set("Origin", "https://cursor.com")
	header.Set("User-Agent", "riserva")
	body, err := doGET(ctx, c.Client, source, header)
	if err != nil {
		return quota.Unknown(c.Name(), reason(err), source, now)
	}
	window, err := cursorWindow(body)
	if err != nil {
		return quota.Unknown(c.Name(), reason(err), source, now)
	}
	return quota.OK(c.Name(), source, now, []quota.Window{window})
}

func loadCursorToken(ctx context.Context, dbPath string) (string, error) {
	if dbPath == "" {
		return "", errNoCreds
	}
	if _, err := os.Stat(dbPath); err != nil {
		if os.IsNotExist(err) {
			return "", errNoCreds
		}
		return "", errCursorStore
	}
	bin := "sqlite3"
	if runtime.GOOS == "darwin" {
		if _, err := os.Stat("/usr/bin/sqlite3"); err == nil {
			bin = "/usr/bin/sqlite3"
		}
	}
	cmd := exec.CommandContext(ctx, bin, "-readonly", dbPath,
		"SELECT value FROM ItemTable WHERE key = 'cursorAuth/accessToken' LIMIT 1;")
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return "", errTimeout
		}
		return "", errCursorStore
	}
	return decodeStoredToken(string(out), func(account string) (string, error) {
		pw, err := readKeychain(ctx, "Cursor Safe Storage", account)
		if err != nil {
			if ctx.Err() != nil {
				return "", errTimeout
			}
			return "", err
		}
		return string(pw), nil
	})
}

func decodeStoredToken(raw string, password func(account string) (string, error)) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errNoCreds
	}
	const prefix = "cursor-safe-storage:v1:"
	if !strings.HasPrefix(raw, prefix) {
		if strings.HasPrefix(raw, "cursor-safe-storage:") {
			return "", errEncrypted
		}
		return raw, nil
	}
	enc, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(raw, prefix))
	if err != nil {
		enc, err = base64.RawStdEncoding.DecodeString(strings.TrimPrefix(raw, prefix))
		if err != nil {
			return "", errEncrypted
		}
	}
	if password == nil {
		return "", errEncrypted
	}
	sawPassword := false
	for _, account := range []string{"Cursor Key", "Cursor"} {
		pw, err := password(account)
		if errors.Is(err, errTimeout) {
			return "", err
		}
		if err != nil || pw == "" {
			continue
		}
		sawPassword = true
		plain, err := decryptChromium(enc, pw)
		if err != nil {
			continue
		}
		tok := strings.TrimSpace(string(plain))
		if tok != "" {
			return tok, nil
		}
	}
	if !sawPassword {
		return "", errKeychain
	}
	return "", errEncrypted
}

// decryptChromium reverses Electron safeStorage on macOS: PBKDF2-HMAC-SHA1
// (salt "saltysalt", 1003 rounds, 16 bytes) and AES-128-CBC with a space-filled IV.
// The blob is the ASCII prefix "v10" plus PKCS7 ciphertext.
func decryptChromium(blob []byte, password string) ([]byte, error) {
	if len(blob) < 3+aes.BlockSize || string(blob[:3]) != "v10" || (len(blob)-3)%aes.BlockSize != 0 {
		return nil, errEncrypted
	}
	key, err := pbkdf2.Key(sha1.New, password, []byte("saltysalt"), 1003, 16)
	if err != nil {
		return nil, errEncrypted
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, errEncrypted
	}
	payload := blob[3:]
	plain := make([]byte, len(payload))
	iv := bytesRepeatSpace(aes.BlockSize)
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plain, payload)
	return pkcs7Unpad(plain)
}

func bytesRepeatSpace(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = ' '
	}
	return b
}

func pkcs7Unpad(b []byte) ([]byte, error) {
	if len(b) == 0 {
		return nil, errEncrypted
	}
	n := int(b[len(b)-1])
	if n == 0 || n > aes.BlockSize || n > len(b) {
		return nil, errEncrypted
	}
	for _, c := range b[len(b)-n:] {
		if int(c) != n {
			return nil, errEncrypted
		}
	}
	return b[:len(b)-n], nil
}

func cursorCookie(token string) (string, time.Time, error) {
	token = strings.TrimSpace(token)
	user, jwt := "", token
	if i := strings.LastIndex(token, "::"); i > 0 {
		user = token[:i]
		jwt = token[i+2:]
	}
	sub, exp, ok := jwtIdentity(jwt)
	if user == "" {
		user = sub
	}
	if !ok || !safeUser(user) || strings.Count(jwt, ".") < 2 {
		return "", time.Time{}, errNoUser
	}
	return "WorkosCursorSessionToken=" + user + "%3A%3A" + jwt, exp, nil
}

func safeUser(user string) bool {
	if user == "" || strings.ContainsAny(user, " \t\r\n;=,&") {
		return false
	}
	return true
}

func jwtIdentity(token string) (string, time.Time, bool) {
	payload, ok := jwtPayload(token)
	if !ok {
		return "", time.Time{}, false
	}
	var claims struct {
		Sub string  `json:"sub"`
		Exp float64 `json:"exp"`
	}
	if json.Unmarshal(payload, &claims) != nil || claims.Sub == "" {
		return "", time.Time{}, false
	}
	sub := claims.Sub
	if i := strings.LastIndex(sub, "|"); i >= 0 {
		sub = sub[i+1:]
	}
	var exp time.Time
	if claims.Exp != 0 {
		exp = time.Unix(int64(claims.Exp), 0)
	}
	return sub, exp, sub != ""
}

func cursorWindow(body []byte) (quota.Window, error) {
	var payload struct {
		BillingCycleEnd stamp             `json:"billingCycleEnd"`
		IsUnlimited     *bool             `json:"isUnlimited"`
		IndividualUsage *cursorIndividual `json:"individualUsage"`
		TeamUsage       *cursorTeam       `json:"teamUsage"`
	}
	if json.Unmarshal(body, &payload) != nil {
		return quota.Window{}, errUnexpected
	}
	if pct, ok := cursorPercent(payload.IndividualUsage, payload.TeamUsage); ok {
		return quota.Window{Name: "plan", UsedPercent: pct, ResetsAt: payload.BillingCycleEnd.S}, nil
	}
	if payload.IsUnlimited != nil && *payload.IsUnlimited {
		return quota.Window{}, errUnlimited
	}
	return quota.Window{}, errUnexpected
}

type cursorIndividual struct {
	Plan *struct {
		Used             num `json:"used"`
		Limit            num `json:"limit"`
		TotalPercentUsed num `json:"totalPercentUsed"`
		AutoPercentUsed  num `json:"autoPercentUsed"`
		APIPercentUsed   num `json:"apiPercentUsed"`
	} `json:"plan"`
	Overall *struct {
		Used  num `json:"used"`
		Limit num `json:"limit"`
	} `json:"overall"`
}

type cursorTeam struct {
	Pooled *struct {
		Used  num `json:"used"`
		Limit num `json:"limit"`
	} `json:"pooled"`
}

func cursorPercent(ind *cursorIndividual, team *cursorTeam) (float64, bool) {
	if ind != nil && ind.Plan != nil {
		p := ind.Plan
		if p.TotalPercentUsed.V != nil {
			return *p.TotalPercentUsed.V, true
		}
		if p.AutoPercentUsed.V != nil && p.APIPercentUsed.V != nil {
			return (*p.AutoPercentUsed.V + *p.APIPercentUsed.V) / 2, true
		}
		if p.APIPercentUsed.V != nil {
			return *p.APIPercentUsed.V, true
		}
		if p.AutoPercentUsed.V != nil {
			return *p.AutoPercentUsed.V, true
		}
		if p.Limit.V != nil && *p.Limit.V > 0 && p.Used.V != nil {
			return ratioPercent(*p.Used.V, *p.Limit.V), true
		}
		if ind.Overall != nil && ind.Overall.Limit.V != nil && *ind.Overall.Limit.V > 0 && ind.Overall.Used.V != nil {
			return ratioPercent(*ind.Overall.Used.V, *ind.Overall.Limit.V), true
		}
	} else if ind != nil && ind.Overall != nil && ind.Overall.Limit.V != nil && *ind.Overall.Limit.V > 0 && ind.Overall.Used.V != nil {
		return ratioPercent(*ind.Overall.Used.V, *ind.Overall.Limit.V), true
	}
	if team != nil && team.Pooled != nil && team.Pooled.Limit.V != nil && *team.Pooled.Limit.V > 0 && team.Pooled.Used.V != nil {
		return ratioPercent(*team.Pooled.Used.V, *team.Pooled.Limit.V), true
	}
	return 0, false
}

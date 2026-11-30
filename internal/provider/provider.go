package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/mariandotg/riserva/internal/quota"
)

var defaultClient = &http.Client{Timeout: quota.FetchTimeout}

var (
	errNoCreds     = errors.New("no credentials")
	errUnreadable  = errors.New("unreadable credentials")
	errExpired     = errors.New("expired token")
	errUnexpected  = errors.New("unexpected response")
	errTimeout     = errors.New("timeout")
	errRequest     = errors.New("request failed")
	errEncrypted   = errors.New("encrypted cursor token")
	errNoUser      = errors.New("cursor token has no user id")
	errCursorStore = errors.New("cannot read cursor database")
	errUnlimited   = errors.New("unlimited plan")
	errKeychain    = errors.New("keychain unreadable")
)

type httpStatus struct{ code int }

func (e *httpStatus) Error() string { return fmt.Sprintf("http %d", e.code) }

// reason is the only text a failure puts in the report. It is a fixed phrase plus an HTTP status.
func reason(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, errNoCreds):
		return "no credentials"
	case errors.Is(err, errUnreadable):
		return "unreadable credentials"
	case errors.Is(err, errExpired):
		return "expired token"
	case errors.Is(err, errUnexpected):
		return "unexpected response"
	case errors.Is(err, errEncrypted):
		return "cursor token is encrypted and could not be decrypted"
	case errors.Is(err, errNoUser):
		return "cursor token has no user id"
	case errors.Is(err, errCursorStore):
		return "cannot read cursor database"
	case errors.Is(err, errUnlimited):
		return "unlimited plan"
	case errors.Is(err, errKeychain):
		return "keychain unreadable"
	case errors.Is(err, errTimeout), errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	default:
		var status *httpStatus
		if errors.As(err, &status) {
			return fmt.Sprintf("http %d", status.code)
		}
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return "timeout"
		}
		return "request failed"
	}
}

type doer interface {
	Do(*http.Request) (*http.Response, error)
}

func doGET(ctx context.Context, client doer, url string, header http.Header) ([]byte, error) {
	if ctx.Err() != nil {
		return nil, errTimeout
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, errUnexpected
	}
	for k, vs := range header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	if client == nil {
		client = defaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return nil, errTimeout
		}
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return nil, errTimeout
		}
		return nil, errRequest
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return nil, &httpStatus{code: resp.StatusCode}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return nil, errTimeout
		}
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return nil, errTimeout
		}
		return nil, errRequest
	}
	return body, nil
}

// sourceURL keeps scheme, host, and path. Userinfo and the query never reach a report.
func sourceURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

// num accepts a JSON number and ignores strings, booleans, and null.
// A bad sibling field must not hide a usable window.
type num struct{ V *float64 }

func (n *num) UnmarshalJSON(b []byte) error {
	n.V = nil
	if string(b) == "null" {
		return nil
	}
	var f float64
	if err := json.Unmarshal(b, &f); err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return nil
	}
	n.V = &f
	return nil
}

// stamp accepts an RFC3339 string or a unix time in seconds or milliseconds.
type stamp struct{ S string }

func (s *stamp) UnmarshalJSON(b []byte) error {
	s.S = ""
	if string(b) == "null" {
		return nil
	}
	var text string
	if json.Unmarshal(b, &text) == nil {
		s.S = formatParsed(text)
		return nil
	}
	var f float64
	if json.Unmarshal(b, &f) == nil {
		s.S = formatUnix(f)
	}
	return nil
}

func formatParsed(s string) string {
	if s == "" {
		return ""
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
	}
	return ""
}

func formatUnix(sec float64) string {
	if sec <= 0 || math.IsNaN(sec) || math.IsInf(sec, 0) {
		return ""
	}
	if sec > 1e12 {
		return time.UnixMilli(int64(sec)).UTC().Format(time.RFC3339)
	}
	return time.Unix(int64(sec), 0).UTC().Format(time.RFC3339)
}

func ratioPercent(used, limit float64) float64 {
	return math.Round(used/limit*10000) / 100
}

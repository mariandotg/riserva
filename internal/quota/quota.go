// Package quota is the report riserva returns. It describes usage; it does not choose a provider.
package quota

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	StatusOK      = "ok"
	StatusUnknown = "unknown"
	// FetchTimeout bounds one provider, including its credential read and HTTP call.
	FetchTimeout = 5 * time.Second
)

// Provider fetches one subscription.
// Name and Source identify it before Fetch and must not read credentials.
// Fetch must respect ctx and must not log credentials.
type Provider interface {
	Name() string
	Source() string
	Fetch(ctx context.Context) Report
}

// Window is one usage window of a plan.
type Window struct {
	Name        string  `json:"name"`
	UsedPercent float64 `json:"used_percent"`
	ResetsAt    string  `json:"resets_at,omitempty"`
}

// Report is one provider. Status is "ok" or "unknown".
// When status is unknown, Reason is a short fixed phrase (never a response body or a token).
type Report struct {
	Provider  string   `json:"provider"`
	Status    string   `json:"status"`
	Windows   []Window `json:"windows"`
	Source    string   `json:"source,omitempty"`
	FetchedAt string   `json:"fetched_at"`
	Reason    string   `json:"reason,omitempty"`
}

// Snapshot is the stable JSON document, providers in caller order.
type Snapshot struct {
	Providers []Report `json:"providers"`
}

// Collect fetches every provider at once. Each fetch gets its own timeout.
// A provider still running at the deadline is unknown with reason timeout.
func Collect(ctx context.Context, timeout time.Duration, providers []Provider) Snapshot {
	out := Snapshot{Providers: make([]Report, len(providers))}
	filled := make([]bool, len(providers))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i, p := range providers {
		wg.Add(1)
		go func(i int, p Provider) {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			report := p.Fetch(cctx)
			mu.Lock()
			if !filled[i] {
				out.Providers[i] = report
				filled[i] = true
			}
			mu.Unlock()
		}(i, p)
	}
	finished := make(chan struct{})
	go func() {
		wg.Wait()
		close(finished)
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-finished:
	case <-timer.C:
	case <-ctx.Done():
	}
	mu.Lock()
	now := time.Now()
	for i := range providers {
		if !filled[i] {
			out.Providers[i] = Unknown(providers[i].Name(), "timeout", providers[i].Source(), now)
			filled[i] = true
		}
	}
	mu.Unlock()
	return out
}

// Unknown is a report with an empty window list.
func Unknown(provider, reason, source string, at time.Time) Report {
	return Report{
		Provider:  provider,
		Status:    StatusUnknown,
		Windows:   []Window{},
		Source:    source,
		FetchedAt: stamp(at),
		Reason:    reason,
	}
}

// OK is a report that has at least one window.
func OK(provider, source string, at time.Time, windows []Window) Report {
	rounded := make([]Window, len(windows))
	for i, w := range windows {
		w.UsedPercent = math.Round(w.UsedPercent*100) / 100
		rounded[i] = w
	}
	return Report{
		Provider:  provider,
		Status:    StatusOK,
		Windows:   rounded,
		Source:    source,
		FetchedAt: stamp(at),
	}
}

func stamp(at time.Time) string {
	if at.IsZero() {
		at = time.Now()
	}
	return at.UTC().Format(time.RFC3339)
}

// JSON is the stable document, indented, with a trailing newline.
func (s Snapshot) JSON() ([]byte, error) {
	if s.Providers == nil {
		s.Providers = []Report{}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(s); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Text is one line per provider.
func (s Snapshot) Text() string {
	var b strings.Builder
	for _, r := range s.Providers {
		b.WriteString(r.Provider)
		if r.Status != StatusOK {
			b.WriteString("  unknown")
			if r.Reason != "" {
				b.WriteString("  ")
				b.WriteString(r.Reason)
			}
			b.WriteByte('\n')
			continue
		}
		b.WriteString("  ok")
		for i, w := range r.Windows {
			if i == 0 {
				b.WriteString("  ")
			} else {
				b.WriteString("; ")
			}
			b.WriteString(w.Name)
			b.WriteByte(' ')
			b.WriteString(strconv.FormatFloat(w.UsedPercent, 'f', -1, 64))
			b.WriteByte('%')
			if w.ResetsAt != "" {
				b.WriteString(" resets ")
				b.WriteString(w.ResetsAt)
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

package quota

import (
	"math"
	"strconv"
	"strings"
	"time"
)

// FreshFor is how long a cache snapshot may be served without a live query.
const FreshFor = 15 * time.Minute

// Fresh reports whether every provider has a fetched_at and the oldest is
// not older than FreshFor. A timestamp in the future is fresh.
func (s Snapshot) Fresh(now time.Time) bool {
	if len(s.Providers) == 0 {
		return false
	}
	var oldest time.Time
	for i, r := range s.Providers {
		at, ok := parseStamp(r.FetchedAt)
		if !ok {
			return false
		}
		if i == 0 || at.Before(oldest) {
			oldest = at
		}
	}
	return !now.After(oldest.Add(FreshFor))
}

// Line is one status-line segment per provider. The window shown is the one
// with the highest used_percent. Unknown providers are "?". A reset in the
// past, or a missing resets_at, is omitted.
func (s Snapshot) Line(now time.Time) string {
	var b strings.Builder
	first := true
	for _, r := range s.Providers {
		if r.Provider == "" {
			continue
		}
		if !first {
			b.WriteString(" · ")
		}
		first = false
		b.WriteString(r.Provider)
		b.WriteByte(' ')
		w, ok := constraining(r)
		if !ok {
			b.WriteByte('?')
			continue
		}
		b.WriteString(formatPercent(w.UsedPercent))
		b.WriteByte('%')
		if reset := formatReset(w.ResetsAt, now); reset != "" {
			b.WriteString(" ↻")
			b.WriteString(reset)
		}
	}
	return b.String()
}

func constraining(r Report) (Window, bool) {
	if r.Status != StatusOK && !(r.Status == "" && len(r.Windows) > 0) {
		return Window{}, false
	}
	if len(r.Windows) == 0 {
		return Window{}, false
	}
	best := r.Windows[0]
	for _, w := range r.Windows[1:] {
		if w.UsedPercent > best.UsedPercent {
			best = w
		}
	}
	return best, true
}

func formatPercent(p float64) string {
	p = math.Round(p*100) / 100
	s := strconv.FormatFloat(p, 'f', 2, 64)
	s = strings.TrimRight(s, "0")
	s = strings.TrimRight(s, ".")
	if s == "" || s == "-0" {
		return "0"
	}
	return s
}

func formatReset(raw string, now time.Time) string {
	at, ok := parseStamp(raw)
	if !ok {
		return ""
	}
	d := at.Sub(now)
	if d < time.Second {
		return ""
	}
	if d >= 24*time.Hour {
		return strconv.Itoa(int(d/(24*time.Hour))) + "d"
	}
	if d >= time.Hour {
		return strconv.Itoa(int(d/time.Hour)) + "h"
	}
	if d >= time.Minute {
		return strconv.Itoa(int(d/time.Minute)) + "m"
	}
	return strconv.Itoa(int(d/time.Second)) + "s"
}

func parseStamp(raw string) (time.Time, bool) {
	if raw == "" {
		return time.Time{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, false
	}
	return at, true
}

package power

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"
)

type Event struct {
	ID         string `json:"id"`
	Source     string `json:"source"`
	SourceName string `json:"source_name"`
	Kind       string `json:"kind"`
	Severity   string `json:"severity"`
	Title      string `json:"title"`
	Timestamp  int64  `json:"timestamp"`
}

type Snapshot struct {
	AcOnline       bool
	BatteryPercent int
}

type Watcher struct {
	mu           sync.Mutex
	source       string
	sourceName   string
	lowThreshold int
	cooldown     time.Duration

	initialized bool
	lastAc      bool
	lastLowAt   time.Time
	seq         int64

	events []Event
	maxBuf int
}

func NewWatcher(source, sourceName string, lowThreshold int, cooldown time.Duration) *Watcher {
	return &Watcher{
		source:       source,
		sourceName:   sourceName,
		lowThreshold: lowThreshold,
		cooldown:     cooldown,
		maxBuf:       200,
	}
}

func (w *Watcher) Observe(s Snapshot, now time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if !w.initialized {
		w.initialized = true
		w.lastAc = s.AcOnline
		if !s.AcOnline && s.BatteryPercent <= w.lowThreshold {
			w.pushLocked("battery_low", "warning", fmt.Sprintf("Батарея садится: %d%%", s.BatteryPercent), now)
			w.lastLowAt = now
		}
		return
	}

	if w.lastAc && !s.AcOnline {
		w.pushLocked("power_ac_lost", "warning", fmt.Sprintf("Питание отключено (%d%%)", s.BatteryPercent), now)
	} else if !w.lastAc && s.AcOnline {
		w.pushLocked("power_ac_restored", "info", fmt.Sprintf("Питание восстановлено (%d%%)", s.BatteryPercent), now)
	}
	w.lastAc = s.AcOnline

	if !s.AcOnline && s.BatteryPercent <= w.lowThreshold {
		if w.lastLowAt.IsZero() || now.Sub(w.lastLowAt) >= w.cooldown {
			sev := "warning"
			if s.BatteryPercent <= 10 {
				sev = "critical"
			}
			w.pushLocked("battery_low", sev, fmt.Sprintf("Батарея садится: %d%%", s.BatteryPercent), now)
			w.lastLowAt = now
		}
	}
}

func (w *Watcher) pushLocked(kind, severity, title string, now time.Time) {
	w.seq++
	ev := Event{
		ID:         fmt.Sprintf("pwr_%d_%d", now.Unix(), w.seq),
		Source:     w.source,
		SourceName: w.sourceName,
		Kind:       kind,
		Severity:   severity,
		Title:      title,
		Timestamp:  now.Unix(),
	}
	w.events = append(w.events, ev)
	if len(w.events) > w.maxBuf {
		w.events = w.events[len(w.events)-w.maxBuf:]
	}
}

func (w *Watcher) Since(sinceTs int64) []Event {
	w.mu.Lock()
	defer w.mu.Unlock()

	out := make([]Event, 0)
	for _, ev := range w.events {
		if ev.Timestamp > sinceTs {
			out = append(out, ev)
		}
	}
	return out
}

func EventsHandler(w *Watcher) http.HandlerFunc {
	return func(resp http.ResponseWriter, req *http.Request) {
		var since int64
		if q := req.URL.Query().Get("since"); q != "" {
			since, _ = strconv.ParseInt(q, 10, 64)
		}
		resp.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(resp).Encode(w.Since(since))
	}
}

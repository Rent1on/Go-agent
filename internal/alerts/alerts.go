package alerts

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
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
	HasBattery     bool
}

type state struct {
	Initialized bool      `json:"initialized"`
	LastAc      bool      `json:"last_ac"`
	LastLowAt   time.Time `json:"last_low_at"`
	Seq         int64     `json:"seq"`
	Events      []Event   `json:"events"`
}

type Watcher struct {
	mu           sync.Mutex
	source       string
	sourceName   string
	lowThreshold int
	cooldown     time.Duration

	st     state
	file   string
	maxBuf int
}

func NewWatcher(source, sourceName string, lowThreshold int, cooldown time.Duration, file string) *Watcher {
	w := &Watcher{
		file:         file,
		source:       source,
		sourceName:   sourceName,
		lowThreshold: lowThreshold,
		cooldown:     cooldown,
		maxBuf:       200,
	}
	if b, err := os.ReadFile(file); err == nil {
		if err := json.Unmarshal(b, &w.st); err != nil {
			log.Printf("alerts: broken state file %s: %v", file, err)
			w.st = state{}
		}
	}
	return w
}

func (w *Watcher) saveLocked() {
	b, err := json.Marshal(w.st)
	if err == nil {
		err = os.WriteFile(w.file+".tmp", b, 0o600)
	}
	if err == nil {
		err = os.Rename(w.file+".tmp", w.file)
	}
	if err != nil {
		log.Printf("alerts: save failed: %v", err)
	}
}

func (w *Watcher) Observe(s Snapshot, now time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()

	low := s.HasBattery && !s.AcOnline && s.BatteryPercent <= w.lowThreshold
	changed := !w.st.Initialized || w.st.LastAc != s.AcOnline

	if w.st.Initialized && w.st.LastAc != s.AcOnline {
		if s.AcOnline {
			w.pushLocked("power_ac_restored", "info", fmt.Sprintf("Питание восстановлено (%d%%)", s.BatteryPercent), now)
		} else {
			w.pushLocked("power_ac_lost", "warning", fmt.Sprintf("Питание отключено (%d%%)", s.BatteryPercent), now)
		}
	}
	w.st.Initialized = true
	w.st.LastAc = s.AcOnline

	if low && (w.st.LastLowAt.IsZero() || now.Sub(w.st.LastLowAt) >= w.cooldown) {
		sev := "warning"
		if s.BatteryPercent <= 10 {
			sev = "critical"
		}
		w.pushLocked("battery_low", sev, fmt.Sprintf("Батарея садится: %d%%", s.BatteryPercent), now)
		w.st.LastLowAt = now
		changed = true
	}

	if changed {
		w.saveLocked()
	}
}

func (w *Watcher) pushLocked(kind, severity, title string, now time.Time) {
	w.st.Seq++
	ev := Event{
		ID:         fmt.Sprintf("pwr_%d_%d", now.Unix(), w.st.Seq),
		Source:     w.source,
		SourceName: w.sourceName,
		Kind:       kind,
		Severity:   severity,
		Title:      title,
		Timestamp:  now.Unix(),
	}
	w.st.Events = append(w.st.Events, ev)
	if len(w.st.Events) > w.maxBuf {
		w.st.Events = w.st.Events[len(w.st.Events)-w.maxBuf:]
	}
}

func (w *Watcher) Since(sinceTs int64) []Event {
	w.mu.Lock()
	defer w.mu.Unlock()

	out := make([]Event, 0)
	for _, ev := range w.st.Events {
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

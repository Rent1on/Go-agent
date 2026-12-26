package alerts

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

type ContainerState struct {
	ID, Name, State, Status string
}

type ContainerTracker struct {
	mu       sync.Mutex
	watcher  *Watcher
	running  map[string]bool
	expected map[string]time.Time
	lastSent map[string]time.Time
}

func NewContainerTracker(w *Watcher) *ContainerTracker {
	return &ContainerTracker{
		watcher:  w,
		running:  map[string]bool{},
		expected: map[string]time.Time{},
		lastSent: map[string]time.Time{},
	}
}

func (t *ContainerTracker) Expect(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.expected[id] = time.Now().Add(90 * time.Second)
}

func (t *ContainerTracker) Check(list []ContainerState, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, c := range list {
		crashed := c.State == "dead" || c.State == "restarting" ||
			(c.State == "exited" && !strings.HasPrefix(c.Status, "Exited (0)"))
		if t.running[c.ID] && crashed && now.After(t.expected[c.ID]) &&
			now.Sub(t.lastSent[c.Name]) >= 10*time.Minute {
			t.watcher.Add("container_down", "critical",
				fmt.Sprintf("Контейнер %s упал: %s", c.Name, c.Status), now)
			t.lastSent[c.Name] = now
		}
		t.running[c.ID] = c.State == "running"
	}
}

func (w *Watcher) Add(kind, severity, title string, now time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.pushLocked(kind, severity, title, now)
	w.saveLocked()
}

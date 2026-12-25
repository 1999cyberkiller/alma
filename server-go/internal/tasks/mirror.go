// Package tasks holds Go's copy of taskManager's subagent task records
// (electron/tools/taskManager.ts).
//
// Node still runs the subagents (executeAgent) and keeps the records in its
// memory, persisted to ~/.config/astra-app/tasks/tasks.json. When Go spawns the
// Node child it sets ALMA_GO_TASKS_URL, and Node pushes every change here in
// order (electron/go-tasks-mirror.ts): a snapshot first, then each record it
// creates or changes, with whether its background agent is still running.
// Go reads the records from this copy (the /api/agents routes, the refs and
// threads routes, the TaskOutput tool) instead of asking Node for them.
//
// Records are kept as the text JSON.stringify made, in Map insertion order,
// so the routes answer byte for byte what Node's listTasks/getTask gave.
package tasks

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

// MirrorPath is the route Node pushes to.
const MirrorPath = "/__alma_go/tasks/mirror"

// Env is the variable that tells the Node child to push.
const Env = "ALMA_GO_TASKS_URL"

type rec struct {
	text     string // JSON.stringify(task)
	listText string // JSON.stringify(task without messages)
	running  bool   // isAgentRunning(id)
	// pinned: keys Go set (Adopt) that Node's pushes do not show yet.
	pinned  map[string]any
	pinKeys []string // pinned's keys, in the order Go set them
}

// Mirror is the copy. The zero value is ready to receive.
type Mirror struct {
	// Dir is ~/.config/astra-app/tasks when Go writes the records to disk
	// (store.go); empty, pushes are only kept in memory.
	Dir string

	ioMu    sync.Mutex
	mu      sync.Mutex
	ready   bool
	order   []string
	recs    map[string]*rec
	changed chan struct{} // closed on every change
	// own: the runs Go drives alone (own.go); Node's pushes leave their
	// records as Go keeps them.
	own map[string]bool
}

type pushRecord struct {
	ID       string `json:"id"`
	Text     string `json:"text"`
	ListText string `json:"listText"`
	Running  *bool  `json:"running"`
}

type push struct {
	Snapshot bool         `json:"snapshot"`
	Records  []pushRecord `json:"records"`
	// Running changes only the running flag of records already known.
	Running map[string]bool `json:"running"`
	// Persist asks for tasks.json to be written from the copy once the
	// records are in; Logs are lines for the tasks' JSONL logs (store.go).
	Persist bool      `json:"persist"`
	Logs    []logLine `json:"logs"`
}

// ServeHTTP takes one push from Node.
func (m *Mirror) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var p push
	raw, err := io.ReadAll(io.LimitReader(r.Body, 256<<20))
	if err == nil {
		err = json.Unmarshal(raw, &p)
	}
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"bad tasks push"}`))
		return
	}
	m.apply(&p)
	w.Header().Set("Content-Type", "application/json")
	if err := m.store(&p); err != nil {
		// Node writes this push's lines and tasks.json itself.
		log.Printf("[tasks] store: %v", err)
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"tasks store failed"}`))
		return
	}
	_, _ = w.Write([]byte(`{}`))
}

func (m *Mirror) apply(p *push) {
	m.mu.Lock()
	defer m.mu.Unlock()
	prev, prevOrder := m.recs, m.order
	if p.Snapshot {
		m.order, m.recs = nil, map[string]*rec{}
	} else if m.recs == nil {
		m.recs = map[string]*rec{}
	}
	for _, pr := range p.Records {
		if pr.ID == "" {
			continue
		}
		if m.own[pr.ID] {
			// Go's run (G32a): Node's text is the one it loaded, behind Go's.
			if cur := m.recs[pr.ID]; cur == nil {
				if cur = prev[pr.ID]; cur == nil {
					continue // Go has none: kept below if Go makes it
				}
				m.recs[pr.ID] = cur
				m.order = append(m.order, pr.ID)
			}
			continue
		}
		cur := m.recs[pr.ID]
		if cur == nil {
			cur = &rec{}
			if p.Snapshot {
				if old := prev[pr.ID]; old != nil && len(old.pinned) > 0 {
					cur.pinned, cur.pinKeys = old.pinned, old.pinKeys
				}
			}
			m.recs[pr.ID] = cur
			m.order = append(m.order, pr.ID)
		}
		cur.text, cur.listText = cur.keepPinned(pr.Text, pr.ListText)
		if pr.Running != nil {
			cur.running = *pr.Running
		}
	}
	for id, on := range p.Running {
		if cur := m.recs[id]; cur != nil && !m.own[id] {
			cur.running = on
		}
	}
	if p.Snapshot {
		// Go's runs Node's snapshot lacks (made after it loaded the file,
		// including runs that already finished before Node's snapshot arrived)
		// stay, last as they were made last, in the copy's order.
		for _, id := range prevOrder {
			if m.recs[id] == nil && prev[id] != nil && (m.own[id] || len(prev[id].pinned) > 0) {
				m.recs[id] = prev[id]
				m.order = append(m.order, id)
			}
		}
		m.ready = true
	}
	m.notify()
}

// Ready reports whether Node's snapshot arrived: before it the copy is not
// to be read.
func (m *Mirror) Ready() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ready
}

// List is listTasks() without messages, as JSON.stringify's text.
func (m *Mirror) List() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var b strings.Builder
	b.WriteByte('[')
	for i, id := range m.order {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(m.recs[id].listText)
	}
	b.WriteByte(']')
	return b.String()
}

// Get is getTask(id) as JSON.stringify's text.
func (m *Mirror) Get(id string) (text string, found bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r := m.recs[id]; r != nil {
		return r.text, true
	}
	return "", false
}

// Running is isAgentRunning(id).
func (m *Mirror) Running(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.recs[id]
	return r != nil && (r.running || m.own[id])
}

// RunningListTexts returns listText for records currently marked running (either
// by Node or owned by Go), avoiding serializing and parsing all historical tasks.
func (m *Mirror) RunningListTexts() []string {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, id := range m.order {
		r := m.recs[id]
		if r != nil && (r.running || m.own[id]) {
			out = append(out, r.listText)
		}
	}
	return out
}

// WaitAgent is waitForAgent(id, timeout): it returns when the background
// agent is no longer running, the timeout passes or ctx ends; at once when
// none is running.
func (m *Mirror) WaitAgent(ctx context.Context, id string, timeout time.Duration) {
	t := time.NewTimer(timeout)
	defer t.Stop()
	for {
		m.mu.Lock()
		r := m.recs[id]
		if r == nil || !(r.running || m.own[id]) {
			m.mu.Unlock()
			return
		}
		if m.changed == nil {
			m.changed = make(chan struct{})
		}
		ch := m.changed
		m.mu.Unlock()
		select {
		case <-ch:
		case <-t.C:
			return
		case <-ctx.Done():
			return
		}
	}
}

package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A bot's routines and memory (the bot-firstclass contract): the calls hit
// the bot's own paths, and the answers decode into what the bot page shows.
func TestBotRoutinesAndMemoryWire(t *testing.T) {
	var putBody map[string]any
	var searchQuery, searchLimit string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/bots/mira/routines":
			w.Write([]byte(`{"routines":[{"id":"c1","name":"Morning brief","scheduleType":"cron","schedule":"0 9 * * *",
				"executionMode":"main","payload":{"botId":"mira","agentTurn":"Brief me","timezone":"Asia/Shanghai"},
				"enabled":true,"createdAt":"2026-12-20T00:00:00Z","lastRunAt":null,"lastRunResult":null,"runCount":0},
				{"id":"c2","name":"Group digest","scheduleType":"every","schedule":"2h","executionMode":"isolated",
				"payload":{"botId":"mira","agentTurn":"Digest","deliverTo":"oc_1","deliveryPlatform":"feishu"},"enabled":false,"runCount":3}]}`))
		case r.Method == "GET" && r.URL.Path == "/api/bots/mira/memory":
			w.Write([]byte(`{"dir":"/h/.config/astra-app/bots/mira","memoryPath":"/h/.config/astra-app/bots/mira/MEMORY.md","memory":"# Mira\n- likes tea",
				"notes":[{"date":"2026-12-20","path":"/h/m/2026-12-20.md","size":1234},{"date":"2026-12-19","path":"/h/m/2026-12-19.md","size":80}],
				"people":[{"name":"alice","path":"/h/p/alice.md"}]}`))
		case r.Method == "PUT" && r.URL.Path == "/api/bots/mira/memory":
			_ = json.NewDecoder(r.Body).Decode(&putBody)
			w.Write([]byte(`{"dir":"d","memoryPath":"d/MEMORY.md","memory":"new","notes":[],"people":[]}`))
		case r.Method == "GET" && r.URL.Path == "/api/bots/mira/memory/notes/2026-12-20":
			w.Write([]byte(`{"date":"2026-12-20","content":"- shipped"}`))
		case r.Method == "GET" && r.URL.Path == "/api/bots/mira/memory/search":
			searchQuery, searchLimit = r.URL.Query().Get("q"), r.URL.Query().Get("limit")
			w.Write([]byte(`{"results":[{"source":"file","path":"/h/MEMORY.md","line":12,"text":"likes tea"},
				{"source":"memory","id":"m1","content":"Alice prefers mornings","score":0.83}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := NewClient(srv.URL)
	ctx := context.Background()

	jobs, err := c.BotRoutines(ctx, "mira")
	if err != nil || len(jobs) != 2 {
		t.Fatalf("BotRoutines: %v %+v", err, jobs)
	}
	if j := jobs[0]; j.Payload.BotID != "mira" || j.Payload.Timezone != "Asia/Shanghai" || j.ScheduleText() != "0 9 * * *" || !j.Enabled {
		t.Errorf("routine 0 = %+v", j)
	}
	if j := jobs[1]; j.Payload.DeliverTo != "oc_1" || j.Payload.DeliveryPlatform != "feishu" || j.ExecutionMode != "isolated" || j.RunCount != 3 {
		t.Errorf("routine 1 = %+v", j)
	}

	m, err := c.BotMemory(ctx, "mira")
	if err != nil {
		t.Fatalf("BotMemory: %v", err)
	}
	if m.Memory != "# Mira\n- likes tea" || len(m.Notes) != 2 || m.Notes[0].Size != 1234 || m.Notes[0].Date != "2026-12-20" ||
		len(m.People) != 1 || m.People[0].Name != "alice" || m.MemoryPath == "" {
		t.Errorf("memory = %+v", m)
	}

	m2, err := c.PutBotMemory(ctx, "mira", "new")
	if err != nil || m2.Memory != "new" || putBody["content"] != "new" {
		t.Errorf("PutBotMemory: %v %+v body %v", err, m2, putBody)
	}

	note, err := c.BotMemoryNote(ctx, "mira", "2026-12-20")
	if err != nil || note != "- shipped" {
		t.Errorf("BotMemoryNote: %v %q", err, note)
	}
	_, err = c.BotMemoryNote(ctx, "mira", "2026-01-01")
	var ae *Error
	if !errors.As(err, &ae) || ae.Status != 404 {
		t.Errorf("a missing note: %v", err)
	}

	hits, err := c.BotMemorySearch(ctx, "mira", "tea & mornings", 20)
	if err != nil || len(hits) != 2 {
		t.Fatalf("BotMemorySearch: %v %+v", err, hits)
	}
	if searchQuery != "tea & mornings" || searchLimit != "20" {
		t.Errorf("search query %q limit %q", searchQuery, searchLimit)
	}
	if hits[0].Source != "file" || hits[0].Line != 12 || hits[0].Text != "likes tea" ||
		hits[1].Source != "memory" || hits[1].Content != "Alice prefers mornings" || hits[1].Score != 0.83 {
		t.Errorf("hits = %+v", hits)
	}
}

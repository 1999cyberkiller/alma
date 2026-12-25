package threadshttp

import (
	"encoding/json"
	"testing"

	"github.com/yetone/alma/server-go/internal/routetest"
)

// astra-app lead archive archives the chat itself, even mid-turn, and bringing
// it back restores only what this lead archived (Discord: bastijr).
func TestLeadArchiveTxFollowsLeadPanel(t *testing.T) {
	db := routetest.DB(t, schema)
	now := "2026-12-18T10:00:00.000Z"
	ins := func(id, meta string, gen int) {
		t.Helper()
		if _, err := db.Exec(`INSERT INTO "chat_threads" ("id","title","is_generating","is_favorited","is_favorite_pinned","is_incognito","enable_artifacts","reasoning_effort","metadata","created_at","updated_at")
			VALUES (?,?,?,0,0,0,0,'medium',?,?,?)`, id, id, gen, meta, now, now); err != nil {
			t.Fatal(err)
		}
	}
	ins("busy", `{"gtdStatus":"in_progress","leadParentId":"lead"}`, 1)
	ins("mine", `{"gtdStatus":"archived","archivedFrom":"todo"}`, 0)
	meta := func(id string) map[string]any {
		t.Helper()
		var raw string
		if err := db.QueryRow(`SELECT "metadata" FROM "chat_threads" WHERE "id" = ?`, id).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	apply := func(id string, archived bool) bool {
		t.Helper()
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		row, err := LeadArchiveTx(tx, id, "alma:lead", archived)
		if err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		return row != nil
	}

	if !apply("busy", true) {
		t.Fatal("generating child was not archived")
	}
	m := meta("busy")
	if m["gtdStatus"] != "archived" || m["archivedFrom"] != "in_progress" || m["leadParentId"] != "lead" {
		t.Fatalf("archived meta = %v", m)
	}
	if apply("busy", true) {
		t.Fatal("archiving twice wrote again")
	}
	if !apply("busy", false) {
		t.Fatal("unarchive did not restore")
	}
	m = meta("busy")
	if m["gtdStatus"] != "in_progress" || m["archivedFrom"] != nil || m["leadStatusCascade"] != nil {
		t.Fatalf("restored meta = %v", m)
	}
	// Archived by the user, not this lead: left alone.
	if apply("mine", false) {
		t.Fatal("unarchive touched a chat the lead did not archive")
	}
	if meta("mine")["gtdStatus"] != "archived" {
		t.Fatal("user-archived chat came back")
	}
}

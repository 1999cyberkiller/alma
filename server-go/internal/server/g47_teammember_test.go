package server

import (
	"context"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/routetest"
	"github.com/yetone/alma/server-go/internal/threads"
)

// G47: a membership starts Node at launch only when Go cannot hold the
// member's socket.
func TestG47TeamMemberBootNeed(t *testing.T) {
	ctx := context.Background()
	db := routetest.DB(t, `
CREATE TABLE team_membership (
	id INTEGER PRIMARY KEY CHECK (id = 1), host_url TEXT NOT NULL, token TEXT NOT NULL,
	member_id TEXT NOT NULL, name TEXT NOT NULL, email TEXT NOT NULL DEFAULT '', avatar TEXT,
	team_name TEXT NOT NULL DEFAULT '', joined_at TEXT NOT NULL
);
CREATE TABLE app_settings (id TEXT PRIMARY KEY, settings_data TEXT NOT NULL);`)
	s := &Server{db: db, Threads: &threads.Service{}}
	need := func(st string) string {
		t.Helper()
		var o *jsonx.Object
		if st != "" {
			v, err := jsonx.Parse([]byte(st))
			if err != nil {
				t.Fatal(err)
			}
			o, _ = jsonx.AsObject(v)
		}
		return s.teamMemberBootNeed(ctx, db, o)
	}
	member := func(host string) {
		t.Helper()
		if _, err := db.Exec(`INSERT OR REPLACE INTO team_membership (id, host_url, token, member_id, name, joined_at) VALUES (1, ?, 't', 'm', 'Ben', 'j')`, host); err != nil {
			t.Fatal(err)
		}
	}
	network := func(proxy string) {
		t.Helper()
		if _, err := db.Exec(`INSERT OR REPLACE INTO app_settings VALUES ('default', ?)`, `{"network":{"proxy":`+proxy+`}}`); err != nil {
			t.Fatal(err)
		}
	}

	if r := need(""); r != "" {
		t.Fatalf("no membership: %q", r)
	}
	member("http://192.168.1.9:24001")
	if r := need(`{}`); r != "" {
		t.Fatalf("LAN host: %q", r)
	}
	if r := need(`{"team":{"host":{"enabled":true}}}`); r == "" {
		t.Fatal("hosting too")
	}
	member("https://relay.example.test/t/abc")
	if r := need(`{}`); r != "" {
		t.Fatalf("public host, no proxy: %q", r)
	}
	network(`{"enabled":true,"type":"http","host":"127.0.0.1","port":8080}`)
	if r := need(`{}`); r != "" {
		t.Fatalf("public host, http proxy: %q", r)
	}
	network(`{"enabled":true,"type":"system"}`)
	t.Setenv("ALMA_NODE_SYSTEM_PROXY", "")
	if r := need(`{}`); r != "" {
		t.Fatalf("public host, system proxy read by Go (G359): %q", r)
	}
	t.Setenv("ALMA_NODE_SYSTEM_PROXY", "1")
	if r := need(`{}`); r == "" {
		t.Fatal("public host, system proxy in Node")
	}
	member("http://10.0.0.5:24001")
	if r := need(`{}`); r != "" {
		t.Fatalf("LAN host, system proxy: %q", r)
	}
	t.Setenv("ALMA_NODE_GEN_LAZY_TEAMMEMBER", "1")
	if r := need(`{}`); r != "team membership" {
		t.Fatalf("kill switch: %q", r)
	}
}

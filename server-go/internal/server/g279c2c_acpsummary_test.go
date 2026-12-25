package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"runtime"
	"testing"

	"github.com/yetone/alma/server-go/internal/acphost"
	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/routetest"
	"github.com/yetone/alma/server-go/internal/turnprep"
	"github.com/yetone/alma/server-go/internal/turns"
)

const g279c2cSchema = `
CREATE TABLE providers (id TEXT PRIMARY KEY, name TEXT, type TEXT, models TEXT, available_models TEXT, api_key TEXT, base_url TEXT,
 api_version TEXT, is_response_api INTEGER, use_max_completion_tokens INTEGER, custom_headers TEXT, image_generation_mode TEXT,
 api_format TEXT, acp_command TEXT, acp_args TEXT, acp_env TEXT, acp_mcp_server_ids TEXT, acp_auth_method_id TEXT,
 acp_api_provider_id TEXT, acp_model_mapping TEXT, copilot_account_id TEXT, icon TEXT, key_routes TEXT, enabled INTEGER,
 created_at TEXT, updated_at TEXT);
CREATE TABLE mcp_servers (id TEXT PRIMARY KEY, name TEXT NOT NULL, config TEXT NOT NULL, enabled INTEGER NOT NULL DEFAULT 1);
CREATE TABLE workspaces (id TEXT PRIMARY KEY, path TEXT, remote_host_id TEXT, additional_paths TEXT, is_worktree INTEGER NOT NULL DEFAULT 0,
 parent_workspace_id TEXT);
CREATE TABLE chat_threads (id TEXT PRIMARY KEY, workspace_id TEXT, enable_artifacts INTEGER, artifact_workspace_id TEXT, fast_mode INTEGER);
`

// TestG279c2cACPSummaryBlock: an ACP summary model is Go's when the Go
// host runs the agents — the pre-send summary block carries the agent's
// session config for the thread's project, and prepare's summary inputs
// count it as a summary model that is not the turn's own; otherwise (or
// under the switch) it stays Node's.
func TestG279c2cACPSummaryBlock(t *testing.T) {
	acpsession.ClearAcpProbeCaches()
	t.Cleanup(acpsession.ClearAcpProbeCaches)
	home, bin, wsDir := t.TempDir(), t.TempDir(), t.TempDir()
	envs := map[string]string{"PATH": bin}
	old := acpPrepHost
	acpPrepHost = func() acpsession.Host {
		return acpsession.Host{GOOS: runtime.GOOS, Home: home, Getenv: func(k string) string { return envs[k] }}
	}
	t.Cleanup(func() { acpPrepHost = old })

	db := routetest.DB(t, g279c2cSchema)
	ctx := context.Background()
	for _, q := range []string{
		`INSERT INTO providers (id, name, type, models, available_models, api_key, acp_command, enabled, created_at, updated_at)
		 VALUES ('a', 'Agent', 'acp', '[]', '[{"id":"m1"}]', '', 'cursor-agent', 1, 'x', 'x')`,
		`INSERT INTO providers (id, name, type, models, available_models, api_key, enabled, created_at, updated_at)
		 VALUES ('o', 'O', 'openai', '[]', '[]', 'k-test', 1, 'x', 'x')`,
		`INSERT INTO workspaces VALUES ('w1', '` + wsDir + `', NULL, '["/extra"]', 0, NULL)`,
		`INSERT INTO chat_threads VALUES ('t1', 'w1', 0, NULL, NULL)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	sum := func(pid, mid string) *jsonx.Object {
		row := g279c2cRow(t, db, pid)
		o, why := turnprep.PresendSummary(pid, mid, row, nil)
		if why != "" {
			t.Fatal(why)
		}
		return o
	}
	window := 200000.0
	compact := &turnprep.Compact{Settings: g279c2Obj(t, `{"enabled":true,"summaryModel":"a:m1"}`), Window: &window}

	// Node owns the agents: the block and the turn's summary stay Node's.
	s := &Server{cfg: Config{PublicPort: 24001}}
	if _, why := s.acpSummaryBlock(ctx, db, "t1", sum("a", "m1")); why == "" {
		t.Fatal("no Go host")
	}
	if has, _, why := turnSummaryInputs(ctx, db, "a:m1", "a", "m1", compact, s.acpSummaryWhy()); has || why == "" {
		t.Fatalf("no Go host: %v %q", has, why)
	}

	s.ACP = acphost.New(acphost.Deps{DB: func() *sql.DB { return db }, Stderr: io.Discard, Log: func(string, ...any) {},
		Manager: acpsession.ManagerDeps{DisableAutoReaper: true, Dispose: func(*acpsession.Session, bool) {}}})
	t.Cleanup(s.ACP.CleanupAll)
	// Another provider's block passes through as it is.
	plain := sum("o", "gpt")
	if got, why := s.acpSummaryBlock(ctx, db, "t1", plain); why != "" || got != plain {
		t.Fatalf("openai: %q", why)
	}
	got, why := s.acpSummaryBlock(ctx, db, "t1", sum("a", "m1"))
	if why != "" {
		t.Fatal(why)
	}
	var sm turns.TurnStartSummaryModel
	if err := json.Unmarshal(jsonx.Marshal(got), &sm); err != nil {
		t.Fatal(err)
	}
	if sm.ProviderID != "a" || sm.ModelID != "m1" || sm.Provider == nil || sm.Provider.Type != "acp" || sm.ACP == nil {
		t.Fatalf("block %s", jsonx.MarshalString(got))
	}
	if c := sm.ACP.Config; sm.ACP.AcpCommand != "cursor-agent" || c.Cwd != wsDir || len(c.AdditionalDirectories) != 1 || c.AdditionalDirectories[0] != "/extra" ||
		c.AuthMethodID != "cursor_login" || sm.ACP.ReasoningEffort != "" || sm.ACP.FastMode != nil {
		t.Fatalf("acp %+v", sm.ACP)
	}
	// Prepare's summary inputs: a summary model, never the turn's own.
	if has, isTurn, why := turnSummaryInputs(ctx, db, "a:m1", "a", "m1", compact, s.acpSummaryWhy()); !has || isTurn || why != "" {
		t.Fatalf("inputs: %v %v %q", has, isTurn, why)
	}
	// A compaction whose summary model Node lent: the thread's project (the
	// manual route) or the turn's; another provider is no ACP one.
	s.db = db
	if a, why := s.compactACPSummary(ctx, "t1", "a", "m1", true); why != "" || a == nil || a.Config.Cwd != wsDir || a.AcpCommand != "cursor-agent" {
		t.Fatalf("lent (thread): %+v %q", a, why)
	}
	if a, why := s.compactACPSummary(ctx, "t1", "a", "m1", false); why != "" || a == nil || a.Config.Cwd != wsDir {
		t.Fatalf("lent (turn): %+v %q", a, why)
	}
	if a, why := s.compactACPSummary(ctx, "t1", "o", "gpt", true); a != nil || why != "" {
		t.Fatalf("lent openai: %+v %q", a, why)
	}
	// A thread whose project folder is gone is Node's to report.
	if _, err := db.Exec(`UPDATE workspaces SET path = ? WHERE id = 'w1'`, wsDir+"/gone"); err != nil {
		t.Fatal(err)
	}
	if _, why = s.acpSummaryBlock(ctx, db, "t1", sum("a", "m1")); why == "" {
		t.Fatal("missing folder")
	}
	t.Setenv("ALMA_NODE_ACP_PREPARE", "1")
	if _, why = s.acpSummaryBlock(ctx, db, "t1", sum("a", "m1")); why != "ALMA_NODE_ACP_PREPARE=1" {
		t.Fatalf("switch: %q", why)
	}
}

func g279c2cRow(t *testing.T, db *sql.DB, id string) *jsonx.Object {
	t.Helper()
	row, err := providers.ByID(context.Background(), db, id)
	if err != nil || row == nil {
		t.Fatalf("row %s: %v", id, err)
	}
	return row
}

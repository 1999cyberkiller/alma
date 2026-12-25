package server

import (
	"context"
	"runtime"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// TestG279c2eRemoteAgent: an SSH project's agent is launched over ssh to
// the project's host from Go; a project whose host row is gone stays Node's.
func TestG279c2eRemoteAgent(t *testing.T) {
	acpsession.ClearAcpProbeCaches()
	t.Cleanup(acpsession.ClearAcpProbeCaches)
	home, bin := t.TempDir(), t.TempDir()
	t.Setenv("ALMA_SSH_BIN", "ssh-test")
	t.Setenv("ALMA_USER_DATA_DIR", t.TempDir())
	envs := map[string]string{"PATH": bin}
	old := acpPrepHost
	acpPrepHost = func() acpsession.Host {
		return acpsession.Host{GOOS: runtime.GOOS, Home: home, Getenv: func(k string) string { return envs[k] }}
	}
	t.Cleanup(func() { acpPrepHost = old })

	db := routetest.DB(t, g279c2bSchema+`
CREATE TABLE remote_hosts (id TEXT PRIMARY KEY, name TEXT NOT NULL, ssh_target TEXT NOT NULL, port INTEGER, identity_file TEXT, source TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);`)
	ctx := context.Background()
	for _, q := range []string{
		`INSERT INTO providers (id, name, type, models, available_models, api_key, acp_command, enabled, created_at, updated_at)
		 VALUES ('a', 'Agent', 'acp', '[]', '[]', '', 'claude-code-acp', 1, 'x', 'x')`,
		`INSERT INTO workspaces (id, path, remote_host_id) VALUES ('w1', '/srv/proj', 'h1'), ('w2', '/srv/gone', 'h2')`,
		`INSERT INTO remote_hosts (id, name, ssh_target, port, source, created_at, updated_at)
		 VALUES ('h1', 'Box', 'me@box.invalid:2222', NULL, 'manual', 'x', 'x')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	row, err := providers.ByID(ctx, db, "a")
	if err != nil || row == nil {
		t.Fatal(err)
	}
	s := &Server{cfg: Config{PublicPort: 24001}}
	cfg, why := s.acpSessionConfig(ctx, db, row, "m", "/srv/proj")
	if why != "" {
		t.Fatal(why)
	}
	args := strings.Join(cfg.Args, " ")
	if cfg.Command != "ssh-test" || cfg.SpawnCwd != home || cfg.Cwd != "/srv/proj" ||
		!strings.Contains(args, "-p 2222 -T me@box.invalid sh -c ") || !strings.Contains(args, "claude-code-acp") {
		t.Fatalf("launch %q %q spawn %q cwd %q", cfg.Command, args, cfg.SpawnCwd, cfg.Cwd)
	}
	if _, why = s.acpSessionConfig(ctx, db, row, "m", "/srv/gone"); why != "an agent config Node builds" {
		t.Fatalf("gone host: %q", why)
	}
}

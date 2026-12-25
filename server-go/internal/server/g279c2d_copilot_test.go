package server

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/copilot"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/routetest"
)

type g279c2dRT func(*http.Request) (*http.Response, error)

func (f g279c2dRT) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// TestG279c2dCopilotCodex: a Codex agent linked to a Copilot provider runs
// with the account's short-lived token from the Go account owner; with Node
// owning the accounts (or its switch) the agent's config is Node's.
func TestG279c2dCopilotCodex(t *testing.T) {
	acpsession.ClearAcpProbeCaches()
	t.Cleanup(acpsession.ClearAcpProbeCaches)
	home, bin, wsDir, data := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	envs := map[string]string{"PATH": bin}
	old := acpPrepHost
	acpPrepHost = func() acpsession.Host {
		return acpsession.Host{GOOS: runtime.GOOS, Home: home, Getenv: func(k string) string { return envs[k] }}
	}
	t.Cleanup(func() { acpPrepHost = old })

	db := routetest.DB(t, g279c2bSchema)
	ctx := context.Background()
	for _, q := range []string{
		`INSERT INTO providers (id, name, type, models, available_models, api_key, acp_command, acp_api_provider_id, enabled, created_at, updated_at)
		 VALUES ('c', 'Codex', 'acp', '[]', '[]', '', 'codex-acp', 'cp', 1, 'x', 'x')`,
		`INSERT INTO providers (id, name, type, models, available_models, api_key, copilot_account_id, enabled, created_at, updated_at)
		 VALUES ('cp', 'Copilot', 'copilot', '[]', '[]', 'copilot', 'acc1', 1, 'x', 'x')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(data, ".copilot_accounts")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "acc1.token"), []byte("gho-test"), 0o600); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	client := &http.Client{Transport: g279c2dRT(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		if r.URL.Path != "/copilot_internal/v2/token" || r.Header.Get("authorization") != "token gho-test" {
			t.Errorf("exchange %s %q", r.URL, r.Header.Get("authorization"))
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}},
			Body: io.NopCloser(strings.NewReader(`{"token":"tid-test","expires_at":4102444800}`)), Request: r}, nil
	})}
	row, err := providers.ByID(ctx, db, "c")
	if err != nil || row == nil {
		t.Fatal(err)
	}

	// Node owns the accounts.
	s := &Server{cfg: Config{PublicPort: 24001}}
	if _, why := s.acpSessionConfig(ctx, db, row, "gpt-x", wsDir); why != "an agent config Node builds" {
		t.Fatalf("no Go accounts: %q", why)
	}

	s.Copilot = &copilot.Service{DataDir: data, Client: client}
	cfg, why := s.acpSessionConfig(ctx, db, row, "gpt-x", wsDir)
	if why != "" {
		t.Fatal(why)
	}
	key := cfg.APIProviderEnv["OPENAI_API_KEY"]
	if key == nil || *key != "tid-test" || cfg.LinkedProviderID != "cp" || calls.Load() != 1 {
		t.Fatalf("key %v linked %q calls %d", key, cfg.LinkedProviderID, calls.Load())
	}
	if u := cfg.APIProviderEnv["OPENAI_BASE_URL"]; u == nil || *u != "http://localhost:24001/proxy/cp" {
		t.Fatalf("base %v", u)
	}
	// The cached token serves the next session.
	if _, why = s.acpSessionConfig(ctx, db, row, "gpt-x", wsDir); why != "" || calls.Load() != 1 {
		t.Fatalf("cache: %q calls %d", why, calls.Load())
	}
	t.Setenv("ALMA_NODE_PROXY_COPILOT", "1")
	if _, why = s.acpSessionConfig(ctx, db, row, "gpt-x", wsDir); why != "an agent config Node builds" {
		t.Fatalf("switch: %q", why)
	}
}

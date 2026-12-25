package server

import (
	"slices"
	"testing"

	"github.com/yetone/alma/server-go/internal/router"
)

func TestAuthChildEnv(t *testing.T) {
	env := []string{"A=1", "ALMA_GO_CLAUDE_SUB_URL=stale", "ALMA_GO_COPILOT_URL=stale", "B=2"}
	got := authChildEnv(env, router.New("all"), 24001)
	want := []string{"A=1", "B=2", "ALMA_GO_CLAUDE_SUB_URL=http://127.0.0.1:24001", "ALMA_GO_COPILOT_URL=http://127.0.0.1:24001"}
	if !slices.Equal(got, want) {
		t.Fatalf("all: %v", got)
	}
	if env[1] != "ALMA_GO_CLAUDE_SUB_URL=stale" {
		t.Fatalf("input changed: %v", env)
	}
	if got := authChildEnv(env, router.New("off"), 24001); !slices.Equal(got, []string{"A=1", "B=2"}) {
		t.Fatalf("off: %v", got)
	}
	if got := authChildEnv(env, router.New("-copilot"), 9); !slices.Equal(got, []string{"A=1", "B=2", "ALMA_GO_CLAUDE_SUB_URL=http://127.0.0.1:9"}) {
		t.Fatalf("-copilot: %v", got)
	}
}

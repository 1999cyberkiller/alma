package server

import (
	"reflect"
	"testing"

	"github.com/yetone/alma/server-go/internal/router"
)

func TestSyncChildEnv(t *testing.T) {
	t.Setenv("ALMA_NODE_GEN_SETTINGS_WS", "")
	t.Setenv("ALMA_NODE_GEN_OWNER", "")
	env := []string{"A=1", "ALMA_GO_SETTINGS_WS_URL=http://stale", "ALMA_GO_PROVIDERS_WS_URL=http://stale"}
	on := []string{"A=1", "ALMA_GO_SETTINGS_WS_URL=http://127.0.0.1:24001", "ALMA_GO_PROVIDERS_WS_URL=http://127.0.0.1:24001"}
	if got := syncChildEnv(env, router.New(""), 24001); !reflect.DeepEqual(got, on) {
		t.Fatalf("on: %v", got)
	}
	if got := syncChildEnv(env, router.New("-settings"), 24001); !reflect.DeepEqual(got, []string{"A=1", "ALMA_GO_PROVIDERS_WS_URL=http://127.0.0.1:24001"}) {
		t.Fatalf("settings off: %v", got)
	}
	if got := syncChildEnv(env, router.New("-providers"), 24001); !reflect.DeepEqual(got, []string{"A=1", "ALMA_GO_SETTINGS_WS_URL=http://127.0.0.1:24001"}) {
		t.Fatalf("providers off: %v", got)
	}
	for _, k := range []string{"ALMA_NODE_GEN_SETTINGS_WS", "ALMA_NODE_GEN_OWNER"} {
		t.Setenv(k, "1")
		if got := syncChildEnv(env, router.New(""), 24001); !reflect.DeepEqual(got, []string{"A=1"}) {
			t.Fatalf("%s=1: %v", k, got)
		}
		t.Setenv(k, "")
	}
}

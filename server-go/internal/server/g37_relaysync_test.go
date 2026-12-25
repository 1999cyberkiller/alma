package server

import (
	"reflect"
	"testing"

	"github.com/yetone/alma/server-go/internal/router"
)

// G37: Node is told the Go server syncs the relay settings, unless the
// group is off or ALMA_NODE_RELAY_SYNC=1 keeps the sync in Node.
func TestRelayChildEnvG37(t *testing.T) {
	env := []string{"A=1", "ALMA_GO_RELAY_SYNC=stale", "ALMA_GO_MOBILE_RELAY_URL=stale"}
	want := []string{"A=1", "ALMA_GO_MOBILE_RELAY_URL=http://127.0.0.1:24001", "ALMA_GO_RELAY_SYNC=1"}
	if got := relayChildEnv(env, router.New(""), 24001); !reflect.DeepEqual(got, want) {
		t.Fatalf("on: %v", got)
	}
	t.Setenv(relaySyncKill, "1")
	if got := relayChildEnv(env, router.New(""), 24001); !reflect.DeepEqual(got, want[:2]) {
		t.Fatalf("kill switch: %v", got)
	}
	if got := relayChildEnv(env, router.New("-mobile-relay"), 24001); !reflect.DeepEqual(got, []string{"A=1"}) {
		t.Fatalf("group off: %v", got)
	}
}

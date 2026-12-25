package server

import (
	"reflect"
	"testing"

	"github.com/yetone/alma/server-go/internal/router"
)

func TestDiscordChildEnv(t *testing.T) {
	t.Setenv("ALMA_NODE_DISCORD", "")
	for _, k := range []string{"ALMA_NODE_CHANNEL_DISCORD", "ALMA_NODE_GEN_OWNER", "ALMA_NODE_GEN_REGISTRY", "ALMA_NODE_DC_THREADS", "ALMA_NODE_DC_LOG", "ALMA_NODE_DC_SIGNALS", "ALMA_NODE_DC_MEDIA", "ALMA_NODE_DC_LEDGER", "ALMA_NODE_DC_SEND", "ALMA_NODE_DC_INPUT", "ALMA_NODE_DC_GATEWAY"} {
		t.Setenv(k, "")
	}
	env := []string{"A=1", "ALMA_GO_DISCORD_URL=http://stale", "ALMA_GO_DISCORD_BRAIN=1", "ALMA_GO_DISCORD_BOT=1"}
	if got := discordChildEnv(env, router.New(""), 24001); !reflect.DeepEqual(got, []string{"A=1", "ALMA_GO_DISCORD_URL=http://127.0.0.1:24001", "ALMA_GO_DISCORD_BRAIN=1", "ALMA_GO_DISCORD_BOT=1"}) {
		t.Fatalf("on: %v", got)
	}
	// G21b: ALMA_NODE_DC_GATEWAY keeps the bot (gateway, intake, life) in
	// Node; the brain stays Go's.
	t.Setenv("ALMA_NODE_DC_GATEWAY", "1")
	if got := discordChildEnv(env, router.New(""), 24001); !reflect.DeepEqual(got, []string{"A=1", "ALMA_GO_DISCORD_URL=http://127.0.0.1:24001", "ALMA_GO_DISCORD_BRAIN=1"}) {
		t.Fatalf("gateway in Node: %v", got)
	}
	t.Setenv("ALMA_NODE_DC_GATEWAY", "")
	if got := discordChildEnv(env, router.New("-discord"), 24001); !reflect.DeepEqual(got, []string{"A=1"}) {
		t.Fatalf("off: %v", got)
	}
	// The kill switch keeps the whole bot, wire and brain, in Node.
	t.Setenv("ALMA_NODE_DISCORD", "1")
	if got := discordChildEnv(env, router.New(""), 24001); !reflect.DeepEqual(got, []string{"A=1"}) {
		t.Fatalf("kill switch: %v", got)
	}
}

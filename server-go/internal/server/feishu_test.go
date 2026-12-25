package server

import (
	"reflect"
	"testing"

	"github.com/yetone/alma/server-go/internal/router"
)

func TestFeishuChildEnv(t *testing.T) {
	t.Setenv("ALMA_NODE_FEISHU", "")
	t.Setenv("ALMA_NODE_FS_EVENTS", "")
	env := []string{"A=1", "ALMA_GO_FEISHU_URL=http://stale", "ALMA_GO_FEISHU_BRAIN=1", "ALMA_GO_FEISHU_BOT=1"}
	if got := feishuChildEnv(env, router.New(""), 24001); !reflect.DeepEqual(got, []string{"A=1", "ALMA_GO_FEISHU_URL=http://127.0.0.1:24001", "ALMA_GO_FEISHU_BRAIN=1", "ALMA_GO_FEISHU_BOT=1"}) {
		t.Fatalf("on: %v", got)
	}
	// G21a: ALMA_NODE_FS_EVENTS keeps the bot's transport (and so its life) in
	// Node; the brain stays Go's.
	t.Setenv("ALMA_NODE_FS_EVENTS", "1")
	if got := feishuChildEnv(env, router.New(""), 24001); !reflect.DeepEqual(got, []string{"A=1", "ALMA_GO_FEISHU_URL=http://127.0.0.1:24001", "ALMA_GO_FEISHU_BRAIN=1"}) {
		t.Fatalf("events in Node: %v", got)
	}
	if got := feishuChildEnv(env, router.New("-feishu"), 24001); !reflect.DeepEqual(got, []string{"A=1"}) {
		t.Fatalf("off: %v", got)
	}
	// The kill switch keeps the whole bot, brain included, in Node.
	t.Setenv("ALMA_NODE_FEISHU", "1")
	if got := feishuChildEnv(env, router.New(""), 24001); !reflect.DeepEqual(got, []string{"A=1"}) {
		t.Fatalf("kill switch: %v", got)
	}
}

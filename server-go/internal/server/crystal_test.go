package server

import (
	"reflect"
	"testing"

	"github.com/yetone/alma/server-go/internal/router"
)

func TestCrystalChildEnv(t *testing.T) {
	env := []string{"A=1", "ALMA_GO_CRYSTAL_URL=http://stale"}
	if got := crystalChildEnv(env, router.New(""), 24001); !reflect.DeepEqual(got, []string{"A=1", "ALMA_GO_CRYSTAL_URL=http://127.0.0.1:24001"}) {
		t.Fatalf("on: %v", got)
	}
	if got := crystalChildEnv(env, router.New("-crystal"), 24001); !reflect.DeepEqual(got, []string{"A=1"}) {
		t.Fatalf("off: %v", got)
	}
}

func TestRefsChildEnv(t *testing.T) {
	env := []string{"A=1", "ALMA_GO_REFS_URL=http://stale"}
	if got := refsChildEnv(env, router.New(""), 24001); !reflect.DeepEqual(got, []string{"A=1", "ALMA_GO_REFS_URL=http://127.0.0.1:24001"}) {
		t.Fatalf("on: %v", got)
	}
	if got := refsChildEnv(env, router.New("-refs"), 24001); !reflect.DeepEqual(got, []string{"A=1"}) {
		t.Fatalf("off: %v", got)
	}
}

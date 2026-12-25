package pluginspath

import (
	"path/filepath"
	"testing"

	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

func TestPluginsPath(t *testing.T) {
	reg := router.New("")
	Register(reg)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ALMA_PLUGINS_DIR", "")
	w, err := routetest.Do(t, reg, "GET", "/api/plugins-path", "")
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(home, ".config", "astra-app", "plugins")
	o := routetest.Obj(t, reg, "GET", "/api/plugins-path", "", 200)
	if o.Val("globalPath") != want || len(o.Keys()) != 1 {
		t.Fatalf("got %s, want %s", w.Body, want)
	}
	t.Setenv("ALMA_PLUGINS_DIR", "/custom/plugins/")
	if o := routetest.Obj(t, reg, "GET", "/api/plugins-path", "", 200); o.Val("globalPath") != "/custom/plugins/" {
		t.Fatalf("env override: %v", o)
	}
}

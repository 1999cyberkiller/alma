package herdr

import (
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// 莫扬Moyang (Discord): `astra-app herdr new` made a pane whose foreground was not
// filled in yet, absent or null; the hub's next snapshot read its argv
// through a nil object and the whole server exited, again on every restart.
func TestPaneWithoutForegroundHasNoArgv(t *testing.T) {
	s := NewCoreSessions(CoreSessionsDeps{})
	for _, src := range []string{
		`{"pane_id":"w1:p2"}`,
		`{"pane_id":"w1:p2","foreground":null}`,
		`{"pane_id":"w1:p2","foreground":"zsh"}`,
	} {
		v, err := jsonx.Parse([]byte(src))
		if err != nil {
			t.Fatal(err)
		}
		pane, _ := jsonx.AsObject(v)
		if argv := fgArgv(pane); argv != nil {
			t.Errorf("%s: argv %v", src, argv)
		}
		if pid, argv, _ := s.piPidOf(pane, "claude"); pid != 0 || argv != nil {
			t.Errorf("%s: pid %v argv %v", src, pid, argv)
		}
	}
}

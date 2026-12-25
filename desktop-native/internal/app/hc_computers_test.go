package app

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

type hcFakeHosts struct {
	base  string
	hosts []herdr.RemoteHost
}

func (f hcFakeHosts) Info() (string, bool, []herdr.RemoteHost, error) {
	return "tok", true, f.hosts, nil
}
func (f hcFakeHosts) Status(id string) (herdr.TunnelStatus, error) {
	if id == "aaaaaaaaaaaaaaaa" {
		return herdr.TunnelStatus{State: herdr.TunnelReady}, nil
	}
	return herdr.TunnelStatus{State: herdr.TunnelIdle}, nil
}
func (f hcFakeHosts) Base() string { return f.base }

// The server asks the app for its remembered computers, then runs herdr's
// own calls on one through the herdr-remote proxy.
func TestHcComputersAndForward(t *testing.T) {
	var gotPath, gotBody, gotMethod string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotMethod = r.URL.Path, r.Method
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"line":"Herdr chat started: w1:p2 [claude] in \"alma\""}`))
	}))
	defer srv.Close()
	old := hcHosts
	hcHosts = func() hcRemoteHosts {
		return hcFakeHosts{base: srv.URL, hosts: []herdr.RemoteHost{{ID: "aaaaaaaaaaaaaaaa", Label: "Home PC"}, {ID: "bbbbbbbbbbbbbbbb", Label: "nas"}}}
	}
	defer func() { hcHosts = old }()

	s, out, ok := hcHandle("herdr-computers", map[string]any{})
	if !ok || s != 200 {
		t.Fatalf("herdr-computers = %d %v", s, ok)
	}
	b, _ := json.Marshal(out)
	if want := `{"computers":[{"id":"aaaaaaaaaaaaaaaa","label":"Home PC","state":"ready"},{"id":"bbbbbbbbbbbbbbbb","label":"nas","state":"idle"}]}`; string(b) != want {
		t.Fatalf("computers = %s\nwant %s", b, want)
	}

	s, out, ok = hcHandle("herdr-remote", map[string]any{"host": "aaaaaaaaaaaaaaaa", "method": "post", "path": "/api/herdr/task", "body": map[string]any{"text": "fix it", "cwd": "~/code"}})
	if !ok || s != 200 {
		t.Fatalf("herdr-remote = %d %v %v", s, ok, out)
	}
	if gotMethod != "POST" || gotPath != herdr.RemotePrefix+"tok/aaaaaaaaaaaaaaaa/api/herdr/task" {
		t.Fatalf("forwarded %s %s", gotMethod, gotPath)
	}
	if gotBody != `{"cwd":"~/code","text":"fix it"}` {
		t.Fatalf("body = %s", gotBody)
	}
	if m, _ := out.(map[string]any); m["line"] != `Herdr chat started: w1:p2 [claude] in "alma"` {
		t.Fatalf("out = %v", out)
	}

	// Only herdr's own paths.
	if s, _, _ := hcHandle("herdr-remote", map[string]any{"host": "aaaaaaaaaaaaaaaa", "path": "/api/threads"}); s != 400 {
		t.Fatalf("non-herdr path = %d, want 400", s)
	}
	if _, _, ok := hcHandle("navigate", nil); ok {
		t.Fatal("navigate must stay the browser's")
	}
}

// The card line of `astra-app herdr new --computer` names the computer, so the
// card opens the chat there; the plain line still parses as before.
func TestHcCardLineComputer(t *testing.T) {
	m := n3aHerdrLine.FindStringSubmatch(`✅ Herdr chat started: w2:p31 [claude] in "alma" on "Home PC" (aaaaaaaaaaaaaaaa)`)
	if m == nil || m[2] != "w2:p31" || m[4] != "alma" || m[5] != "aaaaaaaaaaaaaaaa" {
		t.Fatalf("match = %q", m)
	}
	m = n3aHerdrLine.FindStringSubmatch(`✅ Herdr chat started: w2:p31 [claude] in "alma"`)
	if m == nil || m[4] != "alma" || m[5] != "" {
		t.Fatalf("plain match = %q", m)
	}
}

// Without a herdr registry (a remote chat), a --computer card still opens
// the computer it names.
func TestHcCardHostComputer(t *testing.T) {
	root := New()
	host, _ := root.n3aCardHost(n3aHerdrChat{paneID: "w2:p31", workspace: "alma", computer: "aaaaaaaaaaaaaaaa"})
	if host != "aaaaaaaaaaaaaaaa" {
		t.Fatalf("host = %q", host)
	}
}

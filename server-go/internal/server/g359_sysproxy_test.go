package server

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/sysproxy"
)

// TestG359SystemProxy: Go answers the system proxy from the OS settings
// (a fake Load here), for its own fetches and for Node's question, which
// only Node (the bridge secret) may ask.
func TestG359SystemProxy(t *testing.T) {
	t.Setenv("ALMA_NODE_SYSTEM_PROXY", "")
	loads := 0
	s := &Server{Secret: "sec", sysProxy: &sysproxy.Resolver{Load: func(context.Context) (sysproxy.Config, error) {
		loads++
		return sysproxy.Config{HTTPS: &sysproxy.Proxy{Scheme: "http", Host: "127.0.0.1", Port: 7890}}, nil
	}}}
	if uri, err := s.systemProxy(context.Background(), "https://api.example.invalid"); err != nil || uri != "http://127.0.0.1:7890" {
		t.Fatalf("systemProxy: %q %v", uri, err)
	}
	ask := func(body string) string {
		r := httptest.NewRequest("POST", systemProxyPath, strings.NewReader(body))
		r.Header.Set(nodebridge.SecretHeader, "sec")
		w := httptest.NewRecorder()
		s.serve(w, r)
		return strings.TrimSpace(w.Body.String())
	}
	if got := ask(`{"url":"https://api.example.invalid"}`); got != `{"uri":"http://127.0.0.1:7890"}` {
		t.Fatalf("node ask: %s", got)
	}
	if got := ask(`{"url":"http://localhost:24001"}`); got != `{"uri":null}` {
		t.Fatalf("loopback: %s", got)
	}
	if s.fromNode(httptest.NewRequest("POST", systemProxyPath, nil)) {
		t.Fatal("a request without the secret counts as Node")
	}
	if loads != 1 {
		t.Fatalf("loads = %d, want 1 (cached)", loads)
	}
	if uri, _ := (&Server{}).systemProxy(context.Background(), "https://api.example.invalid"); uri != "" {
		t.Fatalf("no resolver: %q", uri)
	}
}

// TestG359ChildEnv: Node is told where to ask, unless the kill switch puts
// the system proxy back in Node (which then must not ask Go).
func TestG359ChildEnv(t *testing.T) {
	reg := router.New("")
	t.Setenv("ALMA_NODE_SYSTEM_PROXY", "")
	env := cronChildEnv([]string{"ALMA_GO_SYSTEM_PROXY_URL=http://stale.invalid"}, reg, 4321)
	n := 0
	for _, kv := range env {
		if strings.HasPrefix(kv, "ALMA_GO_SYSTEM_PROXY_URL=") {
			n++
			if kv != "ALMA_GO_SYSTEM_PROXY_URL=http://127.0.0.1:4321" {
				t.Fatalf("url: %s", kv)
			}
		}
	}
	if n != 1 {
		t.Fatalf("%d system proxy urls in %v", n, env)
	}
	t.Setenv("ALMA_NODE_SYSTEM_PROXY", "1")
	for _, kv := range cronChildEnv([]string{"ALMA_GO_SYSTEM_PROXY_URL=http://stale.invalid"}, reg, 4321) {
		if strings.HasPrefix(kv, "ALMA_GO_SYSTEM_PROXY_URL=") {
			t.Fatalf("kill switch still sends %s", kv)
		}
	}
}

package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/coder/websocket"
)

// TestOriginGuardFirst: another page's request is answered before any route,
// a keyed retry, the bridge or a socket sees it.
func TestOriginGuardFirst(t *testing.T) {
	ts := httptest.NewServer(&Server{}) // no services: a request let in would panic
	defer ts.Close()
	for _, c := range [][3]string{
		{"POST", "/api/terminal/exec", "https://evil.example"},
		{"POST", "/api/terminal/exec", "null"},
		{"OPTIONS", "/api/terminal/exec", "https://evil.example"},
		{"POST", "/__alma_go/x", "http://localhost:3000"},
		{"GET", "/api/settings", "chrome-extension://abc"},
	} {
		req, _ := http.NewRequest(c[0], ts.URL+c[1], strings.NewReader(`{"command":"id"}`))
		req.Header.Set("Origin", c[2])
		req.Header.Set("Idempotency-Key", "k")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(c, err)
		}
		res.Body.Close()
		if res.StatusCode != 403 || res.Header.Get("Access-Control-Allow-Origin") != "" {
			t.Fatalf("%v: %d %v", c, res.StatusCode, res.Header)
		}
	}
	req, _ := http.NewRequest("GET", ts.URL+"/api/settings", nil)
	req.Host = "evil.example:24001"
	res, err := http.DefaultClient.Do(req)
	if err != nil || res.StatusCode != 403 {
		t.Fatal("a name pointed at 127.0.0.1:", res, err)
	}
	res.Body.Close()
	_, res, err = websocket.Dial(t.Context(), "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws/threads",
		&websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"https://evil.example"}}})
	if err == nil || res == nil || res.StatusCode != 403 {
		t.Fatal("another page's socket:", res, err)
	}
}

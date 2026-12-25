//go:build contract

package contract

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Routes that would reach the internet (the proxy test's country lookup,
// Telegram's Bot API) run through ctFakeProxy, which only relays loopback
// and records what it was asked for.

func TestSettingsReset(t *testing.T) {
	c := newClient(t)
	snap := c.get("/api/settings").Want(200).Obj()
	delete(snap, "needsEmbeddingRebuild")
	t.Cleanup(func() { c.put("/api/settings", snap).Want(200) })
	marker := uniq("ct-reset")
	c.put("/api/settings", map[string]any{"chat": map[string]any{"defaultModel": marker}}).Want(200)

	// route: POST /api/settings/reset
	r := c.post("/api/settings/reset", nil).Want(204)
	if len(r.Body) != 0 {
		t.Fatalf("reset answered a body: %q", r.Body)
	}
	// A second reset finds no row.
	errContains(t, c.post("/api/settings/reset", nil).Want(404), "No settings found to reset")

	after := c.get("/api/settings").Want(200).Obj()
	if dig(after, "chat", "defaultModel") == marker {
		t.Fatalf("reset kept chat.defaultModel")
	}
	// The row is gone: GET answers {} until the next PUT stores settings.
	if len(after) != 0 {
		t.Fatalf("settings after reset: %v, want {}", after)
	}
}

func TestSettingsTestProxyValidation(t *testing.T) {
	c := newClient(t)
	// route: POST /api/settings/test-proxy
	assertShape(t, "no proxy", c.post("/api/settings/test-proxy", map[string]any{}).Want(200).Obj(), obj{"ok": false, "error": "Proxy disabled"})
	assertShape(t, "disabled", c.post("/api/settings/test-proxy", map[string]any{"proxy": map[string]any{"enabled": false, "host": "127.0.0.1", "port": 1}}).Want(200).Obj(),
		obj{"ok": false, "error": "Proxy disabled"})
	assertShape(t, "no host", c.post("/api/settings/test-proxy", map[string]any{"proxy": map[string]any{"enabled": true, "type": "http", "host": "", "port": 8080}}).Want(200).Obj(),
		obj{"ok": false, "error": "Proxy host/port required"})
}

func TestSettingsTestProxyThroughFakeProxy(t *testing.T) {
	c := newClient(t)
	fp := ctStartFakeProxy(t)
	status := http.StatusOK
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		w.Write([]byte(" 203.0.113.7\n"))
	}))
	t.Cleanup(target.Close)
	proxy := map[string]any{"enabled": true, "type": "http", "host": "127.0.0.1", "port": fp.Port}

	// route: POST /api/settings/test-proxy
	r := c.post("/api/settings/test-proxy", map[string]any{"proxy": proxy, "url": target.URL + "/ip", "timeoutMs": 5000}).Want(200).Obj()
	assertShape(t, "proxy ok", r, obj{"ok": true, "status": 200.0, "latencyMs": "number", "ip": "203.0.113.7"})
	if _, ok := r["countryCode"]; ok {
		t.Fatalf("country resolved although the lookup was refused: %v", r)
	}
	if !fp.asked(strings.TrimPrefix(target.URL, "http://")) {
		t.Fatalf("test request did not go through the proxy: %q", fp.Targets())
	}
	// The country lookup goes through the same proxy.
	if !fp.asked("api.country.is") {
		t.Fatalf("country lookup bypassed the proxy: %q", fp.Targets())
	}

	status = http.StatusServiceUnavailable
	r = c.post("/api/settings/test-proxy", map[string]any{"proxy": proxy, "url": target.URL + "/ip", "timeoutMs": 5000}).Want(200).Obj()
	assertShape(t, "proxy 503", r, obj{"ok": false, "status": 503.0, "latencyMs": "number", "error": "HTTP 503"})

	// A proxy that is not listening.
	dead := map[string]any{"enabled": true, "type": "http", "host": "127.0.0.1", "port": ctClosedPort(t)}
	r = c.post("/api/settings/test-proxy", map[string]any{"proxy": dead, "url": target.URL + "/ip", "timeoutMs": 5000}).Want(200).Obj()
	assertShape(t, "dead proxy", r, obj{"ok": false, "error": "string"})
	if _, ok := r["status"]; ok {
		t.Fatalf("dead proxy reported an HTTP status: %v", r)
	}
}

func TestSettingsTestTelegram(t *testing.T) {
	c := newClient(t)
	// route: POST /api/settings/test-telegram
	assertShape(t, "no token", c.post("/api/settings/test-telegram", map[string]any{}).Want(200).Obj(), obj{"ok": false, "error": "Bot token is required"})

	// With a token the Bot API is asked; contract.sh points
	// https://api.telegram.org at the auth mock's port (ALMA_TEST_AUTH_BASE),
	// which nothing serves here: the failure is reported in-band.
	// TestCtTelegramB19 covers the answers against a serving mock.
	r := c.post("/api/settings/test-telegram", map[string]any{"botToken": "123456:ct-fake-token"}).Want(200).Obj()
	assertShape(t, "unreachable", r, obj{"ok": false, "error": "string"})
}

func TestSettingsDetectTelegramUsers(t *testing.T) {
	c := newClient(t)
	// route: POST /api/settings/detect-telegram-users
	base := c.post("/api/settings/detect-telegram-users", nil).Want(200).Obj()
	assertShape(t, "detect", base, obj{"ok": true, "users": arr{obj{"id": "string", "firstName": "string"}}})

	home := ctSandboxHome(t, c)
	dir := filepath.Join(home, ".config", "astra-app", "people")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	tid := strconv.FormatInt(time.Now().UnixNano(), 10)
	file := filepath.Join(dir, uniq("ct-person")+".md")
	body := "---\ndisplay_name: \"CT Person\"\ntelegram_id: \"" + tid + "\"\nusername: ctperson\n---\nnotes\n"
	if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(file) })

	got := c.post("/api/settings/detect-telegram-users", nil).Want(200).Obj()
	var found map[string]any
	for _, u := range got["users"].([]any) {
		if dig(u, "id") == tid {
			found = u.(map[string]any)
		}
	}
	if found == nil {
		t.Fatalf("detect-telegram-users lacks telegram_id %s: %v", tid, got["users"])
	}
	assertShape(t, "detected person", found, obj{"id": tid, "firstName": "CT Person", "username": "ctperson"})
}

package mobilerelay

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

func page(t *testing.T, reg *router.Registry, q string, status int, contains string) {
	t.Helper()
	w, err := routetest.Do(t, reg, "GET", "/api/mobile-relay/oauth-callback"+q, "")
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	if w.Code != status || w.Header().Get("Content-Type") != "text/html; charset=utf-8" || !strings.Contains(w.Body.String(), contains) {
		t.Fatalf("%s: %d %s %s", q, w.Code, w.Header().Get("Content-Type"), w.Body)
	}
}

func TestOAuthConnectAccount(t *testing.T) {
	reg, _ := setup(t, "")
	want(t, reg, "/api/mobile-relay/connect-account", "", 200,
		`{"url":"https://community.alma.now/connect-desktop?redirect_port=24001&state=st1","state":"st1"}`)
}

func TestOAuthCallbackPages(t *testing.T) {
	reg, f := setup(t, `{"mobileRelay":{"serverUrl":"http://127.0.0.1:1/","e2eEncryption":false}}`)
	tok := ctToken("a@example.invalid")
	page(t, reg, "", 400, msgStaleHTML)
	page(t, reg, "?state=nope&token="+tok, 400, msgStaleHTML)
	want(t, reg, "/api/mobile-relay/connect-account", "", 200, `{"url":"https://community.alma.now/connect-desktop?redirect_port=24001&state=st1","state":"st1"}`)
	page(t, reg, "?state=st1&token=a.b.c", 400, "malformed")
	page(t, reg, "?state=st1&token="+tok, 400, msgStaleHTML) // spent
	if f.syncs != 0 {
		t.Fatalf("a failed callback wrote: %d syncs", f.syncs)
	}
	want(t, reg, "/api/mobile-relay/connect-account", "", 200, `{"url":"https://community.alma.now/connect-desktop?redirect_port=24001&state=st2","state":"st2"}`)
	page(t, reg, "?state=st2&state=st2&token="+tok, 400, msgStaleHTML) // "st2,st2"
	page(t, reg, "?token="+tok+"&state=st2", 200, "Remote access is signed in and running.")
	if f.syncs != 1 {
		t.Fatalf("%d syncs", f.syncs)
	}
	if got := stored(t, f); got != `{"mobileRelay":{"serverUrl":"http://127.0.0.1:1","e2eEncryption":false,"enabled":true,"connectCode":"code1","registrationKey":"`+tok+`"}}` {
		t.Fatal(got)
	}
	// The team purpose keeps Remote Access as it was.
	reg, f = setup(t, "")
	f.oauth.Begin(true)
	page(t, reg, "?state=st1&token="+tok, 200, "Your team can now reach this Alma")
	if got := stored(t, f); got != `{"mobileRelay":{"enabled":false,"serverUrl":"https://relay.alma.now","connectCode":"","registrationKey":"`+tok+`","e2eEncryption":true}}` {
		t.Fatal(got)
	}
}

func TestOAuthExpiryAndDefers(t *testing.T) {
	reg, f := setup(t, "")
	at := time.UnixMilli(1_000_000_000_000)
	f.oauth.now = func() time.Time { return at }
	f.oauth.Begin(false)
	at = at.Add(stateTTL)
	f.oauth.Begin(false) // st2; st1 is still exactly at its expiry
	at = at.Add(time.Millisecond)
	tok := ctToken("a@example.invalid")
	page(t, reg, "?state=st1&token="+tok, 400, msgStaleHTML)
	// Node down: deferred before the state is spent, so a retry once Node
	// is back still works.
	f.fail = true
	if _, err := routetest.Do(t, reg, "GET", "/api/mobile-relay/oauth-callback?state=st2&token="+tok, ""); !errors.Is(err, httpx.ErrDefer) {
		t.Fatalf("Node down: %v", err)
	}
	f.fail = false
	page(t, reg, "?state=st2&token="+tok, 200, "Alma is connected")
	for _, q := range []string{"?a;b", "?state=%zz"} {
		if _, err := routetest.Do(t, reg, "GET", "/api/mobile-relay/oauth-callback"+q, ""); !errors.Is(err, httpx.ErrDefer) {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func TestRenderCallbackPage(t *testing.T) {
	got := RenderCallbackPage(false, `a<b>&"c'`, "m", "https://x.invalid//")
	for _, s := range []string{`<title>a&lt;b&gt;&amp;&quot;c&#39; — Alma</title><link rel="icon" href="https://x.invalid/alma.png">`, `<h1>a&lt;b&gt;&amp;&quot;c&#39;</h1><p>m</p></main>`} {
		if !strings.Contains(got, s) {
			t.Fatalf("missing %s in %s", s, got)
		}
	}
	if strings.Contains(got, "hint\">") || !strings.Contains(RenderCallbackPage(true, "t", "m", "u"), `<p>m</p><p class="hint">You can close this tab.</p></main>`) {
		t.Fatal("hint")
	}
}

func TestLooksLikeRelayToken(t *testing.T) {
	for tok, ok := range map[string]bool{"a.b.c": false, "aaaaaaaa.bbbbbbbb.ccc": true, "aaaaaaaa.bbbbbbbb.cc": false, "aaaaaaaa.bbbbbbbb.cccc.d": false, "😀😀😀😀😀.😀😀😀😀😀.": true} {
		if looksLikeRelayToken(tok) != ok {
			t.Fatalf("%q: %v", tok, !ok)
		}
	}
}

// msgStaleHTML is msgStale as the page escapes it (no character to escape).
const msgStaleHTML = "This sign-in link is stale"

func ctToken(email string) string {
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	return enc(`{"alg":"none"}`) + "." + enc(`{"email":"`+email+`"}`) + "." + enc("sig")
}

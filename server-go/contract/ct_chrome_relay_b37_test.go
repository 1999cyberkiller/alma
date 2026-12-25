//go:build contract

package contract

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// B37: the chrome-relay routes and /ws/browser-relay, byte for byte. A
// scripted peer plays the extension and answers some requests with odd
// values (no result, null, the wrong types, error shapes); the routes'
// answers, the requests the peer received and the screenshots written are
// recorded in node mode (CT_UPDATE_GOLDEN=1). Normalized: the token, the
// sandbox, the screenshot file name and the request ids.

// b37Ext answers like the extension, except where script names a raw reply
// (the JSON members after "id") for a method or a "cdp:"+CDP method.
type b37Ext struct {
	mu     sync.Mutex
	script map[string]string
}

func (e *b37Ext) set(key, raw string) {
	e.mu.Lock()
	e.script[key] = raw
	e.mu.Unlock()
}

func (e *b37Ext) clear() {
	e.mu.Lock()
	e.script = map[string]string{}
	e.mu.Unlock()
}

func (e *b37Ext) handle(p *ctPeer, m map[string]any) {
	id, _ := m["id"].(string)
	method, _ := m["method"].(string)
	if id == "" || method == "" {
		return
	}
	key := method
	if method == "cdp.send" {
		key = "cdp:" + str(dig(m, "params", "method"))
	}
	e.mu.Lock()
	raw, ok := e.script[key]
	e.mu.Unlock()
	if !ok {
		fakeExtension(p, m)
		return
	}
	idj, _ := json.Marshal(id)
	frame := `{"id":` + string(idj)
	if raw != "" {
		frame += "," + raw
	}
	frame += "}"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = p.conn.Write(ctx, websocket.MessageText, []byte(frame))
}

var b37Iter = regexp.MustCompile(`"[A-Za-z_$][\w$]* is not iterable"`)

var b37Shot = regexp.MustCompile(`"path":"[^"]*alma-screenshot-\d+\.png"`)

func TestCtChromeRelayB37(t *testing.T) {
	c := newClient(t)
	crSkipIfRealExtension(t, c)
	sandbox := b33Sandbox(t)
	rec := &b32Rec{}
	// These bodies carry the sandbox and the token, so their ETag changes
	// from run to run.
	noEtag := func(res *ctResp) *ctResp { res.Header.Del("Etag"); return res }
	// chromeExtensionDir: ~/astra-app/chrome-extension on macOS and Windows,
	// Alma's data dir on Linux (no legacy copy in this sandbox). A body that
	// carries it is as long as the sandbox path, so its length is masked.
	extDir := filepath.Join(sandbox, "astra-app", "chrome-extension")
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		extDir = filepath.Join(os.Getenv("ALMA_CT_DATA"), "chrome-extension")
	}
	withExt := func(res *ctResp) *ctResp {
		if strings.Contains(string(res.Body), extDir) {
			res.Header.Set("Content-Length", "<len>")
		}
		return noEtag(res)
	}
	rec.repl = append(rec.repl, extDir, "<EXTDIR>", sandbox, "<SANDBOX>")
	port := strings.TrimPrefix(ctBase[strings.LastIndex(ctBase, ":"):], ":")

	// ---- not connected ------------------------------------------------------
	// route: GET /api/chrome-relay/status
	rec.resp("status", withExt(c.get("/api/chrome-relay/status")), true)
	// route: GET /api/chrome-relay/extension-path
	rec.resp("extension-path", withExt(c.get("/api/chrome-relay/extension-path")), true)
	cfg, _ := os.ReadFile(filepath.Join(extDir, "config.json"))
	tok := crToken(c)
	rec.repl = append(rec.repl, tok, "<TOKEN>")
	var cfgv struct{ Token string }
	_ = json.Unmarshal(cfg, &cfgv)
	rec.line("config.json token is the current one: %v", cfgv.Token == tok)
	// Go writes the port this server is on; Node always wrote 24001.
	wantPort := port
	if ctServer() != "go" {
		wantPort = "24001"
	}
	rec.line("config.json %s", strings.NewReplacer(`"token": "`+cfgv.Token+`"`, `"token": "<CFGTOKEN>"`,
		`"port": `+wantPort+`,`, `"port": <PORT>,`).Replace(string(cfg)))
	// route: GET /api/chrome-relay/token
	rec.resp("token", noEtag(c.get("/api/chrome-relay/token")), true)
	// route: POST /api/chrome-relay/token/regenerate
	rg := c.post("/api/chrome-relay/token/regenerate", nil)
	tok2 := str(rg.Obj()["token"])
	rec.repl = append(rec.repl, tok2, "<TOKEN2>")
	rec.resp("regenerate", noEtag(rg), true)
	rec.resp("token after regenerate", c.get("/api/chrome-relay/token"), false)
	// A form body and an empty JSON body change nothing.
	rec.resp("status form", b33Raw(t, c, "GET", "/api/chrome-relay/status", "", "a=1"), false)
	rec.resp("tabs form", b37Form(t, c, "/api/chrome-relay/tabs", "a=1"), false)
	// Express's HTML error page carries the bundle's stack: keep the message.
	bad := b33Raw(t, c, "POST", "/api/chrome-relay/tabs", "application/json", "{")
	if m := b34HTMLErr.FindSubmatch(bad.Body); m != nil {
		bad.Body = append([]byte("<html error> "), m[1]...)
		bad.Header.Del("Content-Length")
	}
	rec.resp("tabs bad json", bad, false)

	// route: GET /api/browser-relay/config
	for _, origins := range [][]string{nil, {"chrome-extension://ct"}, {"https://ct.example"}, {"chrome-extension://ct", "https://ct.example"}, {"https://ct.example", "chrome-extension://ct"}, {""}} {
		req, _ := http.NewRequest("GET", ctBase+"/api/browser-relay/config", nil)
		for _, o := range origins {
			req.Header.Add("Origin", o)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		b := strings.ReplaceAll(string(raw), `"port":`+port+",", `"port":"<PORT>",`)
		rec.line("config origins %q -> %d %s", origins, resp.StatusCode, b)
	}

	// ---- connected ------------------------------------------------------------
	ext := &b37Ext{script: map[string]string{}}
	// route: WS /ws/browser-relay
	p := peerDial(t, "/ws/browser-relay?token="+url.QueryEscape(tok2), ext.handle)
	eventually(t, 5*time.Second, "relay connected", func() bool { return crConnected(c) })
	t.Cleanup(func() {
		p.close()
		eventually(t, 5*time.Second, "relay disconnected", func() bool { return !crConnected(c) })
	})
	_ = p.send(map[string]any{"type": "status", "attachedTabs": []any{1, "x", nil}})
	eventually(t, 5*time.Second, "attachedTabs", func() bool {
		a, _ := c.get("/api/chrome-relay/status").Obj()["attachedTabs"].([]any)
		return len(a) == 3
	})
	_ = p.send(map[string]any{"type": "status", "attachedTabs": "nope"})
	_ = p.send(map[string]any{"type": "ping"})
	p.waitMsg(5*time.Second, "pong", func(m map[string]any) bool { return m["type"] == "pong" })
	rec.resp("status connected", c.get("/api/chrome-relay/status"), false)

	mark := 0
	call := func(label, path string, body any) {
		t.Helper()
		var res *ctResp
		if s, ok := body.(string); ok {
			res = b33Raw(t, c, "POST", path, "application/json", s)
		} else {
			res = c.post(path, body)
		}
		// A TypeError names the bundle's minified variable.
		res.Body = b37Iter.ReplaceAll(res.Body, []byte(`"<VAR> is not iterable"`))
		rec.resp(label, res, false)
		// The requests the extension saw, in order.
		msgs := p.received(func(m map[string]any) bool { _, ok := m["id"]; return ok })
		for _, m := range msgs[mark:] {
			params, _ := json.Marshal(m["params"])
			id := str(m["id"])
			if !regexp.MustCompile(`^req_\d+_\d+$`).MatchString(id) {
				t.Errorf("request id %q", id)
			}
			rec.line("  > %s %s", m["method"], params)
		}
		mark = len(msgs)
	}
	shot := func(label string, body any) {
		t.Helper()
		res := c.post("/api/chrome-relay/screenshot", body)
		if m := b37Shot.FindSubmatch(res.Body); m != nil {
			p := string(m[0][len(`"path":"`) : len(m[0])-1])
			b, err := os.ReadFile(p)
			rec.line("%s file %x %v in tmpdir=%v", label, b, err, filepath.Clean(filepath.Dir(p)) == filepath.Clean(os.TempDir()))
			_ = os.Remove(p)
		}
		res.Body = b37Shot.ReplaceAll(res.Body, []byte(`"path":"<TMP>/alma-screenshot-<MS>.png"`))
		rec.resp(label, res, false)
		mark = len(p.received(func(m map[string]any) bool { _, ok := m["id"]; return ok }))
	}

	// route: POST /api/chrome-relay/tabs
	call("tabs", "/api/chrome-relay/tabs", nil)
	for _, raw := range []string{``, `"result":null`, `"result":"ab"`, `"error":"plain"`, `"error":{"message":""}`, `"error":{"code":5}`,
		`"error":7`, `"error":[1,"a"]`, `"error":{"message":5}`, `"error":{"message":["x",null]}`, `"error":0,"result":[1]`, `"error":""`} {
		ext.set("tabs.list", raw)
		call("tabs "+raw, "/api/chrome-relay/tabs", nil)
	}
	ext.clear()

	// route: POST /api/chrome-relay/navigate
	call("navigate", "/api/chrome-relay/navigate", map[string]any{"tabId": 1, "url": "https://ct.example/n"})
	call("navigate no url", "/api/chrome-relay/navigate", map[string]any{"tabId": "1"})
	for _, raw := range []string{``, `"result":null`, `"result":0`, `"result":"s"`} {
		ext.set("tabs.navigate", raw)
		res := c.post("/api/chrome-relay/navigate", map[string]any{"tabId": 1})
		rec.resp("navigate "+raw, res, true)
	}
	ext.clear()
	call("navigate empty", "/api/chrome-relay/navigate", nil)
	rec.resp("navigate urlencoded", b37Form(t, c, "/api/chrome-relay/navigate", "tabId=1&url=https%3A%2F%2Fct.example%2Ff"), false)
	mark = len(p.received(func(m map[string]any) bool { _, ok := m["id"]; return ok }))

	// route: POST /api/chrome-relay/tabs/create
	call("create", "/api/chrome-relay/tabs/create", map[string]any{"url": "https://ct.example/new"})
	call("create no url", "/api/chrome-relay/tabs/create", map[string]any{"url": ""})
	for _, raw := range []string{``, `"result":null`, `"result":"tab"`, `"result":{"url":"x"}`, `"result":{"id":1,"url":"u","title":"t","extra":[1]}`, `"error":"no tab"`} {
		ext.set("tabs.create", raw)
		call("create "+raw, "/api/chrome-relay/tabs/create", map[string]any{})
	}
	ext.set("tabs.create", `"result":{"id":7,"url":"","title":"","active":true}`)
	ext.set("tabs.list", `"result":[{"id":7,"url":"chrome://newtab/","title":"New"},{"id":"7"}]`)
	// Never settles: the last poll's values after 5 s (the polls' count follows the clock).
	b37Slow(t, func() { rec.resp("create newtab", c.post("/api/chrome-relay/tabs/create", map[string]any{}), false) })
	mark = len(p.received(func(m map[string]any) bool { _, ok := m["id"]; return ok }))
	ext.set("tabs.list", `"result":5`)
	call("create list not array", "/api/chrome-relay/tabs/create", map[string]any{})
	ext.set("tabs.list", `"result":[null]`)
	call("create list null", "/api/chrome-relay/tabs/create", map[string]any{})
	ext.set("tabs.list", `"error":"gone"`)
	call("create list fails", "/api/chrome-relay/tabs/create", map[string]any{})
	ext.clear()

	// route: POST /api/chrome-relay/screenshot
	shot("screenshot", map[string]any{"tabId": 1})
	shot("screenshot 99", map[string]any{"tabId": 99})
	for _, raw := range []string{
		``, `"result":null`, `"result":{}`, `"result":{"success":true}`, `"result":{"success":true,"image_base64":""}`,
		`"result":{"success":false,"error":{"m":1}}`,
		`"result":{"success":1,"image_base64":"aGVs bG8=YQ","url":null,"width":"w"}`,
		`"result":{"success":true,"image_base64":"_-8/+YWJ"}`,
		`"result":{"success":true,"image_base64":"Y"}`,
		`"result":{"success":true,"image_base64":[1,256,-1,"2",3.7,"x",null,true]}`,
		`"result":{"success":true,"image_base64":5}`,
		`"result":{"success":true,"image_base64":-0}`,
		`"result":{"success":true,"image_base64":1.5e300}`,
		`"result":{"success":true,"image_base64":true}`,
		`"result":{"success":true,"image_base64":{"a":1}}`,
		`"result":"str"`,
		`"error":"no shot"`,
	} {
		ext.set("tabs.screenshot", raw)
		shot("screenshot "+raw, map[string]any{})
	}
	ext.clear()

	// route: POST /api/chrome-relay/eval
	call("eval", "/api/chrome-relay/eval", map[string]any{"tabId": 1, "code": "ct-eval"})
	call("eval undefined", "/api/chrome-relay/eval", map[string]any{"tabId": 1, "code": "ct-undefined"})
	call("eval throw", "/api/chrome-relay/eval", map[string]any{"tabId": 1, "code": "ct-throw"})
	call("eval bad tab", "/api/chrome-relay/eval", map[string]any{"tabId": crBadTab, "code": "1"})
	call("eval no code", "/api/chrome-relay/eval", map[string]any{})
	for _, c2 := range []struct{ eval, other string }{
		{`"result":{"result":{"type":"object","value":{"b":[1,"é",null],"a":{}}}}`, ""},
		{`"result":{"result":{"type":"number","value":1.5}}`, ""},
		{`"result":{"result":{"type":"object","subtype":"null","value":null}}`, ""},
		{`"result":{"result":{"type":"undefined","value":null}}`, ""},
		{`"result":{"result":{"type":"undefined"}}`, ""},
		{`"result":{"result":{"subtype":"undefined"}}`, ""},
		{`"result":{"result":{"type":"symbol","description":"Symbol(x)"}}`, ""},
		{`"result":{"exceptionDetails":{"text":"T"}}`, ""},
		{`"result":{"exceptionDetails":{}}`, ""},
		{`"result":{"exceptionDetails":{"exception":{"description":""},"text":""}}`, ""},
		{`"result":null`, ""},
		{``, ""},
		{`"result":{"result":{"type":"object","subtype":"promise","objectId":"p1"}}`, `"result":{"result":{"type":"string","value":"settled"}}`},
		{`"result":{"result":{"type":"object","subtype":"promise","objectId":"p1"}}`, `"result":{"exceptionDetails":{"exception":{"description":"Error: rejected"}}}`},
		{`"result":{"result":{"type":"object","subtype":"promise","objectId":"p1"}}`, `"result":{"exceptionDetails":{}}`},
		{`"result":{"result":{"type":"object","subtype":"promise","objectId":"p1"}}`, `"error":"await failed"`},
		{`"result":{"result":{"type":"object","subtype":"promise","objectId":"p1"}}`, ``},
		{`"result":{"result":{"type":"object","className":"Object","objectId":"o1"}}`, `"result":{"result":{"type":"object","value":{"k":"v"}}}`},
		{`"result":{"result":{"type":"object","className":"Window","objectId":"o1"}}`, `"result":{}`},
		{`"result":{"result":{"type":"object","objectId":"o1"}}`, `"error":"cyclic"`},
	} {
		ext.set("cdp:Runtime.evaluate", c2.eval)
		if c2.other != "" || strings.Contains(c2.eval, "objectId") {
			ext.set("cdp:Runtime.awaitPromise", c2.other)
			ext.set("cdp:Runtime.callFunctionOn", c2.other)
		}
		call("eval "+c2.eval+" / "+c2.other, "/api/chrome-relay/eval", map[string]any{"tabId": 1, "code": "x"})
	}
	ext.clear()

	// route: POST /api/chrome-relay/scroll
	for _, b := range []string{`{"tabId":1}`, `{"tabId":1,"direction":"up"}`, `{"tabId":1,"direction":"up","amount":"30"}`,
		`{"tabId":1,"direction":"up","amount":null}`, `{"tabId":1,"direction":"up","amount":"x"}`, `{"tabId":1,"direction":"up","amount":[7]}`,
		`{"tabId":1,"direction":"up","amount":{"a":1}}`, `{"tabId":1,"direction":"up","amount":{"toString":1}}`, `{"tabId":1,"amount":null}`,
		`{"tabId":1,"amount":[1,[2,null]]}`, `{"tabId":1,"amount":{"a":1}}`, `{"tabId":1,"amount":{"toString":1}}`, `{"tabId":1,"amount":1e21}`,
		`{"tabId":1,"amount":0.000001}`, `{"tabId":1,"amount":1e-7}`, `{"tabId":1,"direction":"up","amount":-0}`, `{"tabId":1,"amount":true}`,
		`{"tabId":13}`} {
		call("scroll "+b, "/api/chrome-relay/scroll", b)
	}

	// route: POST /api/chrome-relay/back
	call("back", "/api/chrome-relay/back", map[string]any{"tabId": 1})
	call("back bad", "/api/chrome-relay/back", map[string]any{"tabId": crBadTab})
	// route: POST /api/chrome-relay/forward
	call("forward", "/api/chrome-relay/forward", map[string]any{"tabId": 1})
	call("forward bad", "/api/chrome-relay/forward", map[string]any{"tabId": crBadTab})

	// route: POST /api/chrome-relay/upload
	call("upload", "/api/chrome-relay/upload", map[string]any{"tabId": 1, "filePath": "/tmp/ct.txt"})
	call("upload no file", "/api/chrome-relay/upload", map[string]any{"tabId": 1, "selector": "#f"})
	call("upload bad", "/api/chrome-relay/upload", map[string]any{"tabId": crBadTab, "filePath": "/tmp/ct.txt"})
	for _, s := range []struct{ doc, query, eval string }{
		{`"result":{}`, "", ""},
		{`"result":{"root":{"nodeId":0}}`, "", ""},
		{`"result":{"root":{"nodeId":1}}`, `"result":{"nodeId":0}`, `"result":{"result":{"value":false}}`},
		{`"result":{"root":{"nodeId":1}}`, `"result":{}`, `"result":{"result":{"value":true}}`},
		{`"result":{"root":{"nodeId":1}}`, `"result":null`, `"error":"eval failed"`},
		{`"result":{"root":{"nodeId":"r"}}`, `"error":"query failed"`, ""},
		{`"error":{"message":"no doc"}`, "", ""},
	} {
		ext.set("cdp:DOM.getDocument", s.doc)
		if s.query != "" {
			ext.set("cdp:DOM.querySelector", s.query)
		}
		if s.eval != "" {
			ext.set("cdp:Runtime.evaluate", s.eval)
		}
		call("upload "+s.doc+" / "+s.query+" / "+s.eval, "/api/chrome-relay/upload", map[string]any{"tabId": 1, "selector": "a[name='q']", "filePath": []any{"/a", 1}})
		ext.clear()
	}
	ext.set("cdp:DOM.setFileInputFiles", `"error":"denied"`)
	call("upload set fails", "/api/chrome-relay/upload", map[string]any{"tabId": 1})
	ext.clear()

	// route: POST /api/chrome-relay/detach
	call("detach", "/api/chrome-relay/detach", map[string]any{"tabId": 1})
	call("detach bad", "/api/chrome-relay/detach", map[string]any{"tabId": crBadTab})
	for _, raw := range []string{``, `"result":null`, `"result":false`} {
		ext.set("debugger.detach", raw)
		res := c.post("/api/chrome-relay/detach", map[string]any{"tabId": 1})
		rec.resp("detach "+raw, res, true)
	}
	ext.clear()
	mark = len(p.received(func(m map[string]any) bool { _, ok := m["id"]; return ok }))

	// route: POST /api/chrome-relay/detach-all
	call("detach-all", "/api/chrome-relay/detach-all", nil)
	for _, raw := range []string{`"result":[]`, `"result":"ab"`, `"result":5`, `"result":null`, `"result":{}`, `"result":[null]`, `"result":[1,{"id":13},{"id":"s"}]`, `"error":"x"`} {
		ext.set("tabs.list", raw)
		call("detach-all "+raw, "/api/chrome-relay/detach-all", nil)
	}
	ext.clear()

	// ---- the extension goes away ----------------------------------------------
	// A second extension replaces the first; the first's late frames change nothing.
	p2 := peerDial(t, "/ws/browser-relay?token="+tok2, (&b37Ext{script: map[string]string{}}).handle)
	if code, ok := p.waitClosed(5 * time.Second); !ok {
		t.Fatalf("the replaced extension stays open")
	} else {
		rec.line("replaced extension closed %d", code)
	}
	rec.resp("status replaced", c.get("/api/chrome-relay/status"), false)
	p2.close()
	eventually(t, 5*time.Second, "relay disconnected", func() bool { return !crConnected(c) })
	// Go also says that one has been connected: the guide then asks for the
	// browser to be opened, not for the extension to be added.
	gone := c.get("/api/chrome-relay/status")
	if ctServer() == "go" {
		if gone.Obj()["seen"] != true {
			t.Errorf("status after the extension went away says nothing of it: %s", gone.Body)
		}
		gone.Body = []byte(strings.Replace(string(gone.Body), `,"seen":true`, "", 1))
	}
	rec.resp("status gone", gone, false)
	call2 := c.post("/api/chrome-relay/tabs", nil)
	rec.resp("tabs gone", call2, false)
	rec.line("lines %s", strconv.Itoa(len(rec.lines)))
	goldenCompare(t, "chrome-relay-b37.golden.txt", rec.lines)
}

// b37Form posts an urlencoded body.
func b37Form(t *testing.T, c *ctClient, path, body string) *ctResp {
	t.Helper()
	return b33Raw(t, c, "POST", path, "application/x-www-form-urlencoded", body)
}

// b37Slow runs fn, which waits out the 5 s tab-metadata patience.
func b37Slow(t *testing.T, fn func()) {
	t.Helper()
	start := time.Now()
	fn()
	if d := time.Since(start); d < 4500*time.Millisecond || d > 9*time.Second {
		t.Errorf("tab metadata wait took %v", d)
	}
}

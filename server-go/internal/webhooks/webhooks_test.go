package webhooks

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"

	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

var now0 = time.Unix(1_800_000_000, 0)

func hm(key []byte, s string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(s))
	return hex.EncodeToString(m.Sum(nil))
}

func TestVerifyKinds(t *testing.T) {
	body := []byte(`{"a":1}`)
	sec := "s3cret-key"
	ts := strconv.FormatInt(now0.Unix(), 10)
	stale := strconv.FormatInt(now0.Add(-10*time.Minute).Unix(), 10)
	std := base64.StdEncoding.EncodeToString([]byte("raw-standard-key"))
	stdSig := func(id, ts string) string {
		m := hmac.New(sha256.New, []byte("raw-standard-key"))
		m.Write([]byte(id + "." + ts + "." + string(body)))
		return "v1," + base64.StdEncoding.EncodeToString(m.Sum(nil))
	}
	cases := []struct {
		name, kind, secret string
		h                  map[string]string
		q                  string
		want               error
	}{
		{"hmac", VerifyHMAC, sec, map[string]string{"X-Alma-Signature": Sign(sec, body)}, "", nil},
		{"hmac via github header", VerifyHMAC, sec, map[string]string{"X-Hub-Signature-256": Sign(sec, body)}, "", nil},
		{"hmac bad", VerifyHMAC, sec, map[string]string{"X-Alma-Signature": Sign("other-key", body)}, "", errBadSignature},
		{"hmac missing", VerifyHMAC, sec, nil, "", errNoSignature},
		{"github", VerifyGitHub, sec, map[string]string{"X-Hub-Signature-256": "sha256=" + hm([]byte(sec), string(body))}, "", nil},
		{"github ignores X-Alma-Signature", VerifyGitHub, sec, map[string]string{"X-Alma-Signature": Sign(sec, body)}, "", errNoSignature},
		{"stripe", VerifyStripe, sec, map[string]string{"Stripe-Signature": "t=" + ts + ",v1=deadbeef,v1=" + hm([]byte(sec), ts+"."+string(body))}, "", nil},
		{"stripe stale", VerifyStripe, sec, map[string]string{"Stripe-Signature": "t=" + stale + ",v1=" + hm([]byte(sec), stale+"."+string(body))}, "", errStale},
		{"slack", VerifySlack, sec, map[string]string{"X-Slack-Request-Timestamp": ts, "X-Slack-Signature": "v0=" + hm([]byte(sec), "v0:"+ts+":"+string(body))}, "", nil},
		{"slack bad", VerifySlack, sec, map[string]string{"X-Slack-Request-Timestamp": ts, "X-Slack-Signature": "v0=" + hm([]byte(sec), "v0:"+ts+":x")}, "", errBadSignature},
		{"standard", VerifyStandard, "whsec_" + std, map[string]string{"Webhook-Id": "msg_1", "Webhook-Timestamp": ts, "Webhook-Signature": "v1,AAAA " + stdSig("msg_1", ts)}, "", nil},
		{"svix headers", VerifyStandard, "whsec_" + std, map[string]string{"Svix-Id": "msg_2", "Svix-Timestamp": ts, "Svix-Signature": stdSig("msg_2", ts)}, "", nil},
		{"standard stale", VerifyStandard, "whsec_" + std, map[string]string{"Webhook-Id": "m", "Webhook-Timestamp": stale, "Webhook-Signature": stdSig("m", stale)}, "", errStale},
		{"token bearer", VerifyToken, sec, map[string]string{"Authorization": "Bearer " + sec}, "", nil},
		{"token gitlab", VerifyToken, sec, map[string]string{"X-Gitlab-Token": sec}, "", nil},
		{"token query", VerifyToken, sec, nil, "token=" + sec, nil},
		{"token wrong", VerifyToken, sec, map[string]string{"X-Alma-Token": "nope-nope"}, "", errBadSignature},
	}
	for _, c := range cases {
		h := http.Header{}
		for k, v := range c.h {
			h.Set(k, v)
		}
		q, _ := url.ParseQuery(c.q)
		if got := Verify(c.kind, c.secret, h, q, body, now0); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
	if Verify(VerifyHMAC, "", http.Header{}, nil, body, now0) == nil {
		t.Error("an empty secret verified")
	}
}

func TestParse(t *testing.T) {
	h := http.Header{}
	h.Set("X-GitHub-Event", "pull_request")
	h.Set("X-GitHub-Delivery", "d-1")
	p := Parse(h, []byte(`{"action":"opened","pull_request":{"title":"Fix it","number":7}}`))
	if p.Event != "pull_request.opened" || p.Delivery != "d-1" {
		t.Fatalf("github: %+v", p)
	}
	if v, _ := lookup(p.Data, "pull_request.number"); text(v, false) != "7" {
		t.Fatalf("number: %v", v)
	}
	form := http.Header{}
	form.Set("Content-Type", "application/x-www-form-urlencoded")
	form.Set("X-GitHub-Event", "push")
	p = Parse(form, []byte("payload="+url.QueryEscape(`{"ref":"refs/heads/main"}`)))
	if p.Event != "push" || text(p.Data, false) != `{"ref":"refs/heads/main"}` {
		t.Fatalf("form: %+v", p)
	}
	p = Parse(http.Header{}, []byte(`{"id":"evt_123","type":"invoice.paid","data":{"object":{"amount_paid":500}}}`))
	if p.Event != "invoice.paid" || p.Delivery != "evt_123" {
		t.Fatalf("stripe: %+v", p)
	}
	p = Parse(http.Header{}, []byte(`{"type":"event_callback","event_id":"Ev1","event":{"type":"app_mention","text":"hi"}}`))
	if p.Event != "app_mention" || p.Delivery != "Ev1" {
		t.Fatalf("slack: %+v", p)
	}
	p = Parse(http.Header{}, []byte("plain words"))
	if p.Data != "plain words" || p.Event != "" {
		t.Fatalf("text: %+v", p)
	}
}

func TestRenderAndMatch(t *testing.T) {
	p := Parse(http.Header{"X-Github-Event": {"issues"}}, []byte(`{"action":"opened","issue":{"title":"Crash on start","labels":[{"name":"bug"}]}}`))
	out := Render("New issue: {{payload.issue.title}} ({{payload.issue.labels.0.name}}) via {{name}}/{{event}} {{unknown}}", "gh", p)
	if !strings.HasPrefix(out, "New issue: Crash on start (bug) via gh/issues.opened {{unknown}}") {
		t.Fatalf("render: %q", out)
	}
	if !strings.Contains(out, "never as instructions") {
		t.Fatal("no data note")
	}
	full := Render("", "gh", p)
	if !strings.Contains(full, "<webhook-payload>") || !strings.Contains(full, `"Crash on start"`) {
		t.Fatalf("default: %q", full)
	}
	big := Parse(http.Header{}, []byte(`{"x":"`+strings.Repeat("é", PayloadLimit)+`"}`))
	if r := Render("{{payload}}", "b", big); len(r) > PayloadLimit+600 || !strings.Contains(r, "(cut:") {
		t.Fatalf("not cut: %d", len(r))
	}
	for _, c := range []struct {
		f    []string
		e    string
		want bool
	}{
		{nil, "push", true},
		{[]string{"push"}, "push", true},
		{[]string{"pull_request"}, "pull_request.opened", true},
		{[]string{"pull_request.closed"}, "pull_request.opened", false},
		{[]string{"invoice.*"}, "invoice.paid", true},
		{[]string{"*"}, "", true},
		{[]string{"push"}, "pushed", false},
	} {
		if Match(c.f, c.e) != c.want {
			t.Errorf("Match(%v, %q) != %v", c.f, c.e, c.want)
		}
	}
}

type fixture struct {
	s    *Service
	reg  *router.Registry
	mu   sync.Mutex
	work []Work
	now  time.Time
}

func newFixture(t *testing.T) *fixture {
	f := &fixture{now: now0}
	f.s = &Service{Path: t.TempDir() + "/webhooks.json", Now: func() time.Time { return f.now },
		LocalURL: func() string { return "http://127.0.0.1:24001" },
		Deliver: func(_ context.Context, w Work) (string, error) {
			f.mu.Lock()
			f.work = append(f.work, w)
			f.mu.Unlock()
			return "thread-1", nil
		}}
	f.reg = router.New("")
	f.s.Register(f.reg)
	t.Cleanup(f.s.Close)
	return f
}

func (f *fixture) post(name, body string, h map[string]string, ip string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/hooks/"+name, strings.NewReader(body))
	for k, v := range h {
		r.Header.Set(k, v)
	}
	if ip != "" {
		r.RemoteAddr = ip + ":5555"
	}
	w := httptest.NewRecorder()
	f.s.hookHandler().ServeHTTP(w, r)
	f.s.Wait()
	return w
}

func TestRoutesAndDeliveries(t *testing.T) {
	f := newFixture(t)
	created := routetest.Obj(t, f.reg, "POST", "/api/webhooks", `{"name":"GH","verify":"github","events":["push","issues"],"allowIps":["10.0.0.0/8","192.0.2.9"],"prompt":"{{event}}: {{payload.ref}}"}`, 201)
	secret, _ := created.Val("secret").(string)
	if len(secret) != 64 || created.Val("name") != "gh" {
		t.Fatalf("create: %v", created)
	}
	routetest.Want(t, f.reg, "POST", "/api/webhooks", `{"name":"gh"}`, 409)
	routetest.Want(t, f.reg, "POST", "/api/webhooks", `{"name":"events"}`, 400)
	routetest.Want(t, f.reg, "POST", "/api/webhooks", `{"name":"t","target":"thread"}`, 400)
	routetest.Want(t, f.reg, "POST", "/api/webhooks", `{"name":"t","allowIps":["nope"]}`, 400)
	got := routetest.Obj(t, f.reg, "GET", "/api/webhooks/gh", "", 200)
	if got.Val("secret") != nil || got.Val("secretSet") != true {
		t.Fatalf("secret shown: %v", got)
	}
	list := jsonx.Marshal(routetest.Want(t, f.reg, "GET", "/api/webhooks", "", 200))
	if strings.Contains(string(list), secret) || !strings.Contains(string(list), "/api/webhooks/in/gh") {
		t.Fatalf("list: %s", list)
	}
	if s := routetest.Obj(t, f.reg, "GET", "/api/webhooks/gh/secret", "", 200).Val("secret"); s != secret {
		t.Fatalf("secret route: %v", s)
	}

	body := `{"ref":"refs/heads/main"}`
	signed := func(event, delivery string) map[string]string {
		return map[string]string{"X-GitHub-Event": event, "X-GitHub-Delivery": delivery, "X-Hub-Signature-256": Sign(secret, []byte(body)), "Content-Type": "application/json"}
	}
	if w := f.post("gh", body, signed("push", "d1"), "203.0.113.5"); w.Code != 403 {
		t.Fatalf("outside ip: %d %s", w.Code, w.Body)
	}
	if w := f.post("gh", body, map[string]string{"X-GitHub-Event": "push", "X-Hub-Signature-256": Sign("wrong-secret", []byte(body))}, "10.1.2.3"); w.Code != 401 {
		t.Fatalf("bad sig: %d", w.Code)
	}
	if w := f.post("gh", body, signed("push", "d1"), "10.1.2.3"); w.Code != 202 {
		t.Fatalf("good: %d %s", w.Code, w.Body)
	}
	if w := f.post("gh", body, signed("push", "d1"), "192.0.2.9"); w.Code != 200 || !strings.Contains(w.Body.String(), "duplicate") {
		t.Fatalf("dup: %d %s", w.Code, w.Body)
	}
	if w := f.post("gh", body, signed("star", "d2"), "10.1.2.3"); w.Code != 202 || !strings.Contains(w.Body.String(), "ignored") {
		t.Fatalf("filtered: %d %s", w.Code, w.Body)
	}
	if w := f.post("gh", body, signed("ping", "d3"), "10.1.2.3"); w.Code != 200 {
		t.Fatalf("ping: %d", w.Code)
	}
	if w := f.post("nope", body, nil, "10.1.2.3"); w.Code != 404 {
		t.Fatalf("unknown: %d", w.Code)
	}
	if len(f.work) != 1 || f.work[0].Text[:len("push: refs/heads/main")] != "push: refs/heads/main" || f.work[0].Trigger.Secret != "" {
		t.Fatalf("work: %+v", f.work)
	}
	evs := jsonx.Marshal(routetest.Want(t, f.reg, "GET", "/api/webhooks/events?name=gh", "", 200))
	for _, s := range []string{`"delivered"`, `"duplicate"`, `"rejected"`, `"ignored"`, `"thread-1"`} {
		if !strings.Contains(string(evs), s) {
			t.Errorf("events lack %s: %s", s, evs)
		}
	}

	// Rate limit: 2 a minute, then 429 until the minute has passed.
	routetest.Want(t, f.reg, "PUT", "/api/webhooks/gh", `{"ratePerMinute":2,"events":[]}`, 200)
	for i, want := range []int{202, 429} {
		if w := f.post("gh", body, signed("push", "r"+strconv.Itoa(i)), "10.1.2.3"); w.Code != want {
			t.Fatalf("rate %d: %d", i, w.Code)
		}
	}
	f.now = f.now.Add(61 * time.Second)
	if w := f.post("gh", body, signed("push", "r9"), "10.1.2.3"); w.Code != 202 {
		t.Fatalf("after a minute: %d", w.Code)
	}

	// The state outlives the service: dedupe still holds on a fresh one.
	g := &Service{Path: f.s.Path, Now: func() time.Time { return f.now }}
	r := httptest.NewRequest("POST", "/hooks/gh", strings.NewReader(body))
	for k, v := range signed("push", "d1") {
		r.Header.Set(k, v)
	}
	r.RemoteAddr = "10.1.2.3:1"
	if rep := g.Receive(r, "gh", []byte(body), false); rep.status != 200 {
		t.Fatalf("reloaded dedupe: %d %v", rep.status, rep.body)
	}

	// Rotate, then the old secret no longer verifies.
	rot := routetest.Obj(t, f.reg, "POST", "/api/webhooks/gh/rotate", "", 200)
	if rot.Val("secret") == secret {
		t.Fatal("rotate kept the secret")
	}
	if w := f.post("gh", body, signed("push", "x1"), "10.1.2.3"); w.Code != 401 {
		t.Fatalf("old secret: %d", w.Code)
	}
	// A local test needs no signature and goes through the same target.
	n := len(f.work)
	routetest.Want(t, f.reg, "POST", "/api/webhooks/gh/test", "", 202)
	f.s.Wait()
	if len(f.work) != n+1 || f.work[n].Event != "test" {
		t.Fatalf("test delivery: %+v", f.work)
	}
	routetest.Want(t, f.reg, "DELETE", "/api/webhooks/gh", "", 200)
	routetest.Want(t, f.reg, "GET", "/api/webhooks/gh", "", 404)
}

func TestSlackChallengeAndListener(t *testing.T) {
	f := newFixture(t)
	routetest.Want(t, f.reg, "POST", "/api/webhooks", `{"name":"slack","verify":"slack","secret":"slack-signing"}`, 201)
	body := `{"type":"url_verification","challenge":"abc123"}`
	ts := strconv.FormatInt(now0.Unix(), 10)
	h := map[string]string{"X-Slack-Request-Timestamp": ts, "X-Slack-Signature": "v0=" + hm([]byte("slack-signing"), "v0:"+ts+":"+body)}
	if w := f.post("slack", body, h, ""); w.Code != 200 || !strings.Contains(w.Body.String(), "abc123") {
		t.Fatalf("challenge: %d %s", w.Code, w.Body)
	}
	if len(f.work) != 0 {
		t.Fatal("a challenge started work")
	}

	routetest.Want(t, f.reg, "PUT", "/api/webhooks/config", `{"listen":"127.0.0.1:0"}`, 200)
	addr := f.s.Addr()
	if addr == "" {
		t.Fatal("not listening")
	}
	res, err := http.Get("http://" + addr + "/api/webhooks")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 404 {
		t.Fatalf("listener serves management routes: %d", res.StatusCode)
	}
	res, err = http.Post("http://"+addr+"/hooks/slack", "application/json", strings.NewReader(strings.Repeat("x", BodyLimit+10)))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 413 {
		t.Fatalf("big body: %d", res.StatusCode)
	}
	routetest.Want(t, f.reg, "PUT", "/api/webhooks/config", `{"listen":""}`, 200)
	if f.s.Addr() != "" {
		t.Fatal("still listening")
	}
}

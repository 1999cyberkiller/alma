package mobilerelay

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
	"github.com/yetone/alma/server-go/internal/settings"
)

const schema = `CREATE TABLE app_settings (id TEXT PRIMARY KEY, settings_data TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);`

type fake struct {
	db    *sql.DB
	syncs int
	reads int
	fail  bool
	codes int
	oauth *OAuth
}

func setup(t *testing.T, stored string) (*router.Registry, *fake) {
	return setupWith(t, stored, nil)
}

// setupWith is setup with a hook on the service before it is registered.
func setupWith(t *testing.T, stored string, hook func(*Service)) (*router.Registry, *fake) {
	f := &fake{db: routetest.DB(t, schema)}
	if stored != "" {
		if _, err := f.db.Exec(`INSERT INTO app_settings VALUES ('default', ?, 'x', 'x')`, stored); err != nil {
			t.Fatal(err)
		}
	}
	s := &Service{
		Settings: &settings.Service{DB: func() *sql.DB { return f.db }},
		Live: func(_ context.Context, sync bool, _ *jsonx.Object) (*jsonx.Object, error) {
			if f.fail {
				return nil, errors.New("down")
			}
			if sync {
				f.syncs++
			} else {
				f.reads++
			}
			o := jsonx.NewObject()
			o.Set("autoDeviceName", "Mac")
			o.Set("state", "stopped")
			return o, nil
		},
		now: func() time.Time { return time.UnixMilli(1_000_000_000_000) },
		code: func() string {
			f.codes++
			return "code" + string(rune('0'+f.codes))
		},
	}
	states := 0
	f.oauth = &OAuth{Community: CommunityURL + "/", Port: 24001, now: s.now, rand: func() string {
		states++
		return "st" + itoa(int64(states))
	}}
	s.OAuth = f.oauth
	if hook != nil {
		hook(s)
	}
	r := router.New("")
	Register(r, s)
	return r, f
}

func stored(t *testing.T, f *fake) string {
	t.Helper()
	var raw string
	if err := f.db.QueryRow(`SELECT settings_data FROM app_settings WHERE id = 'default'`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	return raw
}

func want(t *testing.T, reg *router.Registry, path, body string, status int, out string) {
	t.Helper()
	method := "POST"
	if path == "/api/mobile-relay/status" {
		method = "GET"
	}
	w, err := routetest.Do(t, reg, method, path, body)
	if err != nil {
		t.Fatalf("%s %s: %v", path, body, err)
	}
	if w.Code != status || w.Body.String() != out {
		t.Fatalf("%s %s: %d %s\nwant %d %s", path, body, w.Code, w.Body, status, out)
	}
}

const live = `"autoDeviceName":"Mac","state":"stopped"}`

func TestStatusNoRow(t *testing.T) {
	reg, _ := setup(t, "")
	want(t, reg, "/api/mobile-relay/status", "", 200,
		`{"enabled":false,"serverUrl":"","e2eEncryption":true,"connectUrl":null,"pairingLink":null,"hasToken":false,"accountEmail":null,`+live)
}

func TestStatusLegacyAndLinks(t *testing.T) {
	reg, _ := setup(t, `{"mobileRelay":{"enabled":true,"serverUrl":"https://alma-relay.yetoneful.workers.dev//","connectCode":"a b","e2eEncryption":false}}`)
	want(t, reg, "/api/mobile-relay/status", "", 200,
		`{"enabled":true,"serverUrl":"https://relay.alma.now","e2eEncryption":false,"connectUrl":"https://relay.alma.now/c/a b","pairingLink":"alma://connect?u=https%3A%2F%2Frelay.alma.now%2Fc%2Fa%20b","hasToken":false,"accountEmail":null,`+live)
}

func TestEnableTokenE2E(t *testing.T) {
	reg, f := setup(t, `{"theme":"dark","mobileRelay":{"deviceName":"Desk","registrationKey":""}}`)
	bad := `{"error":"Relay server URL must start with http:// or https://"}`
	want(t, reg, "/api/mobile-relay/enable", "", 400, bad)
	want(t, reg, "/api/mobile-relay/enable", `{"serverUrl":7}`, 400, bad)
	want(t, reg, "/api/mobile-relay/enable", `{"serverUrl":"ftp://x"}`, 400, bad)
	if f.reads+f.syncs != 0 {
		t.Fatal("a 400 reached the bridge")
	}

	want(t, reg, "/api/mobile-relay/enable", `{"serverUrl":" http://r.test// ","e2eEncryption":false}`, 200,
		`{"enabled":true,"serverUrl":"http://r.test","e2eEncryption":false,"connectUrl":"http://r.test/c/code1","pairingLink":"alma://connect?u=http%3A%2F%2Fr.test%2Fc%2Fcode1","hasToken":false,"accountEmail":null,`+live)
	// The spread keeps deviceName's place; registrationKey: undefined drops the stored key.
	if got := stored(t, f); got != `{"theme":"dark","mobileRelay":{"deviceName":"Desk","enabled":true,"serverUrl":"http://r.test","connectCode":"code1","e2eEncryption":false}}` {
		t.Fatalf("stored %s", got)
	}
	if f.syncs != 1 {
		t.Fatalf("syncs %d", f.syncs)
	}

	enc := base64.RawURLEncoding.EncodeToString
	jwt := enc([]byte(`{"alg":"none"}`)) + "." + enc([]byte(`{"email":"me@x.test"}`)) + ".sig"
	want(t, reg, "/api/mobile-relay/token", `{"relayToken":"  `+jwt+`  "}`, 200,
		`{"enabled":true,"serverUrl":"http://r.test","e2eEncryption":false,"connectUrl":"http://r.test/c/code1","pairingLink":"alma://connect?u=http%3A%2F%2Fr.test%2Fc%2Fcode1","hasToken":true,"accountEmail":"me@x.test",`+live)
	if got := stored(t, f); got != `{"theme":"dark","mobileRelay":{"deviceName":"Desk","enabled":true,"serverUrl":"http://r.test","connectCode":"code1","e2eEncryption":false,"registrationKey":"`+jwt+`"}}` {
		t.Fatalf("stored %s", got)
	}

	want(t, reg, "/api/mobile-relay/e2e", `{}`, 400, `{"error":"enabled must be a boolean"}`)
	want(t, reg, "/api/mobile-relay/e2e", `{"enabled":true}`, 200,
		`{"enabled":true,"serverUrl":"http://r.test","e2eEncryption":true,"connectUrl":null,"pairingLink":"alma://connect?u=http%3A%2F%2Fr.test&k=code1&e2e=1","hasToken":true,"accountEmail":"me@x.test",`+live)

	// Enabling again keeps the code and the token unless one is given.
	want(t, reg, "/api/mobile-relay/enable", `{"serverUrl":"http://r.test","relayToken":" "}`, 200,
		`{"enabled":true,"serverUrl":"http://r.test","e2eEncryption":true,"connectUrl":null,"pairingLink":"alma://connect?u=http%3A%2F%2Fr.test&k=code1&e2e=1","hasToken":false,"accountEmail":null,`+live)

	want(t, reg, "/api/mobile-relay/disable", "", 200,
		`{"enabled":false,"serverUrl":"http://r.test","e2eEncryption":true,"connectUrl":null,"pairingLink":null,"hasToken":false,"accountEmail":null,`+live)
}

func TestRegenerate(t *testing.T) {
	now := int64(1_000_000_000_000)
	old := now - retiredTTLms // expired (at must be > cutoff)
	reg, f := setup(t, `{"mobileRelay":{"enabled":true,"serverUrl":"http://r.test","connectCode":"c0","retiredCodes":[`+
		`{"code":"x","at":`+itoa(old)+`},{"code":"a","at":`+itoa(now-3)+`,"extra":1},"junk",{"code":"","at":`+itoa(now)+`},`+
		`{"code":"b","at":`+itoa(now-2)+`},{"code":"c","at":`+itoa(now-1)+`}]}}`)
	want(t, reg, "/api/mobile-relay/regenerate", "", 200,
		`{"enabled":true,"serverUrl":"http://r.test","e2eEncryption":true,"connectUrl":null,"pairingLink":"alma://connect?u=http%3A%2F%2Fr.test&k=code1&e2e=1","hasToken":false,"accountEmail":null,`+live)
	if got := stored(t, f); got != `{"mobileRelay":{"enabled":true,"serverUrl":"http://r.test","connectCode":"code1","retiredCodes":[`+
		`{"code":"b","at":`+itoa(now-2)+`},{"code":"c","at":`+itoa(now-1)+`},{"code":"c0","at":`+itoa(now)+`}],"e2eEncryption":true}}` {
		t.Fatalf("stored %s", got)
	}

	// No code yet: nothing is retired.
	reg, f = setup(t, "")
	want(t, reg, "/api/mobile-relay/regenerate", "", 200,
		`{"enabled":false,"serverUrl":"","e2eEncryption":true,"connectUrl":null,"pairingLink":null,"hasToken":false,"accountEmail":null,`+live)
	if got := stored(t, f); got != `{"mobileRelay":{"enabled":false,"serverUrl":"","connectCode":"code1","e2eEncryption":true}}` {
		t.Fatalf("stored %s", got)
	}
}

func itoa(n int64) string { return jsonx.FormatNumber(float64(n)) }

func TestDefers(t *testing.T) {
	// The bridge is down: nothing is written.
	reg, f := setup(t, `{"a":1}`)
	f.fail = true
	for _, p := range []string{"/api/mobile-relay/disable", "/api/mobile-relay/regenerate"} {
		if _, err := routetest.Do(t, reg, "POST", p, ""); !errors.Is(err, httpx.ErrDefer) {
			t.Fatalf("%s: %v", p, err)
		}
	}
	if _, err := routetest.Do(t, reg, "GET", "/api/mobile-relay/status", ""); !errors.Is(err, httpx.ErrDefer) {
		t.Fatal(err)
	}
	if got := stored(t, f); got != `{"a":1}` {
		t.Fatalf("stored %s", got)
	}

	// A section this port does not spread.
	reg, f = setup(t, `{"mobileRelay":"on"}`)
	if _, err := routetest.Do(t, reg, "POST", "/api/mobile-relay/disable", ""); !errors.Is(err, httpx.ErrDefer) {
		t.Fatal(err)
	}
	if got := stored(t, f); got != `{"mobileRelay":"on"}` {
		t.Fatalf("stored %s", got)
	}
	// A falsy one is an empty section.
	reg, f = setup(t, `{"mobileRelay":false}`)
	want(t, reg, "/api/mobile-relay/disable", "", 200,
		`{"enabled":false,"serverUrl":"","e2eEncryption":true,"connectUrl":null,"pairingLink":null,"hasToken":false,"accountEmail":null,`+live)
	if got := stored(t, f); got != `{"mobileRelay":{"enabled":false,"serverUrl":"","connectCode":"","e2eEncryption":true}}` {
		t.Fatalf("stored %s", got)
	}
}

func TestAccountEmail(t *testing.T) {
	enc := base64.RawURLEncoding.EncodeToString
	for _, c := range []struct {
		key  string
		want any
		ok   bool
	}{
		{"", nil, true},
		{"self-host-key", nil, true},
		{"h." + enc([]byte(`{"email":"a@b"}`)), "a@b", true},
		{"h." + enc([]byte(`{"email":"a@b"}`)) + "==.s", "a@b", true},
		{"h." + enc([]byte(`{"email":7}`)) + ".s", nil, true},
		{"h." + enc([]byte(`null`)) + ".s", nil, true},
		{"h." + enc([]byte(`not json`)) + ".s", nil, true},
		{"h.a*b.s", nil, true},
		{"h." + enc([]byte{0xff, 0xfe, 0xfd}) + ".s", nil, false},
	} {
		got, ok := accountEmail(c.key)
		if got != c.want || ok != c.ok {
			t.Fatalf("%q: %v %v", c.key, got, ok)
		}
	}
}

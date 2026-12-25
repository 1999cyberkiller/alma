package mobilerelay

import (
	"bufio"
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// TestLanFirewallScripts holds the Go scripts to the bytes Node builds,
// recorded by electron/go-b96-bridge.test.ts.
func TestLanFirewallScripts(t *testing.T) {
	f, err := os.Open("testdata/lan_firewall_scripts.golden")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	n := 0
	for sc.Scan() {
		v, err := jsonx.Parse(sc.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		o, _ := jsonx.AsObject(v)
		exe := o.Val("exe").(string)
		port := jsonx.FormatNumber(o.Val("port").(float64))
		for name, got := range map[string]string{
			"check": windowsFirewallCheckScript(exe, port),
			"allow": windowsFirewallAllowScript(exe, port),
			"uac":   windowsFirewallUacScript(exe, port),
		} {
			if want := o.Val(name).(string); got != want {
				t.Errorf("%s(%q, %s):\n got %q\nwant %q", name, exe, port, got, want)
			}
		}
		n++
	}
	if n != 4 {
		t.Fatalf("golden cases = %d", n)
	}
}

type lanFake struct {
	running  bool
	instance float64
	stored   []any
	stateErr int // fail the n-th state call (1-based)
	setErr   bool
	states   int
	ps       []string // "uac" / "check"
	uacOut   string
	uacOK    bool
	check    string
}

func lanSetup(t *testing.T, f *lanFake) *router.Registry {
	t.Helper()
	oldOS, oldPS := goos, runPowerShell
	t.Cleanup(func() { goos, runPowerShell = oldOS, oldPS })
	goos = "windows"
	runPowerShell = func(_ context.Context, script string, timeout time.Duration) (bool, string) {
		if strings.Contains(script, "Start-Process") {
			f.ps = append(f.ps, "uac "+timeout.String())
			return f.uacOK, f.uacOut
		}
		f.ps = append(f.ps, "check "+timeout.String())
		return true, f.check
	}
	reg := router.New("")
	Register(reg, &Service{Firewall: func(_ context.Context, op string, args *jsonx.Object) (*jsonx.Object, error) {
		o := jsonx.NewObject()
		switch op {
		case "state":
			f.states++
			if f.states == f.stateErr {
				return nil, errors.New("bridge down")
			}
			o.Set("running", f.running)
			if f.running {
				o.Set("port", 23017.0)
				o.Set("instance", f.instance)
				o.Set("execPath", `C:\Alma\Duruo.exe`)
			}
		case "set":
			if f.setErr {
				return nil, errors.New("bridge down")
			}
			ok := args.Val("instance") == f.instance
			if ok {
				f.stored = append(f.stored, args.Val("found"))
			}
			o.Set("stored", ok)
		}
		return o, nil
	}})
	return reg
}

func TestLanFirewallAllow(t *testing.T) {
	const path = "/api/mobile-relay/lan-firewall/allow"
	want := func(reg *router.Registry, status int, body string) {
		t.Helper()
		if got := jsonx.MarshalString(routetest.Want(t, reg, "POST", path, "", status)); got != body {
			t.Fatalf("got %s, want %s", got, body)
		}
	}

	f := &lanFake{}
	want(lanSetup(t, f), 500, `{"error":"LAN direct is not running"}`)
	if len(f.ps) != 0 {
		t.Fatalf("ran %v", f.ps)
	}

	f = &lanFake{running: true, instance: 1}
	reg := lanSetup(t, f)
	goos = "darwin"
	want(reg, 500, `{"error":"Windows only"}`)

	f = &lanFake{running: true, instance: 1, uacOut: "ALMA_UAC_DECLINED\r\n"}
	want(lanSetup(t, f), 409, `{"error":"cancelled"}`)

	f = &lanFake{running: true, instance: 1, uacOut: "x"}
	want(lanSetup(t, f), 500, `{"error":"Could not add the Windows Firewall rule"}`)

	f = &lanFake{running: true, instance: 1, uacOK: true, check: "ok\r\nblocked \r\n"}
	want(lanSetup(t, f), 200, `{"ok":true,"blocked":true}`)
	if strings.Join(f.ps, ",") != "uac 5m0s,check 30s" || len(f.stored) != 1 || f.stored[0] != "windows" {
		t.Fatalf("ps %v stored %v", f.ps, f.stored)
	}

	f = &lanFake{running: true, instance: 1, uacOK: true, check: "blocked\nok"}
	want(lanSetup(t, f), 200, `{"ok":true,"blocked":false}`)
	if len(f.stored) != 1 || f.stored[0] != nil {
		t.Fatalf("stored %v", f.stored)
	}

	// The server stopped (or restarted) while the prompt was up.
	f = &lanFake{running: true, instance: 1, uacOK: true, check: "blocked"}
	reg = lanSetup(t, f)
	f.stateErr = 0
	inner := runPowerShell
	runPowerShell = func(ctx context.Context, s string, d time.Duration) (bool, string) {
		f.instance = 2 // set compares with the instance of the state call
		return inner(ctx, s, d)
	}
	want(reg, 200, `{"ok":true,"blocked":true}`)

	f = &lanFake{running: true, instance: 1, uacOK: true, check: "blocked"}
	reg = lanSetup(t, f)
	runPowerShell = func(ctx context.Context, s string, d time.Duration) (bool, string) {
		if strings.Contains(s, "Start-Process") {
			f.running = false
		}
		return true, "blocked"
	}
	want(reg, 200, `{"ok":true,"blocked":false}`)

	// A recheck for a server that is no longer the one checked.
	f = &lanFake{running: true, instance: 1, uacOK: true, check: "blocked"}
	reg = lanSetup(t, f)
	f.setErr = false
	runPowerShell = func(_ context.Context, s string, _ time.Duration) (bool, string) {
		if !strings.Contains(s, "Start-Process") {
			f.instance = 9 // stopped and restarted between state and set
		}
		return true, "blocked"
	}
	want(reg, 200, `{"ok":true,"blocked":false}`)

	// The bridge: down before anything ran defers; down at the recheck
	// answers what the check saw.
	f = &lanFake{running: true, instance: 1, stateErr: 1}
	reg = lanSetup(t, f)
	if _, err := routetest.Do(t, reg, "POST", path, ""); !errors.Is(err, httpx.ErrDefer) {
		t.Fatalf("err = %v", err)
	}
	f = &lanFake{running: true, instance: 1, uacOK: true, check: "blocked", setErr: true}
	want(lanSetup(t, f), 200, `{"ok":true,"blocked":true}`)
	f = &lanFake{running: true, instance: 1, uacOK: true, check: "blocked", stateErr: 2}
	want(lanSetup(t, f), 200, `{"ok":true,"blocked":false}`)
}

func TestEncodePowerShell(t *testing.T) {
	// Buffer.from('a€😀', 'utf16le').toString('base64')
	if got := encodePowerShell("a€😀"); got != "YQCsID3YAN4=" {
		t.Fatal(got)
	}
}

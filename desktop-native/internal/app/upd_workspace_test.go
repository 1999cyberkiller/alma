package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
)

func updWorkspaceTestEnv(t *testing.T) (setNow func(time.Time)) {
	t.Helper()
	setNow = updRestoreTestEnv(t)

	prevCapTimeout := updOSWorkspaceCaptureTimeout
	prevResTimeout := updOSWorkspaceRestoreTimeout
	prevAuto := updOSWorkspaceAuto
	prevSupports := updOSWorkspaceSupportsFn
	prevCapture := updCaptureOSWorkspaceFn
	prevRestore := updRestoreOSWorkspaceFn

	updOSWorkspaceCaptureTimeout = 450 * time.Millisecond
	updOSWorkspaceRestoreTimeout = 2 * time.Second
	updOSWorkspaceAuto = func() bool { return true }
	updOSWorkspaceSupportsFn = func(backend string) bool { return backend != "" }
	updCaptureOSWorkspaceFn = func(context.Context, uintptr) *updOSWorkspace { return nil }
	updRestoreOSWorkspaceFn = func(context.Context, *updOSWorkspace, uintptr) bool { return false }

	t.Cleanup(func() {
		updOSWorkspaceCaptureTimeout = prevCapTimeout
		updOSWorkspaceRestoreTimeout = prevResTimeout
		updOSWorkspaceAuto = prevAuto
		updOSWorkspaceSupportsFn = prevSupports
		updCaptureOSWorkspaceFn = prevCapture
		updRestoreOSWorkspaceFn = prevRestore
	})
	return setNow
}

func updMapEnv(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestUpdLinuxDetectBackend(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"empty", nil, ""},
		{"whitespace-only", map[string]string{"HYPRLAND_INSTANCE_SIGNATURE": "   ", "DISPLAY": " "}, ""},
		{"hyprland-wins", map[string]string{
			"HYPRLAND_INSTANCE_SIGNATURE": "abc123",
			"SWAYSOCK":                    "/run/sway.sock",
			"NIRI_SOCKET":                 "/run/niri.sock",
			"DISPLAY":                     ":0",
		}, "hyprland"},
		{"sway-over-niri-and-x11", map[string]string{
			"SWAYSOCK":    "/run/sway.sock",
			"NIRI_SOCKET": "/run/niri.sock",
			"DISPLAY":     ":0",
		}, "sway"},
		{"niri-over-x11", map[string]string{
			"NIRI_SOCKET": "/run/niri.sock",
			"DISPLAY":     ":0",
		}, "niri"},
		{"x11-fallback", map[string]string{"DISPLAY": ":1"}, "x11"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := updLinuxDetectBackend(updMapEnv(tc.env)); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestUpdOSWorkspaceValidAndSupported(t *testing.T) {
	updWorkspaceTestEnv(t)

	valid := []*updOSWorkspace{
		{Backend: "hyprland", ID: "3", Name: "3"},
		{Backend: "hyprland", ID: "-1337", Name: "coding"},
		{Backend: "hyprland", ID: "-98", Name: "special:magic"},
		{Backend: "sway", ID: "2", Name: "2:dev"},
		{Backend: "niri", ID: "1"},
		{Backend: "niri", Name: "browser"},
		{Backend: "x11", ID: "0"},
		{Backend: "x11", ID: "3"},
		{Backend: "windows", ID: "aa509086-5ca9-4c25-8f95-589d3c07b48a"},
		{Backend: "windows", ID: "{AA509086-5CA9-4C25-8F95-589D3C07B48A}"},
	}
	for _, w := range valid {
		if !w.Valid() {
			t.Errorf("expected Valid()=true for %+v", w)
		}
	}

	invalid := []*updOSWorkspace{
		nil,
		{Backend: ""},
		{Backend: "darwin", ID: "1"},
		{Backend: "hyprland"},
		{Backend: "hyprland", ID: "-5"},
		{Backend: "sway", Name: ""},
		{Backend: "sway", Name: "__i3_scratch"},
		{Backend: "niri"},
		{Backend: "x11", ID: "-1"},
		{Backend: "x11", ID: "4294967295"},
		{Backend: "x11", ID: "0xFFFFFFFF"},
		{Backend: "x11", ID: "not-a-number"},
		{Backend: "windows", ID: "00000000-0000-0000-0000-000000000000"},
		{Backend: "windows", ID: "bad-guid"},
	}
	for _, w := range invalid {
		if w.Valid() {
			t.Errorf("expected Valid()=false for %+v", w)
		}
	}

	updOSWorkspaceSupportsFn = func(backend string) bool { return backend == "hyprland" }
	if !(&updOSWorkspace{Backend: "hyprland", ID: "2"}).Supported() {
		t.Fatal("expected hyprland to be supported")
	}
	if (&updOSWorkspace{Backend: "sway", Name: "2"}).Supported() {
		t.Fatal("expected sway to be unsupported when platform seam says only hyprland")
	}
}

func TestUpdParseProcStatPPIDAndRelatedPID(t *testing.T) {
	if got := updParseProcStatPPID("4200 (Alma (Native)) S 1234 4200 1234 0 -1"); got != 1234 {
		t.Fatalf("got ppid %d, want 1234", got)
	}
	if got := updParseProcStatPPID("bad line"); got != 0 {
		t.Fatalf("got ppid %d for malformed stat, want 0", got)
	}

	// Process tree: 1 (init) <- 100 (kitty) <- 200 (alma-wrapper) <- 300 (self) <- 400 (child)
	parents := map[int]int{100: 1, 200: 100, 300: 200, 400: 300}
	env := updLinuxEnv{ParentPID: func(pid int) int { return parents[pid] }}

	if !updIsRelatedPID(env, 300, 300, false) {
		t.Fatal("exact PID should match")
	}
	if !updIsRelatedPID(env, 300, 400, false) {
		t.Fatal("descendant PID should match even without Alma metadata")
	}
	if !updIsRelatedPID(env, 300, 200, true) {
		t.Fatal("ancestor PID should match when window looks like Alma")
	}
	if updIsRelatedPID(env, 300, 100, false) {
		t.Fatal("parent terminal (kitty) must NOT match without Alma metadata")
	}
}

func TestUpdHyprCapture(t *testing.T) {
	// 1. Numbered workspace, picking mapped & most recently focused among same-PID windows.
	clientsJSON := `[
		{"address":"0x111","mapped":false,"hidden":false,"pid":500,"class":"alma","title":"Alma Hidden","focusHistoryID":0,"workspace":{"id":9,"name":"9"}},
		{"address":"0x222","mapped":true,"hidden":false,"pid":500,"class":"alma","title":"Alma Secondary","focusHistoryID":3,"workspace":{"id":1,"name":"1"}},
		{"address":"0x333","mapped":true,"hidden":false,"pid":500,"class":"alma","title":"Alma Main","focusHistoryID":1,"workspace":{"id":4,"name":"4"}},
		{"address":"0x999","mapped":true,"hidden":false,"pid":100,"class":"kitty","title":"kitty","focusHistoryID":0,"workspace":{"id":2,"name":"2"}}
	]`
	env := updLinuxEnv{
		Getenv: updMapEnv(map[string]string{"HYPRLAND_INSTANCE_SIGNATURE": "sig"}),
		PID:    func() int { return 500 },
		Run: func(_ context.Context, name string, args ...string) (string, error) {
			if name != "hyprctl" || !reflect.DeepEqual(args, []string{"-j", "clients"}) {
				return "", fmt.Errorf("unexpected cmd %s %v", name, args)
			}
			return clientsJSON, nil
		},
	}
	ws := updLinuxCaptureWith(context.Background(), env)
	if ws == nil || ws.Backend != "hyprland" || ws.ID != "4" || ws.Name != "4" {
		t.Fatalf("numbered capture got %+v", ws)
	}

	// 2. Named workspace (negative ID).
	env.Run = func(_ context.Context, _ string, _ ...string) (string, error) {
		return `[{"address":"0x444","mapped":true,"pid":500,"class":"alma","workspace":{"id":-1337,"name":"coding"}}]`, nil
	}
	ws = updLinuxCaptureWith(context.Background(), env)
	if ws == nil || ws.ID != "-1337" || ws.Name != "coding" || updHyprWorkspaceTarget(ws.ID, ws.Name) != "name:coding" {
		t.Fatalf("named capture got %+v (target=%q)", ws, updHyprWorkspaceTarget(ws.ID, ws.Name))
	}

	// 3. Special workspace (special:magic).
	env.Run = func(_ context.Context, _ string, _ ...string) (string, error) {
		return `[{"address":"0x555","mapped":true,"pid":500,"class":"alma","workspace":{"id":-98,"name":"special:magic"}}]`, nil
	}
	ws = updLinuxCaptureWith(context.Background(), env)
	if ws == nil || ws.ID != "-98" || ws.Name != "special:magic" || updHyprWorkspaceTarget(ws.ID, ws.Name) != "special:magic" {
		t.Fatalf("special capture got %+v", ws)
	}

	// 4. Ancestor PID match for Alma AppImage wrapper, while ignoring non-Alma parent terminal.
	parents := map[int]int{500: 499, 499: 100}
	env.ParentPID = func(pid int) int { return parents[pid] }
	env.Run = func(_ context.Context, _ string, _ ...string) (string, error) {
		return `[
			{"address":"0x100","mapped":true,"pid":100,"class":"kitty","title":"zsh","workspace":{"id":1,"name":"1"}},
			{"address":"0x499","mapped":true,"pid":499,"class":"astra-app","title":"Astra","workspace":{"id":7,"name":"7"}}
		]`, nil
	}
	ws = updLinuxCaptureWith(context.Background(), env)
	if ws == nil || ws.ID != "7" {
		t.Fatalf("ancestor Alma capture got %+v, want workspace 7", ws)
	}

	env.Run = func(_ context.Context, _ string, _ ...string) (string, error) {
		return `[{"address":"0x100","mapped":true,"pid":100,"class":"kitty","title":"zsh","workspace":{"id":1,"name":"1"}}]`, nil
	}
	if ws := updLinuxCaptureWith(context.Background(), env); ws != nil {
		t.Fatalf("must not capture parent terminal workspace, got %+v", ws)
	}
}

func TestUpdHyprRestore(t *testing.T) {
	t.Run("poll-then-classic-silent-move", func(t *testing.T) {
		polls := 0
		var calls [][]string
		env := updLinuxEnv{
			Getenv:       updMapEnv(map[string]string{"HYPRLAND_INSTANCE_SIGNATURE": "sig"}),
			PID:          func() int { return 600 },
			PollInterval: time.Millisecond,
			Run: func(_ context.Context, name string, args ...string) (string, error) {
				if name != "hyprctl" {
					return "", fmt.Errorf("unexpected tool %s", name)
				}
				calls = append(calls, append([]string{name}, args...))
				if reflect.DeepEqual(args, []string{"-j", "clients"}) {
					polls++
					switch polls {
					case 1:
						// Not mapped yet.
						return `[{"address":"0x0","mapped":false,"pid":600,"workspace":{"id":1,"name":"1"}}]`, nil
					case 2:
						// Mapped with real address on workspace 1.
						return `[{"address":"0x55a1234","mapped":true,"pid":600,"workspace":{"id":1,"name":"1"}}]`, nil
					}
				}
				if reflect.DeepEqual(args, []string{"dispatch", "movetoworkspacesilent", "4,address:0x55a1234"}) {
					return "ok\n", nil
				}
				return "", fmt.Errorf("unexpected hyprctl args %v", args)
			},
		}
		target := &updOSWorkspace{Backend: "hyprland", ID: "4", Name: "4"}
		if !updLinuxRestoreWith(context.Background(), env, target) {
			t.Fatal("expected classic Hyprland restore to succeed")
		}
		if polls != 2 {
			t.Fatalf("expected 2 polls before window mapped, got %d", polls)
		}
		wantLast := []string{"hyprctl", "dispatch", "movetoworkspacesilent", "4,address:0x55a1234"}
		if !reflect.DeepEqual(calls[len(calls)-1], wantLast) {
			t.Fatalf("last call %v, want %v", calls[len(calls)-1], wantLast)
		}
	})

	t.Run("omarchy-lua-dispatcher-fallback", func(t *testing.T) {
		var dispatches [][]string
		env := updLinuxEnv{
			Getenv:       updMapEnv(map[string]string{"HYPRLAND_INSTANCE_SIGNATURE": "sig"}),
			PID:          func() int { return 601 },
			PollInterval: time.Millisecond,
			Run: func(_ context.Context, _ string, args ...string) (string, error) {
				if reflect.DeepEqual(args, []string{"-j", "clients"}) {
					return `[{"address":"0x77b0","mapped":true,"pid":601,"workspace":{"id":1,"name":"1"}}]`, nil
				}
				dispatches = append(dispatches, args)
				if len(args) == 3 && args[1] == "movetoworkspacesilent" {
					// Omarchy 4 / Hyprland 0.56 Lua parser rejects classic dispatch syntax.
					return "')' expected near 'movetoworkspacesilent'", errors.New("exit status 7")
				}
				if len(args) == 2 && strings.HasPrefix(args[1], "hl.dsp.window.move(") {
					return "ok\n", nil
				}
				return "", errors.New("unexpected")
			},
		}
		// Numbered workspace -> integer workspace in Lua table.
		if !updLinuxRestoreWith(context.Background(), env, &updOSWorkspace{Backend: "hyprland", ID: "5", Name: "5"}) {
			t.Fatal("expected Lua fallback for numbered workspace to succeed")
		}
		wantLuaNum := []string{"dispatch", `hl.dsp.window.move({ workspace = 5, window = "address:0x77b0", follow = false })`}
		if len(dispatches) != 2 || !reflect.DeepEqual(dispatches[1], wantLuaNum) {
			t.Fatalf("got dispatches %v, want second=%v", dispatches, wantLuaNum)
		}

		// Named workspace -> quoted "name:..." string in Lua table.
		dispatches = nil
		if !updLinuxRestoreWith(context.Background(), env, &updOSWorkspace{Backend: "hyprland", ID: "-1337", Name: "coding"}) {
			t.Fatal("expected Lua fallback for named workspace to succeed")
		}
		wantLuaNamed := []string{"dispatch", `hl.dsp.window.move({ workspace = "name:coding", window = "address:0x77b0", follow = false })`}
		if len(dispatches) != 2 || !reflect.DeepEqual(dispatches[1], wantLuaNamed) {
			t.Fatalf("got dispatches %v, want second=%v", dispatches, wantLuaNamed)
		}

		// Special workspace -> quoted "special:magic" in Lua table.
		dispatches = nil
		if !updLinuxRestoreWith(context.Background(), env, &updOSWorkspace{Backend: "hyprland", ID: "-98", Name: "special:magic"}) {
			t.Fatal("expected Lua fallback for special workspace to succeed")
		}
		wantLuaSpecial := []string{"dispatch", `hl.dsp.window.move({ workspace = "special:magic", window = "address:0x77b0", follow = false })`}
		if len(dispatches) != 2 || !reflect.DeepEqual(dispatches[1], wantLuaSpecial) {
			t.Fatalf("got dispatches %v, want second=%v", dispatches, wantLuaSpecial)
		}
	})

	t.Run("already-on-target-noop", func(t *testing.T) {
		dispatched := false
		env := updLinuxEnv{
			Getenv:       updMapEnv(map[string]string{"HYPRLAND_INSTANCE_SIGNATURE": "sig"}),
			PID:          func() int { return 602 },
			PollInterval: time.Millisecond,
			Run: func(_ context.Context, _ string, args ...string) (string, error) {
				if reflect.DeepEqual(args, []string{"-j", "clients"}) {
					return `[{"address":"0x88c0","mapped":true,"pid":602,"workspace":{"id":-99,"name":"special:special"}}]`, nil
				}
				dispatched = true
				return "ok", nil
			},
		}
		if !updLinuxRestoreWith(context.Background(), env, &updOSWorkspace{Backend: "hyprland", Name: "special"}) {
			t.Fatal("expected already-on-target special workspace to succeed as no-op")
		}
		if dispatched {
			t.Fatal("must not call hyprctl dispatch when already on target workspace")
		}
	})

	t.Run("timeout-cancels-poll", func(t *testing.T) {
		env := updLinuxEnv{
			Getenv:       updMapEnv(map[string]string{"HYPRLAND_INSTANCE_SIGNATURE": "sig"}),
			PID:          func() int { return 603 },
			PollInterval: 5 * time.Millisecond,
			Run: func(_ context.Context, _ string, _ ...string) (string, error) {
				return `[]`, nil
			},
		}
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
		defer cancel()
		if updLinuxRestoreWith(ctx, env, &updOSWorkspace{Backend: "hyprland", ID: "2"}) {
			t.Fatal("expected false on timeout when window never appears")
		}
	})
}

func TestUpdSwayCaptureAndRestore(t *testing.T) {
	treeJSON := `{
		"id": 1, "type": "root", "nodes": [
			{
				"id": 2, "type": "output", "name": "__i3", "nodes": [
					{"id": 3, "type": "workspace", "name": "__i3_scratch", "floating_nodes": [
						{"id": 4, "type": "con", "pid": 700, "name": "Alma Scratch", "visible": false}
					]}
				]
			},
			{
				"id": 10, "type": "output", "name": "DP-1", "nodes": [
					{
						"id": 11, "type": "workspace", "name": "3: \"dev\" \\ work", "num": 3,
						"nodes": [
							{"id": 12, "type": "con", "nodes": [
								{"id": 13, "type": "con", "pid": 700, "app_id": "alma", "name": "Alma", "visible": true, "focused": true}
							]}
						],
						"floating_nodes": [
							{"id": 14, "type": "floating_con", "pid": 701, "app_id": "alma", "name": "Alma Float", "visible": true}
						]
					}
				]
			}
		]
	}`

	env := updLinuxEnv{
		Getenv:       updMapEnv(map[string]string{"SWAYSOCK": "/run/sway.sock"}),
		PID:          func() int { return 700 },
		PollInterval: time.Millisecond,
		Run: func(_ context.Context, name string, args ...string) (string, error) {
			if name != "swaymsg" || !reflect.DeepEqual(args, []string{"-r", "-t", "get_tree"}) {
				return "", fmt.Errorf("unexpected %s %v", name, args)
			}
			return treeJSON, nil
		},
	}

	ws := updLinuxCaptureWith(context.Background(), env)
	if ws == nil || ws.Backend != "sway" || ws.ID != "3" || ws.Name != `3: "dev" \ work` {
		t.Fatalf("sway capture got %+v", ws)
	}

	// Floating window capture also works.
	env.PID = func() int { return 701 }
	wsFloat := updLinuxCaptureWith(context.Background(), env)
	if wsFloat == nil || wsFloat.Name != `3: "dev" \ work` {
		t.Fatalf("sway floating capture got %+v", wsFloat)
	}

	// Restore: polls until window appears on workspace 1, then moves with properly escaped quotes/backslashes.
	polls := 0
	var moveArgs []string
	env.PID = func() int { return 702 }
	env.Run = func(_ context.Context, _ string, args ...string) (string, error) {
		if reflect.DeepEqual(args, []string{"-r", "-t", "get_tree"}) {
			polls++
			if polls == 1 {
				return `{"id":1,"type":"root","nodes":[]}`, nil
			}
			return `{"id":1,"type":"root","nodes":[{"id":10,"type":"output","nodes":[{"id":20,"type":"workspace","name":"1","num":1,"nodes":[{"id":21,"type":"con","pid":702,"name":"Alma","visible":true}]}]}]}`, nil
		}
		moveArgs = args
		return `[{"success":true}]`, nil
	}
	if !updLinuxRestoreWith(context.Background(), env, ws) {
		t.Fatal("expected sway restore to succeed")
	}
	wantMove := []string{"-r", `[pid=702] move container to workspace "3: \"dev\" \\ work"`}
	if !reflect.DeepEqual(moveArgs, wantMove) {
		t.Fatalf("sway move args %v, want %v", moveArgs, wantMove)
	}

	// Already on target -> no move command sent.
	moved := false
	env.PID = func() int { return 700 }
	env.Run = func(_ context.Context, _ string, args ...string) (string, error) {
		if reflect.DeepEqual(args, []string{"-r", "-t", "get_tree"}) {
			return treeJSON, nil
		}
		moved = true
		return `[{"success":true}]`, nil
	}
	if !updLinuxRestoreWith(context.Background(), env, ws) {
		t.Fatal("expected sway already-on-target to succeed")
	}
	if moved {
		t.Fatal("must not call swaymsg move when already on target workspace")
	}

	// Failed JSON reply from swaymsg returns false.
	env.PID = func() int { return 702 }
	env.Run = func(_ context.Context, _ string, args ...string) (string, error) {
		if reflect.DeepEqual(args, []string{"-r", "-t", "get_tree"}) {
			return `{"id":1,"type":"root","nodes":[{"id":10,"type":"output","nodes":[{"id":20,"type":"workspace","name":"1","num":1,"nodes":[{"id":21,"type":"con","pid":702}]}]}]}`, nil
		}
		return `[{"success":false,"error":"no match"}]`, nil
	}
	if updLinuxRestoreWith(context.Background(), env, ws) {
		t.Fatal("expected sway restore to return false on success:false reply")
	}
}

func TestUpdNiriCaptureAndRestore(t *testing.T) {
	windowsJSON := `[
		{"id":42,"title":"Alma","app_id":"alma","pid":800,"workspace_id":10,"is_focused":true},
		{"id":43,"title":"Firefox","app_id":"firefox","pid":801,"workspace_id":11,"is_focused":false}
	]`
	workspacesJSON := `[
		{"id":10,"idx":3,"name":"chat","output":"DP-1","is_active":false,"is_focused":false},
		{"id":11,"idx":1,"name":null,"output":"DP-1","is_active":true,"is_focused":true}
	]`

	env := updLinuxEnv{
		Getenv:       updMapEnv(map[string]string{"NIRI_SOCKET": "/run/niri.sock"}),
		PID:          func() int { return 800 },
		PollInterval: time.Millisecond,
		Run: func(_ context.Context, name string, args ...string) (string, error) {
			if name != "niri" {
				return "", fmt.Errorf("unexpected %s", name)
			}
			switch strings.Join(args, " ") {
			case "msg --json windows":
				return windowsJSON, nil
			case "msg --json workspaces":
				return workspacesJSON, nil
			default:
				return "", fmt.Errorf("unexpected args %v", args)
			}
		},
	}

	// 1. Named workspace capture.
	ws := updLinuxCaptureWith(context.Background(), env)
	if ws == nil || ws.Backend != "niri" || ws.ID != "3" || ws.Name != "chat" || ws.Output != "DP-1" {
		t.Fatalf("niri named capture got %+v", ws)
	}

	// 2. Unnamed workspace capture (name: null).
	env.PID = func() int { return 801 }
	wsUnnamed := updLinuxCaptureWith(context.Background(), env)
	if wsUnnamed == nil || wsUnnamed.ID != "1" || wsUnnamed.Name != "" || wsUnnamed.Output != "DP-1" {
		t.Fatalf("niri unnamed capture got %+v", wsUnnamed)
	}

	// 3. Restore named workspace with polling + --focus false.
	polls := 0
	var moveArgs []string
	env.PID = func() int { return 802 }
	env.Run = func(_ context.Context, _ string, args ...string) (string, error) {
		switch strings.Join(args, " ") {
		case "msg --json windows":
			polls++
			if polls == 1 {
				return `[]`, nil
			}
			return `[{"id":99,"title":"Alma","app_id":"alma","pid":802,"workspace_id":11,"is_focused":false}]`, nil
		case "msg --json workspaces":
			return workspacesJSON, nil
		default:
			moveArgs = args
			return "", nil
		}
	}
	if !updLinuxRestoreWith(context.Background(), env, ws) {
		t.Fatal("expected niri restore to succeed")
	}
	wantMove := []string{"msg", "action", "move-window-to-workspace", "--window-id", "99", "--focus", "false", "chat"}
	if !reflect.DeepEqual(moveArgs, wantMove) {
		t.Fatalf("niri move args %v, want %v", moveArgs, wantMove)
	}

	// 4. Dash-prefixed workspace name inserts "--" guard before reference.
	if got := updNiriMoveArgs(99, "-scratch"); !reflect.DeepEqual(got, []string{
		"msg", "action", "move-window-to-workspace", "--window-id", "99", "--focus", "false", "--", "-scratch",
	}) {
		t.Fatalf("dash-prefixed niri move args got %v", got)
	}

	// 5. Already on target workspace -> no move action invoked.
	moved := false
	env.PID = func() int { return 800 }
	env.Run = func(_ context.Context, _ string, args ...string) (string, error) {
		switch strings.Join(args, " ") {
		case "msg --json windows":
			return windowsJSON, nil
		case "msg --json workspaces":
			return workspacesJSON, nil
		default:
			moved = true
			return "", nil
		}
	}
	if !updLinuxRestoreWith(context.Background(), env, ws) {
		t.Fatal("expected niri already-on-target to succeed")
	}
	if moved {
		t.Fatal("must not call niri move action when already on target workspace")
	}
}

func TestUpdX11CaptureAndRestore(t *testing.T) {
	t.Run("wmctrl-prefers-concrete-over-sticky-and-skips-sticky-only", func(t *testing.T) {
		env := updLinuxEnv{
			Getenv: updMapEnv(map[string]string{"DISPLAY": ":0"}),
			PID:    func() int { return 900 },
			Run: func(_ context.Context, name string, args ...string) (string, error) {
				if name == "wmctrl" && reflect.DeepEqual(args, []string{"-lp"}) {
					return strings.Join([]string{
						"0x01000001 -1 900 host Alma Overlay",
						"0x01000002  2 900 host Alma",
					}, "\n"), nil
				}
				return "", errors.New("not found")
			},
		}
		ws := updLinuxCaptureWith(context.Background(), env)
		if ws == nil || ws.Backend != "x11" || ws.ID != "2" {
			t.Fatalf("x11 wmctrl capture got %+v, want desktop 2", ws)
		}

		// Sticky-only window returns nil.
		env.Run = func(_ context.Context, name string, _ ...string) (string, error) {
			if name == "wmctrl" {
				return "0x01000001 -1 900 host Alma Sticky\n", nil
			}
			return "", errors.New("not found")
		}
		if ws := updLinuxCaptureWith(context.Background(), env); ws != nil {
			t.Fatalf("expected nil for sticky-only window, got %+v", ws)
		}
	})

	t.Run("xprop-root-fallback-and-sticky-0xffffffff", func(t *testing.T) {
		env := updLinuxEnv{
			Getenv: updMapEnv(map[string]string{"DISPLAY": ":0"}),
			PID:    func() int { return 901 },
			Run: func(_ context.Context, name string, args ...string) (string, error) {
				if name == "wmctrl" || name == "xdotool" {
					return "", errors.New("not installed")
				}
				if name == "xprop" && reflect.DeepEqual(args, []string{"-root", "_NET_CLIENT_LIST"}) {
					return "_NET_CLIENT_LIST(WINDOW): window id # 0x200001, 0x200002, 0x200003\n", nil
				}
				if name == "xprop" && len(args) >= 2 && args[0] == "-id" {
					switch args[1] {
					case "0x200001":
						return "_NET_WM_PID(CARDINAL) = 901\n_NET_WM_DESKTOP(CARDINAL) = 4294967295\n", nil
					case "0x200002":
						return "_NET_WM_PID(CARDINAL) = 901\n_NET_WM_DESKTOP(CARDINAL) = 3\n", nil
					case "0x200003":
						return "_NET_WM_PID(CARDINAL) = 999\n_NET_WM_DESKTOP(CARDINAL) = 0\n", nil
					}
				}
				return "", errors.New("unexpected")
			},
		}
		ws := updLinuxCaptureWith(context.Background(), env)
		if ws == nil || ws.Backend != "x11" || ws.ID != "3" {
			t.Fatalf("x11 xprop fallback got %+v, want desktop 3", ws)
		}
	})

	t.Run("restore-wmctrl-and-xdotool-fallback-and-noop", func(t *testing.T) {
		// 1. wmctrl silent move.
		var moveCmd []string
		polls := 0
		env := updLinuxEnv{
			Getenv:       updMapEnv(map[string]string{"DISPLAY": ":0"}),
			PID:          func() int { return 902 },
			PollInterval: time.Millisecond,
			Run: func(_ context.Context, name string, args ...string) (string, error) {
				if name == "wmctrl" && reflect.DeepEqual(args, []string{"-lp"}) {
					polls++
					if polls == 1 {
						return "", nil
					}
					return "0x03000005  0 902 host Alma\n", nil
				}
				if name == "wmctrl" {
					moveCmd = append([]string{name}, args...)
					return "", nil
				}
				return "", errors.New("unexpected")
			},
		}
		if !updLinuxRestoreWith(context.Background(), env, &updOSWorkspace{Backend: "x11", ID: "2"}) {
			t.Fatal("expected wmctrl silent move to succeed")
		}
		wantWmctrl := []string{"wmctrl", "-i", "-r", "0x03000005", "-t", "2"}
		if !reflect.DeepEqual(moveCmd, wantWmctrl) {
			t.Fatalf("got %v, want %v", moveCmd, wantWmctrl)
		}

		// 2. xdotool fallback when wmctrl unavailable.
		moveCmd = nil
		env.Run = func(_ context.Context, name string, args ...string) (string, error) {
			switch name {
			case "wmctrl":
				return "", errors.New("not installed")
			case "xdotool":
				if reflect.DeepEqual(args, []string{"search", "--onlyvisible", "--pid", "902"}) {
					return "50331653\n", nil
				}
				moveCmd = append([]string{name}, args...)
				return "", nil
			case "xprop":
				return "_NET_WM_DESKTOP(CARDINAL) = 0\n", nil
			}
			return "", errors.New("unexpected")
		}
		if !updLinuxRestoreWith(context.Background(), env, &updOSWorkspace{Backend: "x11", ID: "4"}) {
			t.Fatal("expected xdotool silent move to succeed")
		}
		wantXdo := []string{"xdotool", "set_desktop_for_window", "50331653", "4"}
		if !reflect.DeepEqual(moveCmd, wantXdo) {
			t.Fatalf("got %v, want %v", moveCmd, wantXdo)
		}

		// 3. Already on target desktop -> no move issued.
		moved := false
		env.Run = func(_ context.Context, name string, args ...string) (string, error) {
			if name == "wmctrl" && reflect.DeepEqual(args, []string{"-lp"}) {
				return "0x03000005  4 902 host Alma\n", nil
			}
			moved = true
			return "", nil
		}
		if !updLinuxRestoreWith(context.Background(), env, &updOSWorkspace{Backend: "x11", ID: "4"}) {
			t.Fatal("expected x11 already-on-target to succeed")
		}
		if moved {
			t.Fatal("must not move X11 window when already on target desktop")
		}
	})
}

func TestUpdWinGUIDAndVDesktopOps(t *testing.T) {
	raw := "{AA509086-5CA9-4C25-8F95-589D3C07B48A}"
	g, ok := updParseWinGUID(raw)
	if !ok {
		t.Fatalf("expected valid GUID for %q", raw)
	}
	if got := g.String(); got != "aa509086-5ca9-4c25-8f95-589d3c07b48a" {
		t.Fatalf("formatted GUID %q", got)
	}
	g2, ok := updParseWinGUID(g.String())
	if !ok || g2 != g {
		t.Fatalf("round-trip GUID mismatch: %+v vs %+v", g2, g)
	}
	for _, bad := range []string{"", "00000000-0000-0000-0000-000000000000", "{00000000-0000-0000-0000-000000000000}", "not-a-guid", "aa509086-5ca9-4c25-8f95-589d3c07b48"} {
		if _, ok := updParseWinGUID(bad); ok {
			t.Errorf("expected invalid GUID for %q", bad)
		}
	}

	deskA, _ := updParseWinGUID("11111111-2222-3333-4444-555555555555")
	deskB, _ := updParseWinGUID("aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee")

	// Capture succeeds.
	ws := updWinCaptureWith(updWinVDesktopOps{
		FindMainHWND: func(hint uintptr, requireVisible bool) uintptr {
			if requireVisible {
				t.Error("capture must not require visible")
			}
			return hint
		},
		GetDesktopID: func(hwnd uintptr) (updWinGUID, bool) {
			if hwnd == 0x1234 {
				return deskB, true
			}
			return updWinGUID{}, false
		},
	}, 0x1234)
	if ws == nil || ws.Backend != "windows" || ws.ID != deskB.String() {
		t.Fatalf("windows capture got %+v", ws)
	}

	// Restore polls until visible HWND appears, then moves from deskA -> deskB.
	polls := 0
	var movedTo updWinGUID
	ok = updWinRestoreWith(context.Background(), updWinVDesktopOps{
		PollInterval: time.Millisecond,
		FindMainHWND: func(_ uintptr, requireVisible bool) uintptr {
			if !requireVisible {
				t.Error("restore must require visible HWND")
			}
			polls++
			if polls < 2 {
				return 0
			}
			return 0x5678
		},
		GetDesktopID: func(uintptr) (updWinGUID, bool) { return deskA, true },
		MoveToDesktop: func(hwnd uintptr, id updWinGUID) error {
			if hwnd != 0x5678 {
				return errors.New("wrong hwnd")
			}
			movedTo = id
			return nil
		},
	}, ws, 0x5678)
	if !ok || movedTo != deskB || polls != 2 {
		t.Fatalf("windows restore ok=%v movedTo=%s polls=%d", ok, movedTo, polls)
	}

	// Already on target desktop -> MoveToDesktop not called.
	moveCalled := false
	ok = updWinRestoreWith(context.Background(), updWinVDesktopOps{
		PollInterval:  time.Millisecond,
		FindMainHWND:  func(uintptr, bool) uintptr { return 0x5678 },
		GetDesktopID:  func(uintptr) (updWinGUID, bool) { return deskB, true },
		MoveToDesktop: func(uintptr, updWinGUID) error { moveCalled = true; return nil },
	}, ws, 0x5678)
	if !ok || moveCalled {
		t.Fatalf("already-on-desktop: ok=%v moveCalled=%v", ok, moveCalled)
	}

	// Missing/deleted desktop GUID fails cleanly on first attempt instead of spinning until timeout.
	attempts := 0
	ok = updWinRestoreWith(context.Background(), updWinVDesktopOps{
		PollInterval: 5 * time.Millisecond,
		FindMainHWND: func(uintptr, bool) uintptr { return 0x5678 },
		GetDesktopID: func(uintptr) (updWinGUID, bool) { return deskA, true },
		MoveToDesktop: func(uintptr, updWinGUID) error {
			attempts++
			return errors.New("TYPE_E_ELEMENTNOTFOUND")
		},
	}, ws, 0x5678)
	if ok || attempts != 1 {
		t.Fatalf("deleted desktop GUID: ok=%v attempts=%d, want false / 1", ok, attempts)
	}
}

func TestUpdOSWorkspaceCaptureTimeoutBound(t *testing.T) {
	updWorkspaceTestEnv(t)
	updOSWorkspaceCaptureTimeout = 40 * time.Millisecond

	blocked := make(chan struct{})
	exited := make(chan struct{})
	defer close(blocked)
	updCaptureOSWorkspaceFn = func(ctx context.Context, _ uintptr) *updOSWorkspace {
		defer close(exited)
		select {
		case <-ctx.Done():
			return nil
		case <-blocked:
			return &updOSWorkspace{Backend: "hyprland", ID: "9"}
		}
	}

	start := time.Now()
	if ws := updCaptureOSWorkspace(0); ws != nil {
		t.Fatalf("expected nil on capture timeout, got %+v", ws)
	}
	if elapsed := time.Since(start); elapsed > 250*time.Millisecond {
		t.Fatalf("capture timeout took too long: %v", elapsed)
	}
	select {
	case <-exited:
	case <-time.After(time.Second):
		t.Fatal("capture goroutine did not observe context cancellation")
	}
}

func TestUpdOSWorkspaceSnapshotLifecycleAndCancellation(t *testing.T) {
	t.Run("roundtrip-silent-launch-and-clear", func(t *testing.T) {
		updWorkspaceTestEnv(t)
		updCaptureOSWorkspaceFn = func(context.Context, uintptr) *updOSWorkspace {
			return &updOSWorkspace{Backend: "hyprland", ID: "4", Name: "4"}
		}
		var restored atomic.Pointer[updOSWorkspace]
		done := make(chan struct{})
		updRestoreOSWorkspaceFn = func(_ context.Context, target *updOSWorkspace, _ uintptr) bool {
			cp := *target
			restored.Store(&cp)
			close(done)
			return true
		}

		before := New()
		before.updSaveRestore()

		// Peek confirms silent launch is armed before arm consumes the snapshot.
		after := New()
		if !after.UpdRestoreSilentLaunch() {
			t.Fatal("expected UpdRestoreSilentLaunch()=true for valid supported osWorkspace")
		}

		// Arm consumes snapshot once and starts async OS workspace restore (headless win == nil).
		after.updRestoreArm()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for async OS workspace restore")
		}
		got := restored.Load()
		if got == nil || got.Backend != "hyprland" || got.ID != "4" || got.Name != "4" {
			t.Fatalf("restored osWorkspace = %+v", got)
		}
		// Snapshot was consumed once.
		if _, ok := updTakeRestore(); ok {
			t.Fatal("expected restore marker to be consumed once")
		}
		// silentLaunch remains true until gd1OpenLaunchTarget finishes queueing show.
		if !after.updRestoreIsSilentLaunch() {
			t.Fatal("expected silentLaunch to stay true until launch show completes")
		}
		after.updRestoreNoteLaunchDone()
		// Wait briefly for goroutine defer to finish clearing osWS/osWSCancel & silentLaunch.
		deadline := time.Now().Add(time.Second)
		for after.updRestoreIsSilentLaunch() && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if after.updRestoreIsSilentLaunch() {
			t.Fatal("expected silentLaunch to clear once route, launch, and OS workspace restore all finish")
		}
	})

	t.Run("unsupported-platform-disables-silent-launch-and-restore", func(t *testing.T) {
		updWorkspaceTestEnv(t)
		updCaptureOSWorkspaceFn = func(context.Context, uintptr) *updOSWorkspace {
			return &updOSWorkspace{Backend: "hyprland", ID: "4", Name: "4"}
		}
		before := New()
		before.updSaveRestore()

		// Simulate macOS or non-Hyprland session where hyprland is unsupported.
		updOSWorkspaceSupportsFn = func(string) bool { return false }
		var called atomic.Bool
		updRestoreOSWorkspaceFn = func(context.Context, *updOSWorkspace, uintptr) bool {
			called.Store(true)
			return true
		}
		after := New()
		if after.UpdRestoreSilentLaunch() {
			t.Fatal("expected UpdRestoreSilentLaunch()=false on unsupported platform")
		}
		after.updRestoreArm()
		time.Sleep(20 * time.Millisecond)
		if called.Load() {
			t.Fatal("must not attempt OS workspace restore on unsupported platform")
		}
	})

	t.Run("expired-snapshot-skips-os-workspace", func(t *testing.T) {
		setNow := updWorkspaceTestEnv(t)
		updCaptureOSWorkspaceFn = func(context.Context, uintptr) *updOSWorkspace {
			return &updOSWorkspace{Backend: "hyprland", ID: "2", Name: "2"}
		}
		var called atomic.Bool
		updRestoreOSWorkspaceFn = func(context.Context, *updOSWorkspace, uintptr) bool {
			called.Store(true)
			return true
		}
		before := New()
		before.updSaveRestore()

		setNow(updRestoreNow().Add(updRestoreMaxAge + time.Minute))
		after := New()
		if after.UpdRestoreSilentLaunch() {
			t.Fatal("expected UpdRestoreSilentLaunch()=false when snapshot expired")
		}
		after.updRestoreArm()
		time.Sleep(20 * time.Millisecond)
		if called.Load() {
			t.Fatal("must not restore OS workspace from expired snapshot")
		}
	})

	t.Run("explicit-launch-args-skip-os-workspace", func(t *testing.T) {
		dir := t.TempDir()
		filePath := filepath.Join(dir, "README.md")
		if err := os.WriteFile(filePath, []byte("hi"), 0o644); err != nil {
			t.Fatal(err)
		}
		cases := []struct {
			name string
			args []string
		}{
			{"deep-link", []string{"alma", "alma://thread/t1"}},
			{"open-flag", []string{"alma", "--open", dir}},
			{"route-flag", []string{"alma", "--route=/settings"}},
			{"open-with-path", []string{"alma", filePath}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				updWorkspaceTestEnv(t)
				updCaptureOSWorkspaceFn = func(context.Context, uintptr) *updOSWorkspace {
					return &updOSWorkspace{Backend: "hyprland", ID: "3", Name: "3"}
				}
				var called atomic.Bool
				updRestoreOSWorkspaceFn = func(context.Context, *updOSWorkspace, uintptr) bool {
					called.Store(true)
					return true
				}
				before := New()
				before.updSaveRestore()

				menusArgs = func() []string { return tc.args }
				after := New()
				if after.UpdRestoreSilentLaunch() {
					t.Fatalf("%s: expected UpdRestoreSilentLaunch()=false", tc.name)
				}
				after.updRestoreArm()
				time.Sleep(20 * time.Millisecond)
				if called.Load() {
					t.Fatalf("%s: must not restore OS workspace when explicit launch target is present", tc.name)
				}
			})
		}
	})

	t.Run("inflight-restore-cancelled-by-explicit-route-preemption-show-and-close", func(t *testing.T) {
		cancels := []struct {
			name   string
			cancel func(*App)
		}{
			{"explicit-route", func(a *App) { a.updRestoreMarkExplicit() }},
			{"preempted-draft", func(a *App) {
				a.draft[""] = "typing before restore finishes"
				a.updRestoreStep()
			}},
			{"show-window", func(a *App) { a.menusShowWindow() }},
			{"activate", func(a *App) { a.gd1OnActivate() }},
			{"app-close", func(a *App) { a.updRestoreClose() }},
		}
		for _, tc := range cancels {
			t.Run(tc.name, func(t *testing.T) {
				updWorkspaceTestEnv(t)
				updCaptureOSWorkspaceFn = func(context.Context, uintptr) *updOSWorkspace {
					return &updOSWorkspace{Backend: "hyprland", ID: "6", Name: "6"}
				}
				started := make(chan struct{})
				cancelled := make(chan struct{})
				var once sync.Once
				updRestoreOSWorkspaceFn = func(ctx context.Context, _ *updOSWorkspace, _ uintptr) bool {
					once.Do(func() { close(started) })
					<-ctx.Done()
					close(cancelled)
					return false
				}
				before := New()
				before.current = "t1"
				before.updSaveRestore()

				after := New()
				after.updRestoreArm()
				select {
				case <-started:
				case <-time.After(time.Second):
					t.Fatal("in-flight restore never started")
				}
				tc.cancel(after)
				select {
				case <-cancelled:
				case <-time.After(time.Second):
					t.Fatalf("%s did not cancel in-flight OS workspace restore", tc.name)
				}
			})
		}
	})

	t.Run("user-nav-cancels-route-without-cancelling-os-workspace", func(t *testing.T) {
		updWorkspaceTestEnv(t)
		updCaptureOSWorkspaceFn = func(context.Context, uintptr) *updOSWorkspace {
			return &updOSWorkspace{Backend: "hyprland", ID: "7", Name: "7"}
		}
		started := make(chan struct{})
		release := make(chan struct{})
		finished := make(chan bool, 1)
		updRestoreOSWorkspaceFn = func(ctx context.Context, _ *updOSWorkspace, _ uintptr) bool {
			close(started)
			select {
			case <-ctx.Done():
				finished <- false
				return false
			case <-release:
				finished <- true
				return true
			}
		}
		before := New()
		before.current = "t1"
		before.updSaveRestore()

		after := New()
		after.updRestoreArm()
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("in-flight OS workspace restore never started")
		}
		if after.updRestore.pending == nil {
			t.Fatal("expected pending route restore before threads load")
		}
		// Programmatic/startup navigations flow through updRestoreUserNav:
		// they cancel pending route restore, but must not abort OS workspace restore.
		after.updRestoreUserNav()
		if after.updRestore.pending != nil {
			t.Fatal("expected updRestoreUserNav to cancel pending route restore")
		}
		close(release)
		select {
		case ok := <-finished:
			if !ok {
				t.Fatal("updRestoreUserNav unexpectedly cancelled in-flight OS workspace restore")
			}
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for OS workspace restore to finish")
		}
	})

	t.Run("restart-entry-points-persist-os-workspace", func(t *testing.T) {
		updWorkspaceTestEnv(t)
		updFakeFeed(t, nil, nil)
		prevLC := lcPath
		lcPath = func() string { return filepath.Join(t.TempDir(), "lifecycle.log") }
		t.Cleanup(func() { lcPath = prevLC })
		updCaptureOSWorkspaceFn = func(context.Context, uintptr) *updOSWorkspace {
			return &updOSWorkspace{Backend: "hyprland", ID: "8", Name: "8"}
		}

		// 1. updRestartUser (Software Update dialog / Settings -> About).
		prevManual := updManualRelaunch
		prevUpd := aboutUpd
		t.Cleanup(func() { updManualRelaunch = prevManual; aboutUpd = prevUpd })
		aboutUpd = aboutUpdate{status: "update-downloaded", version: "9.9.9"}
		var manualCalled atomic.Int32
		updManualRelaunch = func() { manualCalled.Add(1) }

		a, drain := updNewQueueApp(t)
		a.updRestartUser()
		updWaitFor(t, "updRestartUser relaunch", drain, func() bool { return manualCalled.Load() == 1 })
		raw, ok := cvLocalGet(updRestoreKey)
		if !ok {
			t.Fatal("updRestartUser did not persist restore snapshot")
		}
		var snap updRestoreSnapshot
		if err := json.Unmarshal([]byte(raw), &snap); err != nil {
			t.Fatal(err)
		}
		if snap.OSWorkspace == nil || snap.OSWorkspace.Backend != "hyprland" || snap.OSWorkspace.ID != "8" {
			t.Fatalf("updRestartUser snapshot osWorkspace = %+v", snap.OSWorkspace)
		}
		cvLocalDel(updRestoreKey)

		// 2. k2UpdInstall (CLI / API / Phone update install).
		prevK2 := k2UpdRelaunch
		t.Cleanup(func() { k2UpdRelaunch = prevK2 })
		aboutUpd = aboutUpdate{status: "update-downloaded", version: "9.9.9"}
		var k2Called atomic.Int32
		k2UpdRelaunch = func() { k2Called.Add(1) }

		a.k2UpdInstall()
		updWaitFor(t, "k2UpdInstall relaunch", drain, func() bool { return k2Called.Load() == 1 })
		snap2, ok := updTakeRestore()
		if !ok || snap2.OSWorkspace == nil || snap2.OSWorkspace.Backend != "hyprland" || snap2.OSWorkspace.ID != "8" {
			t.Fatalf("k2UpdInstall snapshot osWorkspace = %+v", snap2)
		}

		// 3. Automatic update restart (upd_schedule.go -> updRelaunch).
		prevRel, prevIdle, prevCron, prevApp := updRelaunch, updIdleTime, updCronJobs, updAppIdle
		t.Cleanup(func() {
			updRelaunch, updIdleTime, updCronJobs, updAppIdle = prevRel, prevIdle, prevCron, prevApp
		})
		a.client = api.NewClient("http://127.0.0.1:1")
		a.settingsTree = map[string]any{"general": map[string]any{"autoRestartUpdates": true}}
		st := a.cvApp()
		now := time.Now()
		st.updSince, st.updLastTry, st.updArmed = now.Add(-time.Hour), now, true
		aboutUpd = aboutUpdate{status: "update-downloaded", version: "9.9.9"}
		updIdleTime = func() (time.Duration, bool) { return time.Hour, true }
		updAppIdle = func() time.Duration { return time.Hour }
		updCronJobs = func(context.Context, *api.Client) ([]api.CronJob, error) { return nil, nil }
		var autoCalled atomic.Int32
		updRelaunch = func() { autoCalled.Add(1) }

		a.updTick(now)
		updWaitFor(t, "auto restart relaunch", drain, func() bool { return autoCalled.Load() == 1 })
		snap3, ok := updTakeRestore()
		if !ok || snap3.OSWorkspace == nil || snap3.OSWorkspace.Backend != "hyprland" || snap3.OSWorkspace.ID != "8" {
			t.Fatalf("auto restart snapshot osWorkspace = %+v", snap3)
		}
	})
}

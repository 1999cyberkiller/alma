package daemon

import (
	"encoding/xml"
	"strings"
	"testing"
)

func TestRenderAndParseLaunchdPlist(t *testing.T) {
	spec := Spec{
		Program: "/Applications/Alma & Friends.app/Contents/Resources/alma-server/go/alma-server",
		Port:    23009,
		DataDir: "/Users/alice/Library/Application Support/astra-app",
		Env: map[string]string{
			"HOME":                               "/Users/alice",
			"ALMA_RESOURCES_PATH":                "/Applications/Alma & Friends.app/Contents/Resources/alma-server/resources",
			"ALMA_APP_PATH":                      "/Applications/Alma & Friends.app/Contents/Resources/alma-server",
			"ALMA_NODE_BIN":                      "/Applications/Alma & Friends.app/Contents/Resources/alma-server/runtime/alma-server",
			"ALMA_NODE_SERVER":                   "/Applications/Alma & Friends.app/Contents/Resources/alma-server/lib/server.mjs",
			"ALMA_NATIVE_BUNDLE":                 "1",
			"ALMA_KEYCHAIN_SERVICE":              "me.cyberkiller1999.astra.desk",
			"PATH":                               "/custom/bin:/opt/homebrew/bin",
			"ALMA_SAFE_STORAGE_KEY":              "SUPER_SECRET_MUST_NEVER_BE_WRITTEN",
			"ALMA_SAFE_STORAGE_ELECTRON_KEY":     "ELECTRON_SECRET_MUST_NEVER_BE_WRITTEN",
			"ALMA_SAFE_STORAGE_ELECTRON_CBC_KEY": "CBC_SECRET_MUST_NEVER_BE_WRITTEN",
		},
	}

	plist, err := RenderLaunchdPlist(spec)
	if err != nil {
		t.Fatalf("RenderLaunchdPlist: %v", err)
	}

	// Must be valid XML.
	var doc any
	if err := xml.Unmarshal([]byte(plist), &doc); err != nil {
		t.Fatalf("invalid XML: %v\n%s", err, plist)
	}

	// Security invariant: raw safe-storage keys must NEVER appear in plist.
	for _, forbidden := range []string{
		"ALMA_SAFE_STORAGE_KEY",
		"ALMA_SAFE_STORAGE_ELECTRON_KEY",
		"ALMA_SAFE_STORAGE_ELECTRON_CBC_KEY",
		"SUPER_SECRET_MUST_NEVER_BE_WRITTEN",
		"ELECTRON_SECRET_MUST_NEVER_BE_WRITTEN",
		"CBC_SECRET_MUST_NEVER_BE_WRITTEN",
	} {
		if strings.Contains(plist, forbidden) {
			t.Fatalf("plist leaked forbidden secret %q:\n%s", forbidden, plist)
		}
	}

	// Must contain required launchd keys & XML-escaped paths.
	for _, want := range []string{
		"<string>me.cyberkiller1999.astra.desk.server</string>",
		"Alma &amp; Friends.app",
		"<key>RunAtLoad</key>\n\t<true/>",
		"<key>SuccessfulExit</key>\n\t\t<false/>",
		"<key>ALMA_DAEMON</key>\n\t\t<string>1</string>",
		"<key>ALMA_PORT</key>\n\t\t<string>23009</string>",
		"<key>ALMA_DATA_DIR</key>\n\t\t<string>/Users/alice/Library/Application Support/astra-app</string>",
		"<key>ALMA_TOOL_APPROVAL</key>\n\t\t<string>ask</string>",
		"<key>ALMA_KEYCHAIN_SERVICE</key>\n\t\t<string>me.cyberkiller1999.astra.desk</string>",
		"/opt/homebrew/bin",
		"/Users/alice/.local/bin",
		"/Users/alice/Library/Application Support/astra-app/logs/daemon.log",
	} {
		if !strings.Contains(plist, want) {
			t.Errorf("plist missing %q:\n%s", want, plist)
		}
	}

	// Round-trip parse.
	prog, port, dataDir, logPath := ParseLaunchdPlist([]byte(plist))
	if prog != spec.Program {
		t.Errorf("parsed program = %q, want %q", prog, spec.Program)
	}
	if port != 23009 {
		t.Errorf("parsed port = %d, want 23009", port)
	}
	if dataDir != spec.DataDir {
		t.Errorf("parsed dataDir = %q, want %q", dataDir, spec.DataDir)
	}
	wantLog := "/Users/alice/Library/Application Support/astra-app/logs/daemon.log"
	if logPath != wantLog {
		t.Errorf("parsed logPath = %q, want %q", logPath, wantLog)
	}
}

func TestRenderAndParseSystemdUnit(t *testing.T) {
	spec := Spec{
		Program: "/opt/astra-app/alma-server/go/alma-server",
		Port:    24001,
		DataDir: "/home/alice/.config/astra-app 100%",
		Env: map[string]string{
			"HOME":                  "/home/alice",
			"ALMA_RESOURCES_PATH":   "/opt/astra-app/alma-server/resources",
			"ALMA_APP_PATH":         "/opt/astra-app/alma-server",
			"ALMA_NODE_BIN":         "/opt/astra-app/alma-server/runtime/alma-server",
			"ALMA_NODE_SERVER":      "/opt/astra-app/alma-server/lib/server.mjs",
			"ALMA_NATIVE_BUNDLE":    "1",
			"ALMA_SAFE_STORAGE_KEY": "DO_NOT_WRITE_TO_UNIT",
		},
	}

	unit, err := RenderSystemdUnit(spec)
	if err != nil {
		t.Fatalf("RenderSystemdUnit: %v", err)
	}

	if strings.Contains(unit, "ALMA_SAFE_STORAGE_KEY") || strings.Contains(unit, "DO_NOT_WRITE_TO_UNIT") {
		t.Fatalf("systemd unit leaked secret key:\n%s", unit)
	}

	for _, want := range []string{
		"[Unit]",
		"[Service]",
		"Type=simple",
		"\nWorkingDirectory=/home/alice\n",
		`ExecStart="/opt/astra-app/alma-server/go/alma-server" "serve" "--daemon" "--port" "24001" "--data-dir" "/home/alice/.config/astra-app 100%%"`,
		`Environment="ALMA_DAEMON=1"`,
		`Environment="ALMA_DATA_DIR=/home/alice/.config/astra-app 100%%"`,
		`Environment="ALMA_PORT=24001"`,
		"Restart=on-failure",
		"RestartSec=3",
		"StandardOutput=append:/home/alice/.config/astra-app 100%%/logs/daemon.log",
		"StandardError=append:/home/alice/.config/astra-app 100%%/logs/daemon.log",
		"[Install]",
		"WantedBy=default.target",
	} {
		if !strings.Contains(unit, want) {
			t.Errorf("systemd unit missing %q:\n%s", want, unit)
		}
	}
	if strings.Contains(unit, `WorkingDirectory="`) {
		t.Fatalf("WorkingDirectory must not be quoted (systemd treats quotes as part of path):\n%s", unit)
	}

	// Round-trip parse.
	prog, port, dataDir, logPath := ParseSystemdUnit(unit)
	if prog != spec.Program {
		t.Errorf("parsed program = %q, want %q", prog, spec.Program)
	}
	if port != 24001 {
		t.Errorf("parsed port = %d, want 24001", port)
	}
	if dataDir != spec.DataDir {
		t.Errorf("parsed dataDir = %q, want %q", dataDir, spec.DataDir)
	}
	wantLog := "/home/alice/.config/astra-app 100%/logs/daemon.log"
	if logPath != wantLog {
		t.Errorf("parsed logPath = %q, want %q", logPath, wantLog)
	}
}

func TestRenderSystemdUnitSpecialPaths(t *testing.T) {
	spec := Spec{
		Program:    "/opt/astra-app app/alma-server",
		Port:       24001,
		WorkingDir: "/home/chen y/work 50%/$dir",
		DataDir:    "/home/chen y/.config/astra-app $100%",
		Env: map[string]string{
			"HOME": "/home/chen y",
		},
	}

	unit, err := RenderSystemdUnit(spec)
	if err != nil {
		t.Fatalf("RenderSystemdUnit: %v", err)
	}

	for _, want := range []string{
		"\nWorkingDirectory=/home/chen y/work 50%%/$dir\n",
		`ExecStart="/opt/astra-app app/alma-server" "serve" "--daemon" "--port" "24001" "--data-dir" "/home/chen y/.config/astra-app $$100%%"`,
		`Environment="ALMA_DATA_DIR=/home/chen y/.config/astra-app $100%%"`,
		"\nStandardOutput=append:/home/chen y/.config/astra-app $100%%/logs/daemon.log\n",
		"\nStandardError=append:/home/chen y/.config/astra-app $100%%/logs/daemon.log\n",
	} {
		if !strings.Contains(unit, want) {
			t.Errorf("systemd unit missing %q:\n%s", want, unit)
		}
	}
	if strings.Contains(unit, `WorkingDirectory="`) {
		t.Fatalf("WorkingDirectory must not be quoted:\n%s", unit)
	}

	prog, port, dataDir, logPath := ParseSystemdUnit(unit)
	if prog != spec.Program {
		t.Errorf("parsed program = %q, want %q", prog, spec.Program)
	}
	if port != 24001 {
		t.Errorf("parsed port = %d, want 24001", port)
	}
	if dataDir != spec.DataDir {
		t.Errorf("parsed dataDir = %q, want %q", dataDir, spec.DataDir)
	}
	wantLog := "/home/chen y/.config/astra-app $100%/logs/daemon.log"
	if logPath != wantLog {
		t.Errorf("parsed logPath = %q, want %q", logPath, wantLog)
	}
}

func TestParseLaunchctlPrint(t *testing.T) {
	runningOut := `gui/501/me.cyberkiller1999.astra.desk.server = {
	active count = 1
	path = /Users/alice/Library/LaunchAgents/me.cyberkiller1999.astra.desk.server.plist
	state = running
	pid = 48123
}`
	loaded, running, pid := parseLaunchctlPrint(runningOut)
	if !loaded || !running || pid != 48123 {
		t.Fatalf("running: got (%v, %v, %d), want (true, true, 48123)", loaded, running, pid)
	}

	stoppedOut := `gui/501/me.cyberkiller1999.astra.desk.server = {
	active count = 0
	state = not running
}`
	loaded, running, pid = parseLaunchctlPrint(stoppedOut)
	if !loaded || running || pid != 0 {
		t.Fatalf("stopped: got (%v, %v, %d), want (true, false, 0)", loaded, running, pid)
	}

	loaded, running, pid = parseLaunchctlPrint("")
	if loaded || running || pid != 0 {
		t.Fatalf("empty: got (%v, %v, %d), want (false, false, 0)", loaded, running, pid)
	}
}

func TestParseSystemctlShow(t *testing.T) {
	out := "LoadState=loaded\nActiveState=active\nSubState=running\nMainPID=91234\n"
	loaded, running, pid := parseSystemctlShow(out)
	if !loaded || !running || pid != 91234 {
		t.Fatalf("active: got (%v, %v, %d), want (true, true, 91234)", loaded, running, pid)
	}

	out2 := "LoadState=not-found\nActiveState=inactive\nSubState=dead\nMainPID=0\n"
	loaded, running, pid = parseSystemctlShow(out2)
	if loaded || running || pid != 0 {
		t.Fatalf("inactive: got (%v, %v, %d), want (false, false, 0)", loaded, running, pid)
	}
}

func TestMergePathDedupAndDefaults(t *testing.T) {
	got := MergePath("darwin", "/Users/alice", "/Applications/Astra.app/runtime:/opt/homebrew/bin", "/usr/bin:/opt/homebrew/bin")
	parts := strings.Split(got, ":")
	seen := map[string]bool{}
	for _, p := range parts {
		if seen[p] {
			t.Fatalf("duplicate path entry %q in %q", p, got)
		}
		seen[p] = true
	}
	if parts[0] != "/Applications/Astra.app/runtime" {
		t.Fatalf("runtime dir should come first, got %q", got)
	}
	for _, want := range []string{"/opt/homebrew/bin", "/usr/local/bin", "/Users/alice/.local/bin", "/usr/bin"} {
		if !seen[want] {
			t.Errorf("missing expected path %q in %q", want, got)
		}
	}
}

func TestIsAppImagePath(t *testing.T) {
	if !IsAppImagePath("/tmp/.mount_AlmaXYZ/usr/bin/alma-server") {
		t.Fatal("expected true for /tmp/.mount_ path")
	}
	if IsAppImagePath("/opt/astra-app/alma-server/go/alma-server") {
		t.Fatal("expected false for /opt/astra-app path")
	}
}

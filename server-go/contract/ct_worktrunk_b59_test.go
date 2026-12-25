//go:build contract

package contract

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// TestCtWorktrunkB59 runs GET /api/worktrunk/status and POST
// /api/worktrunk/install (B59) against fake wt binaries in the sandbox
// HOME (~/.astra-app/bin/wt, then ~/.cargo/bin/wt). Install only ever finds
// one already there: a real download would reach GitHub, so the unit
// tests cover that path against a local server.
func TestCtWorktrunkB59(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script binaries")
	}
	c := newClient(t)
	home := ctSandboxHome(t, c)
	managed := filepath.Join(home, ".astra-app", "bin", "wt")
	cargo := filepath.Join(home, ".cargo", "bin", "wt")
	n := newB22Norm()
	n.sub(home, "<home>")
	var lines []string
	line := func(name string, r *ctResp) {
		lines = append(lines, name+": "+strconv.Itoa(r.Status)+" "+strings.TrimSpace(n.str(string(r.Body))))
	}
	status := func(name string) { t.Helper(); line(name, c.get("/api/worktrunk/status")) }
	install := func(name, body string) {
		t.Helper()
		line(name, b33Raw(t, c, "POST", "/api/worktrunk/install", "application/json", body))
	}

	status("none")
	b33WriteExec(t, managed, "#!/bin/sh\necho 'wt 0.14.2'\n")
	status("managed")
	b33WriteExec(t, managed, "#!/bin/sh\nprintf '  custom-build \\n'\n")
	status("no semver")
	b33WriteExec(t, managed, "#!/bin/sh\necho 'wt 1.2.3'; exit 1\n")
	status("failing")
	b33WriteExec(t, managed, "#!/bin/sh\n")
	status("silent")
	b33WriteExec(t, managed, "#!/bin/sh\necho \"v$1 10.20.30-beta 4.5.6\"\n")
	install("install, found", `{}`)
	install("install, found, version", `{"version":"9.9.9","forceReinstall":false}`)
	install("install, found, null", `{"forceReinstall":null}`)
	install("install, array body", `[]`)
	line("install, no body", b33Raw(t, c, "POST", "/api/worktrunk/install", "", ""))
	os.Remove(managed)
	b33WriteExec(t, cargo, "#!/bin/sh\necho 'worktrunk 0.9.0'\n")
	status("cargo")
	install("install, cargo", `{}`)
	b33WriteExec(t, managed, "#!/bin/sh\necho 'wt 0.14.2'\n")
	status("cached cargo wins")
	os.Remove(cargo)
	status("back to managed")
	os.Remove(managed)
	status("gone")
	goldenCompare(t, "worktrunk_b59.golden", lines)
}

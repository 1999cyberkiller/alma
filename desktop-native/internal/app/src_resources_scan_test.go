package app

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// srcScanCases are outputs the server-URL scan reads: dev servers, logs
// with a host mid-word or in another case, hosts with no port.
var srcScanCases = []string{
	"",
	"no hosts here\njust text",
	"  ➜  Local:   http://localhost:5173/\n  ➜  Network: use --host to expose",
	"Listening on 0.0.0.0:8080 and http://127.0.0.1:3000/api?x=1).",
	"LOCALHOST:9000 then Localhost:80/path'quoted' and localhost without port",
	"xlocalhost:4000 https://LOCALHOST:443/a\tb localhost:1/ 10.0.0.0:22",
	"line one localhost:3000\nline two localhost:3001\n\nline four 127.0.0.1:5000/x\n",
	"localhost:3000",
	"\nlocalhost:3000\n",
	"lllllllocalhost:1234 lOcAlHoSt:4321",
	"0.0.0.0 0.0.0.0:7 127.0.0.1:65535/" + strings.Repeat("a", 100),
}

func TestSrcServerURLsMatchesRegexp(t *testing.T) {
	cases := append([]string(nil), srcScanCases...)
	// A long log with hosts here and there, on a line's start and end.
	var b strings.Builder
	for i := 0; i < 3000; i++ {
		switch {
		case i%997 == 0:
			fmt.Fprintf(&b, "localhost:%d ready\n", 3000+i)
		case i%1013 == 0:
			fmt.Fprintf(&b, "GET http://127.0.0.1:%d/health 200\n", 4000+i)
		default:
			b.WriteString("compiling package with a long line of output here\n")
		}
	}
	cases = append(cases, b.String(), strings.Join(srcScanCases, "\n"), strings.Join(srcScanCases, " "))
	for _, s := range cases {
		want := srcServerURL.FindAllString(s, -1)
		if got := srcServerURLs(s); !reflect.DeepEqual(got, want) {
			t.Errorf("srcServerURLs(%.60q) = %q, want %q", s, got, want)
		}
		if has := srcHostIndex(s, 0) >= 0; !has && len(want) > 0 {
			t.Errorf("srcHostIndex(%.60q) found no host, but the regexp matched %q", s, want)
		}
	}
}

// TestSrcResourcesBigOutputs: entering a chat whose Bash calls printed
// long build logs and test runs scanned every byte of them with the
// server-URL regexp on the UI thread — 3 MB of output held the first frame
// of the switch for 160–200 ms (alma-releases#340). Outputs naming no local
// host are now skipped undecoded and the regexp only reads the lines that
// do; the dev server's URL is still found.
func TestSrcResourcesBigOutputs(t *testing.T) {
	a, ts := liveApp()
	raw := func(v any) json.RawMessage { b, _ := json.Marshal(v); return b }
	log := strings.Repeat("compiling package with a long line of output here\n", 2000)
	var parts []api.Part
	for i := 0; i < 30; i++ {
		parts = append(parts, api.Part{Type: "tool-Bash", ToolCallID: fmt.Sprintf("b%d", i), State: "output-available",
			Input: raw(map[string]any{"command": "go build ./..."}), Output: raw(map[string]any{"stdout": log, "exitCode": 0})})
	}
	parts = append(parts, api.Part{Type: "tool-Bash", ToolCallID: "dev", State: "output-available",
		Input: raw(map[string]any{"command": "pnpm dev"}), Output: raw(map[string]any{"stdout": log + "  ➜  Local:   http://localhost:5173/\n" + log})})
	m := mustMsg("a1", "assistant", "", 1)
	m.Message.Parts = parts
	ts.data.Messages = []api.Message{mustMsg("u1", "user", "build it", 0), m}

	start := time.Now()
	outs, _ := a.srcResources()
	took := time.Since(start)
	if len(outs) != 1 || outs[0].Type != "website" || outs[0].Target != "http://localhost:5173/" {
		t.Fatalf("outputs = %+v, want the dev server's URL", outs)
	}
	// The regexp over all of it took 160–200 ms on an M5 Pro; the scan
	// is a few ms. 60 ms leaves room for a loaded CI machine.
	if took > 60*time.Millisecond {
		t.Errorf("srcResources over %.1f MB of Bash output took %v", float64(31*len(log))/1e6, took)
	}
}

// TestSrcEndpointURL: an MCP server's or an API's address an agent printed
// is not a site it made (Discord: Lifesign); a dev server's page is.
func TestSrcEndpointURL(t *testing.T) {
	for u, want := range map[string]bool{
		"http://127.0.0.1:8931/mcp":            true,
		"http://localhost:3845/sse":            true,
		"http://127.0.0.1:24001/api/health":    true,
		"http://localhost:8080/v1/models":      true,
		"http://localhost:9000/healthz":        true,
		"http://localhost:5173/":               false,
		"http://localhost:3000":                false,
		"http://127.0.0.1:8000/docs/index":     false,
		"http://localhost:4321/blog/mcp-intro": false,
	} {
		if got := srcEndpointURL(u); got != want {
			t.Errorf("srcEndpointURL(%q) = %v, want %v", u, got, want)
		}
	}
}

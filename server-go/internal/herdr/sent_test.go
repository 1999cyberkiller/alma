package herdr

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/yetone/alma/server-go/internal/router"
)

func sentLine(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b) + "\n"
}

func bashCall(t *testing.T, id, cmd string) string {
	return sentLine(t, map[string]any{"type": "assistant", "uuid": "a-" + id, "timestamp": "2026-11-23T01:00:00.000Z",
		"message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "tool_use", "id": id, "name": "Bash", "input": map[string]any{"command": cmd}}}}})
}

func bashResult(t *testing.T, id string, isError bool) string {
	return sentLine(t, map[string]any{"type": "user", "uuid": "r-" + id, "timestamp": "2026-11-23T01:00:01.000Z",
		"message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": id, "content": "ok", "is_error": isError}}}})
}

func sentSetup(t *testing.T) (reg *router.Registry, root, transcript string) {
	return sentSetupAs(t, "claude")
}

// sentSetupAs is sentSetup for a pane whose session file is in format.
func sentSetupAs(t *testing.T, format string) (reg *router.Registry, root, transcript string) {
	t.Helper()
	root, _ = filepath.EvalSymlinks(t.TempDir())
	t.Setenv("HOME", filepath.Join(root, "home"))
	transcript = filepath.Join(root, "sess.jsonl")
	s := &Service{DataDir: root, Transcript: func(_ context.Context, pane string) (string, string, string, string, bool, error) {
		if pane != "p1" {
			return "", "", "", "pane_not_found", true, nil
		}
		return transcript, format, "sess", "", true, nil
	}}
	reg = router.New("")
	s.Register(reg)
	return reg, root, transcript
}

func sentURL(pane, p string) string {
	return "/api/herdr/sent?pane=" + url.QueryEscape(pane) + "&path=" + url.QueryEscape(p)
}

func TestSentServesOnlyWhatTheAgentSent(t *testing.T) {
	reg, root, transcript := sentSetup(t)
	report := filepath.Join(root, "out", "报告 (v2).pdf")
	failed := filepath.Join(root, "out", "failed.zip")
	secret := filepath.Join(root, "home", ".ssh", "id_ed25519")
	write(t, report, "%PDF-1.7 report")
	write(t, failed, "zip")
	write(t, secret, "key")
	write(t, transcript, bashCall(t, "t1", `cd /x && astra-app send file "`+report+`" "the report"`)+bashResult(t, "t1", false)+
		bashCall(t, "t2", "astra-app send file "+failed)+bashResult(t, "t2", true)+
		bashCall(t, "t3", "echo astra-app send file "+secret)+bashResult(t, "t3", false))

	w := want(t, reg, "GET", sentURL("p1", report), "", "", 200)
	if w.Body.String() != "%PDF-1.7 report" || w.Header().Get("Content-Type") != "application/pdf" {
		t.Fatalf("got %q %q", w.Body.String(), w.Header().Get("Content-Type"))
	}
	want(t, reg, "GET", sentURL("p1", failed), "", "", 404) // the send failed
	want(t, reg, "GET", sentURL("p1", secret), "", "", 404) // only echoed
	want(t, reg, "GET", sentURL("p2", report), "", "", 404) // another pane's
	want(t, reg, "GET", sentURL("p1", "out/x.pdf"), "", "", 400)

	// A send whose result comes in a later read.
	later := filepath.Join(root, "out", "deck.pptx")
	write(t, later, "deck")
	appendTo(t, transcript, bashCall(t, "t4", "~/.local/bin/astra-app send file '"+later+"'"))
	want(t, reg, "GET", sentURL("p1", later), "", "", 404)
	appendTo(t, transcript, bashResult(t, "t4", false))
	want(t, reg, "GET", sentURL("p1", later), "", "", 200)
	want(t, reg, "GET", sentURL("p1", report), "", "", 200)

	// Ranges, for video.
	w = want(t, reg, "GET", sentURL("p1", report), "", "", 206, "Range", "bytes=0-3")
	if w.Body.String() != "%PDF" {
		t.Fatalf("range: %q", w.Body.String())
	}

	// Gone since it was sent.
	os.Remove(report)
	want(t, reg, "GET", sentURL("p1", report), "", "", 404)
}

// agyStep is one line of agy's (Antigravity's) transcript; a call's args
// are JSON texts, as agy writes them.
func agyStep(t *testing.T, i int, typ, status string, extra map[string]any) string {
	m := map[string]any{"step_index": i, "source": "MODEL", "type": typ, "status": status, "created_at": "2026-12-14T01:00:00Z"}
	for k, v := range extra {
		m[k] = v
	}
	return sentLine(t, m)
}

func agyRun(t *testing.T, i int, cmd string) string {
	quoted, _ := json.Marshal(cmd)
	return agyStep(t, i, "PLANNER_RESPONSE", "DONE", map[string]any{"content": "Sending it.",
		"tool_calls": []any{map[string]any{"name": "run_command", "args": map[string]any{"CommandLine": string(quoted), "Cwd": `"/w"`, "toolSummary": `"Send screenshot via Alma"`}}}})
}

// The phone draws a send's picture for every pane its chat reads; agy's
// (X: @Oxidane1), opencode's and grok's were answered 404, so the row of
// screenshots under an agy agent's steps stayed grey placeholders.
func TestSentServesEveryChatFormat(t *testing.T) {
	for _, format := range []string{"agy", "opencode", "grok", "pi", "codex"} {
		t.Run(format, func(t *testing.T) {
			if format == "pi" || format == "codex" {
				// Only that the route reads them at all; their lines have tests of their own.
				reg, root, transcript := sentSetupAs(t, format)
				shot := filepath.Join(root, "shot.png")
				write(t, shot, "png")
				write(t, transcript, "")
				want(t, reg, "GET", sentURL("p1", shot), "", "", 404) // read, nothing sent
				return
			}
			reg, root, transcript := sentSetupAs(t, format)
			shot := filepath.Join(root, "shots", "home native.png")
			secret := filepath.Join(root, "home", ".ssh", "id_ed25519")
			write(t, shot, "\x89PNG")
			write(t, secret, "key")
			if format == "agy" {
				write(t, transcript, agyStep(t, 0, "USER_INPUT", "DONE", map[string]any{"source": "USER_EXPLICIT", "content": "<USER_REQUEST>\nsend me the shots\n</USER_REQUEST>"})+
					agyRun(t, 1, `astra-app send photo "`+shot+`"`)+
					agyStep(t, 2, "GENERIC", "DONE", map[string]any{"content": "The command exited with code 0.\nOutput:\nsent\n"})+
					agyRun(t, 3, "astra-app send file "+secret)+
					agyStep(t, 4, "GENERIC", "ERROR", map[string]any{"content": "denied"}))
			} else {
				write(t, transcript, bashCall(t, "t1", `astra-app send photo "`+shot+`"`)+bashResult(t, "t1", false)+
					bashCall(t, "t2", "astra-app send file "+secret)+bashResult(t, "t2", true))
			}
			w := want(t, reg, "GET", sentURL("p1", shot), "", "", 200)
			if w.Body.String() != "\x89PNG" || w.Header().Get("Content-Type") != "image/png" {
				t.Fatalf("got %q %q", w.Body.String(), w.Header().Get("Content-Type"))
			}
			want(t, reg, "GET", sentURL("p1", secret), "", "", 404) // the send failed
		})
	}
}

func appendTo(t *testing.T, p, s string) {
	t.Helper()
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(s); err != nil {
		t.Fatal(err)
	}
}

func TestSentFiles(t *testing.T) {
	t.Setenv("HOME", "/Users/me")
	for _, tc := range []struct {
		cmd  string
		want []string
	}{
		{`astra-app send file "/tmp/a b.pdf" "cap"`, []string{"/tmp/a b.pdf"}},
		{`astra-app send photo /tmp/x.png && astra-app send file '/tmp/y.zip'`, []string{"/tmp/x.png", "/tmp/y.zip"}},
		{`~/.local/bin/astra-app send file ~/Downloads/r.pdf`, []string{"/Users/me/Downloads/r.pdf"}},
		{`astra-app send file relative.pdf`, nil},
		{`echo astra-app send file /tmp/a.pdf`, nil},
		{`astra-app send text hello`, nil},
		{`astra-app send file --chat c1 /tmp/a.pdf`, []string{"/tmp/a.pdf"}},
		{`astra-app send widget "/tmp/w/chart.html" "Downloads"`, []string{"/tmp/w/chart.html"}},
	} {
		if got := SentFiles(tc.cmd); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %v want %v", tc.cmd, got, tc.want)
		}
	}
}

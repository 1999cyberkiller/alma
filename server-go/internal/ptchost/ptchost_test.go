package ptchost

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// fakeNode answers invoke with a call record and list with a body,
// keeping what it was sent.
type fakeNode struct {
	srv          *httptest.Server
	secret, ctx  string
	body, client string
}

func newFakeNode(t *testing.T) *fakeNode {
	f := &fakeNode{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.secret = r.Header.Get("X-Alma-Go-Secret")
		f.ctx = r.Header.Get(ContextHeader)
		f.client = r.Header.Get(CallHeader)
		b, _ := io.ReadAll(r.Body)
		f.body = string(b)
		if r.URL.Path == "/api/tools/invoke" {
			rec := `{"name":"Read","ok":true,"durationMs":3,"args":"{}","resultTokens":120}`
			w.Header().Set(CallHeader, base64.StdEncoding.EncodeToString([]byte(rec)))
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"result":"ok"}`))
			return
		}
		_, _ = w.Write([]byte(`{"tools":[]}`))
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func setHome(t *testing.T) string {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", filepath.Join(home, "AppData"))
	t.Setenv("XDG_DATA_HOME", "")
	return home
}

func TestSession(t *testing.T) {
	setHome(t)
	node := newFakeNode(t)
	addr := strings.TrimPrefix(node.srv.URL, "http://")
	h := New(func() string { return addr }, "s3cret", http.DefaultTransport)
	reg := router.New("")
	h.Register(reg)

	id, token := h.Open(Context{ThreadID: "th", MessageID: "m", Source: "ptc-sandbox", ParentToolCallID: "tc", TurnID: "tu"})
	if !regexp.MustCompile(`^ptc-\d+-[0-9a-f]{12}$`).MatchString(id) || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(token) {
		t.Fatalf("id %q token %q", id, token)
	}

	// Anything not a Go session is Node's.
	for what, body := range map[string]string{
		"not JSON":  `{`,
		"no name":   `{"session":"` + id + `","token":"` + token + `"}`,
		"ad hoc":    `{"name":"Read","args":{}}`,
		"bad token": `{"name":"Read","session":"` + id + `","token":"x"}`,
		"unknown":   `{"name":"Read","session":"ptc-1-aa","token":"` + token + `"}`,
	} {
		if _, err := routetest.Do(t, reg, "POST", "/api/tools/invoke", body); !errors.Is(err, httpx.ErrDefer) {
			t.Errorf("%s: err %v, want defer", what, err)
		}
	}
	if _, err := routetest.Do(t, reg, "GET", "/api/tools/list?session="+id, ""); !errors.Is(err, httpx.ErrDefer) {
		t.Errorf("list without token: err %v", err)
	}

	body := `{"name":"Read","args":{"file_path":"/x"},"session":"` + id + `","token":"` + token + `"}`
	req := httptest.NewRequest("POST", "/api/tools/invoke", strings.NewReader(body))
	req.Header.Set(CallHeader, "forged")
	w := httptest.NewRecorder()
	if err := reg.Lookup(req).Handler(w, req, []byte(body), false); err != nil {
		t.Fatal(err)
	}
	if w.Code != 200 || w.Body.String() != `{"result":"ok"}` || w.Header().Get(CallHeader) != "" {
		t.Fatalf("invoke: %d %q %v", w.Code, w.Body.String(), w.Header())
	}
	if node.secret != "s3cret" || node.body != body || node.client != "" {
		t.Fatalf("forwarded: secret %q body %q call %q", node.secret, node.body, node.client)
	}
	raw, _ := base64.StdEncoding.DecodeString(node.ctx)
	if string(raw) != `{"threadId":"th","messageId":"m","source":"ptc-sandbox","parentToolCallId":"tc","turnId":"tu"}` {
		t.Fatalf("context %s", raw)
	}

	if w, err := routetest.Do(t, reg, "GET", "/api/tools/list?session="+id+"&token="+token, ""); err != nil || w.Body.String() != `{"tools":[]}` {
		t.Fatalf("list: %v %q", err, w.Body.String())
	}

	c := h.Close(id, 20)
	if string(c.ToolCalls) != `[{"name":"Read","ok":true,"durationMs":3,"args":"{}","resultTokens":120}]` || c.SavedTokens != 100 ||
		c.Note != "Only stdout is shown to you; 1 tool result(s) (~120 tokens) stayed in the sandbox, saving ~100 context tokens." {
		t.Fatalf("close: %s %v %q", c.ToolCalls, c.SavedTokens, c.Note)
	}
	// Closed: Node's again.
	if _, err := routetest.Do(t, reg, "POST", "/api/tools/invoke", body); !errors.Is(err, httpx.ErrDefer) {
		t.Fatalf("after close: %v", err)
	}

	// A run with no calls still records, and lists [].
	id2, _ := h.Open(Context{})
	c = h.Close(id2, 50)
	if string(c.ToolCalls) != `[]` || c.SavedTokens != 0 {
		t.Fatalf("empty close: %s %v", c.ToolCalls, c.SavedTokens)
	}
	id3, _ := h.Open(Context{})
	h.Discard(id3)
	if _, ok := h.verify(id3, "x"); ok {
		t.Fatal("discarded session verifies")
	}

	home, _ := os.UserHomeDir()
	var p string
	switch {
	case fileExists(filepath.Join(home, "Library", "Application Support", "astra-app", "ptc-stats.json")):
		p = filepath.Join(home, "Library", "Application Support", "astra-app", "ptc-stats.json")
	case fileExists(filepath.Join(home, ".local", "share", "astra-app", "ptc-stats.json")):
		p = filepath.Join(home, ".local", "share", "astra-app", "ptc-stats.json")
	default:
		p = filepath.Join(home, "AppData", "alma", "ptc-stats.json")
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var st struct {
		TotalRuns, TotalToolCalls, TotalResultTokens, TotalStdoutTokens, TotalSavedTokens float64
	}
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatal(err)
	}
	if st.TotalRuns != 2 || st.TotalToolCalls != 1 || st.TotalResultTokens != 120 || st.TotalStdoutTokens != 70 || st.TotalSavedTokens != 100 {
		t.Fatalf("stats %s", b)
	}
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

func TestNativeInvokeErrorStatus(t *testing.T) {
	setHome(t)
	h := New(func() string { return "" }, "s3cret", http.DefaultTransport)
	reg := router.New("")
	h.Register(reg)

	id, token := h.Open(Context{
		Native: func(_ context.Context, _ []byte) ([]byte, []byte, bool) {
			return []byte(`{"error":"No tab with id: 757718888.","isError":true}`),
				[]byte(`{"name":"ChromeRelayCloseTab","ok":false,"durationMs":1,"error":"No tab with id: 757718888."}`),
				true
		},
	})
	body := `{"name":"ChromeRelayCloseTab","args":{"tabId":757718888},"session":"` + id + `","token":"` + token + `"}`
	w, err := routetest.Do(t, reg, "POST", "/api/tools/invoke", body)
	if err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500; body = %s", w.Code, w.Body.String())
	}
	if w.Body.String() != `{"error":"No tab with id: 757718888.","isError":true}` {
		t.Fatalf("body = %s", w.Body.String())
	}
}

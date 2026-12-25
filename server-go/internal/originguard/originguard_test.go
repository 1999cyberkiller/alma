package originguard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

type guardCase struct {
	Name, Method, Path, Allowed, CORS string
	Host                              *string
	Headers                           map[string]any
	OK                                bool
}

func cases(t *testing.T) []guardCase {
	t.Helper()
	b, err := os.ReadFile("testdata/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var out []guardCase
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func (c guardCase) request() *http.Request {
	r := httptest.NewRequest("GET", "http://127.0.0.1:24001/api/threads", nil)
	if c.Method != "" {
		r.Method = c.Method
	}
	if c.Path != "" {
		r.URL.Path = c.Path
	}
	if c.Host != nil {
		r.Host = *c.Host
	}
	for k, v := range c.Headers {
		if vs, ok := v.([]any); ok {
			for _, x := range vs {
				r.Header.Add(k, x.(string))
			}
			continue
		}
		r.Header.Set(k, v.(string))
	}
	return r
}

// TestCases: electron/origin-guard.test.ts reads the same table.
func TestCases(t *testing.T) {
	for _, c := range cases(t) {
		if ok, cors := check(c.request(), parseAllowed(c.Allowed)); ok != c.OK || cors != c.CORS {
			t.Errorf("%s: %v %q, want %v %q", c.Name, ok, cors, c.OK, c.CORS)
		}
	}
}

func TestRefuse(t *testing.T) {
	r := httptest.NewRequest("POST", "http://127.0.0.1:24001/api/terminal/exec", strings.NewReader(`{"command":"id"}`))
	r.Header.Set("Origin", "https://evil.example")
	w := httptest.NewRecorder()
	if !Refuse(w, r) || w.Code != 403 || !strings.Contains(w.Body.String(), EnvAllowed) || w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("%d %s %v", w.Code, w.Body, w.Header())
	}
	r.Header.Del("Origin")
	if w = httptest.NewRecorder(); Refuse(w, r) || w.Body.Len() != 0 {
		t.Fatalf("a program was refused: %d %s", w.Code, w.Body)
	}
}

func TestStripBrowser(t *testing.T) {
	h := http.Header{"Origin": {"https://relay.example"}, "Sec-Fetch-Site": {"same-origin"}, "Accept": {"*/*"}}
	if StripBrowser(h); len(h) != 1 || h.Get("Accept") == "" {
		t.Fatal(h)
	}
}

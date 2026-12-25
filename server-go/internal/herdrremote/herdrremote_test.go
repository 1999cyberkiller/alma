package herdrremote

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The cases of electron/herdr-remote/herdr-remote.test.ts, and more.
func TestParseRemotePath(t *testing.T) {
	s := &Service{token: "tok_en-1"}
	base := Prefix + "tok_en-1/0123456789abcdef"
	uuid := "0F1E2D3C-4B5A-6978-8796-A5B4C3D2E1F0"
	for _, tc := range []struct {
		in   string
		rest string // "" = null
	}{
		{base + "/api/herdr/info", "/api/herdr/info"},
		{base + "/api/herdr/info?x=1", "/api/herdr/info?x=1"},
		{base + "/ws/herdr", "/ws/herdr"},
		{base + "/ws/herdr/chat", "/ws/herdr/chat"},
		{base + "/ws/screen", "/ws/screen"},
		{base + "/ws/chrome", "/ws/chrome"},
		{base + "/api/simulators", "/api/simulators"},
		{base + "/api/simulators/" + uuid + "/boot", "/api/simulators/" + uuid + "/boot"},
		{base + "/api/simulators/android:emulator-5554/shutdown", "/api/simulators/android:emulator-5554/shutdown"},
		{base + "/ws/simulator/android:Pixel_8", "/ws/simulator/android:Pixel_8"},
		{base + "/api/herdr%2Finfo", "/api/herdr%2Finfo"},
		{base + "/api/herdr/a%0Ab", "/api/herdr/a%0Ab"},
		{base + "/ws/herdr/Chat", ""},
		{base + "/ws/screenx", ""},
		{base + "/api/health", "/api/health"},
		{base + "/api/healthy", ""},
		{base + "/api/health/x", ""},
		{base + "/api/herdr/", ""},
		{base + "/api/herdr/%zz", ""},
		{base + "/api/herdr/%ED%A0%80", ""},
		{base + "/api/herdr/a..b", ""},
		{base + "/api/herdr/a%5Cb", ""},
		{base + "/api/simulators/x/boot", ""},
		{base, ""},
		{Prefix + "tok_en-2/0123456789abcdef/api/herdr/info", ""},
		{Prefix + "tok_en-1x/0123456789abcdef/api/herdr/info", ""},
		{Prefix + "tok_en-1/0123456789ABCDEF/api/herdr/info", ""},
		{"/API/herdr-remote/tok_en-1/0123456789abcdef/api/herdr/info", ""},
	} {
		host, rest, ok := s.ParseRemotePath(tc.in)
		if ok != (tc.rest != "") || rest != tc.rest || (ok && host != "0123456789abcdef") {
			t.Errorf("%s: got %q %q %v, want rest %q", tc.in, host, rest, ok, tc.rest)
		}
	}
}

func TestServeHTTP(t *testing.T) {
	s := &Service{token: "tok"}
	for _, tc := range []struct {
		target, code string // code "" = defer
		hdr          map[string]string
	}{
		{"/api/herdr-remote/tok/0123456789abcdef/api/herdr/info", "unknown_host", nil},
		{"/api/herdr-remote/bad/0123456789abcdef/api/herdr/info", "not_found", nil},
		{"/API/herdr-remote/tok/0123456789abcdef/api/herdr/info", "", nil},
		{"/api/herdr-remote/tok/0123456789abcdef/api/herdr/info", "", map[string]string{"Content-Encoding": "gzip"}},
	} {
		r := httptest.NewRequest(http.MethodGet, tc.target, nil)
		for k, v := range tc.hdr {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		err := s.serveHTTP(w, r, nil, false)
		if tc.code == "" {
			if err == nil {
				t.Errorf("%s: answered, want defer", tc.target)
			}
			continue
		}
		if err != nil || w.Code != 404 || !strings.Contains(w.Body.String(), `"code":"`+tc.code+`"`) {
			t.Errorf("%s: %v %d %s", tc.target, err, w.Code, w.Body)
		}
	}
	r := httptest.NewRequest(http.MethodPost, "/api/herdr-remote/x", nil)
	if err := s.serveHTTP(httptest.NewRecorder(), r, make([]byte, rawLimit+1), false); err == nil {
		t.Error("a body over 30mb: answered, want defer")
	}
}

func TestOwnsSocket(t *testing.T) {
	for _, tc := range []struct {
		target, host, pathname string
		want                   bool
	}{
		{"/api/herdr-remote/x", "127.0.0.1:24001", "/api/herdr-remote/x", true},
		{"/api/herdr-remote/x", "localhost", "/api/herdr-remote/x", true},
		{"/ws/herdr", "localhost", "/ws/herdr", false},
		{"/api/herdr-remote/x", "", "/api/herdr-remote/x", false},
		{"/api/herdr-remote/x", "[::1]:1", "/api/herdr-remote/x", false},
		{"//h/api/herdr-remote/x", "localhost", "//h/api/herdr-remote/x", false},
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RequestURI, r.Host = tc.target, tc.host
		if got := OwnsSocket(r, tc.pathname); got != tc.want {
			t.Errorf("%s host %q: %v, want %v", tc.target, tc.host, got, tc.want)
		}
	}
}

package sidecar

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"testing"
)

// Discord: Alex: two people signed in on one Mac, each with Alma open. The
// second one's app found the first one's server on 24001 answering and
// attached to it: its window showed the other person's chats.
func TestFa6ClaimSkipsAnotherUsersServer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no uid on Windows")
	}
	serve := func(body string) *httptest.Server {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, body)
		}))
		t.Cleanup(s.Close)
		return s
	}
	me := os.Getuid()
	for _, c := range []struct {
		name, body string
		foreign    bool
	}{
		{"another user's", fmt.Sprintf(`{"status":"ok","name":"Mac","uid":%d}`, me+1), true},
		{"ours", fmt.Sprintf(`{"status":"ok","name":"Mac","uid":%d}`, me), false},
		{"an older server that does not say", `{"status":"ok","name":"Mac"}`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := serve(c.body)
			if got := fa6ForeignUser(context.Background(), s.URL); got != c.foreign {
				t.Fatalf("fa6ForeignUser = %v, want %v", got, c.foreign)
			}
			if c.foreign && fa6Claim(context.Background(), s.URL, 1) {
				t.Fatal("fa6Claim attached to another user's server")
			}
		})
	}
}

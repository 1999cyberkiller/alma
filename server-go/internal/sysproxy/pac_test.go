package sysproxy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestParsePACResult(t *testing.T) {
	for in, want := range map[string]string{
		"PROXY 127.0.0.1:7890; SOCKS5 127.0.0.1:7890; DIRECT": "http://127.0.0.1:7890",
		"DIRECT":                         "",
		"SOCKS5 127.0.0.1:7891":          "socks5://127.0.0.1:7891",
		"SOCKS 10.0.0.2:1080; DIRECT":    "socks5://10.0.0.2:1080",
		"HTTPS proxy.example:443":        "https://proxy.example:443",
		"  proxy 10.0.0.3:3128 ;DIRECT ": "http://10.0.0.3:3128",
		"QUIC x:1; PROXY y:2":            "http://y:2",
	} {
		if got, ok := ParsePACResult(in); !ok || got != want {
			t.Errorf("%q: %q %v, want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "PROXY", "garbage"} {
		if _, ok := ParsePACResult(in); ok {
			t.Errorf("%q: usable", in)
		}
	}
}

// Clash's PAC mode on macOS: "Follow system proxy" goes through the proxy
// the PAC file names instead of going direct (Discord: TheSiren).
func TestResolverPAC(t *testing.T) {
	out := "  ProxyAutoConfigEnable : 1\n  ProxyAutoConfigURLString : http://127.0.0.1:7890/pac\n"
	if c := ParseScutil(out); c.PAC != "http://127.0.0.1:7890/pac" || !c.Auto {
		t.Fatalf("%+v", c)
	}
	now := time.Unix(1000, 0)
	var evals, fetches atomic.Int32
	var fail atomic.Bool
	r := &Resolver{
		Load: func(context.Context) (Config, error) {
			c := ParseScutil(out + "  SOCKSEnable : 1\n  SOCKSProxy : 127.0.0.1\n  SOCKSPort : 9\n")
			return c, nil
		},
		Now: func() time.Time { return now },
		FetchPAC: func(_ context.Context, u string) (string, error) {
			fetches.Add(1)
			if u != "http://127.0.0.1:7890/pac" {
				t.Errorf("fetched %s", u)
			}
			return "function FindProxyForURL(u, h) {}", nil
		},
		PAC: func(_ context.Context, script string, ts [][2]string) ([]string, error) {
			evals.Add(1)
			if fail.Load() {
				return nil, errors.New("boom")
			}
			var res []string
			for _, x := range ts {
				if strings.HasSuffix(x[1], ".cn") {
					res = append(res, "DIRECT")
				} else {
					res = append(res, "PROXY 127.0.0.1:7890; DIRECT")
				}
			}
			return res, nil
		},
	}
	ctx := context.Background()
	got := func(u string) string {
		s, _ := r.Resolve(ctx, u)
		return s
	}
	if g := got("https://api.openai.com/v1/chat/completions"); g != "http://127.0.0.1:7890" {
		t.Fatal(g)
	}
	if g := got("https://api.openai.com/v1/models"); g != "http://127.0.0.1:7890" || evals.Load() != 1 {
		t.Fatal("a host asked again:", g, evals.Load())
	}
	if g := got("https://x.cn/"); g != "" {
		t.Fatal(g)
	}
	if g := got("http://localhost:24001/api"); g != "" || evals.Load() != 2 {
		t.Fatal("localhost:", g, evals.Load())
	}
	// The script broken: the manual proxies (SOCKS here).
	now = now.Add(time.Minute)
	fail.Store(true)
	if g := got("https://api.anthropic.com/"); g != "socks5://127.0.0.1:9" {
		t.Fatal(g)
	}
	if fetches.Load() != 2 {
		t.Fatal("script not read again after the TTL:", fetches.Load())
	}
}

func TestEvalPACOnMac(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS only")
	}
	script := `function FindProxyForURL(url, host) {
		if (isPlainHostName(host) || shExpMatch(host, "*.cn") || dnsDomainIs(host, ".baidu.com")) return "DIRECT";
		if (isInNet(host, "10.0.0.0", "255.0.0.0")) return "DIRECT";
		if (!weekdayRange("SUN", "SAT") || dnsDomainLevels(host) < 1 || !myIpAddress()) return "BROKEN";
		return "PROXY 127.0.0.1:7890; SOCKS5 127.0.0.1:7890; DIRECT";
	}`
	res, err := evalPAC(context.Background(), script, [][2]string{
		{"https://api.openai.com/", "api.openai.com"},
		{"https://www.baidu.com/", "www.baidu.com"},
		{"http://intranet/", "intranet"},
		{"http://10.1.2.3/", "10.1.2.3"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"PROXY 127.0.0.1:7890; SOCKS5 127.0.0.1:7890; DIRECT", "DIRECT", "DIRECT", "DIRECT"}
	if strings.Join(res, "|") != strings.Join(want, "|") {
		t.Fatalf("%q", res)
	}
	// A file: URL is read from disk.
	f := filepath.Join(t.TempDir(), "p.pac")
	os.WriteFile(f, []byte(script), 0o644)
	if s, err := fetchPAC(context.Background(), "file://"+f); err != nil || s != script {
		t.Fatal(s, err)
	}
}

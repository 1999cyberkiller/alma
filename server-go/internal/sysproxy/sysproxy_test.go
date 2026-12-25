package sysproxy

import (
	"context"
	"errors"
	"testing"
	"time"
)

const scutilManual = `<dictionary> {
  ExceptionsList : <array> {
    0 : *.local
    1 : 169.254/16
    2 : .corp.example.invalid
    3 : 10.0.0.0/8
  }
  ExcludeSimpleHostnames : 1
  FTPPassive : 1
  HTTPEnable : 1
  HTTPPort : 7890
  HTTPProxy : 127.0.0.1
  HTTPSEnable : 1
  HTTPSPort : 7891
  HTTPSProxy : 127.0.0.1
  SOCKSEnable : 1
  SOCKSPort : 7892
  SOCKSProxy : 127.0.0.1
}
`

func TestG359Scutil(t *testing.T) {
	c := ParseScutil(scutilManual)
	for target, want := range map[string]string{
		"https://api.example.invalid":        "http://127.0.0.1:7891",
		"http://api.example.invalid/v1":      "http://127.0.0.1:7890",
		"wss://api.example.invalid":          "http://127.0.0.1:7891",
		"ftp://files.example.invalid":        "socks5://127.0.0.1:7892",
		"https://printer.local":              "",
		"https://git.corp.example.invalid":   "",
		"https://corp.example.invalid":       "http://127.0.0.1:7891",
		"http://10.1.2.3:8080":               "",
		"http://intranet":                    "",
		"http://localhost:24001":             "",
		"http://127.0.0.1:11434":             "",
		"http://[::1]:8080":                  "",
		"http://169.254.169.254/latest":      "",
		"https://api.example.invalid:8443/x": "http://127.0.0.1:7891",
	} {
		if got := c.For(target); got != want {
			t.Errorf("%s: %q, want %q", target, got, want)
		}
	}
	if c.Auto {
		t.Error("no PAC set, yet Auto")
	}
	if len(c.Bypass) != 5 || c.Bypass[0].Local != true || c.Bypass[2].Net == nil || c.Bypass[2].Net.String() != "169.254.0.0/16" {
		t.Errorf("bypass rules: %+v", c.Bypass)
	}
}

func TestG359ScutilOff(t *testing.T) {
	off := `<dictionary> {
  ExceptionsList : <array> {
    0 : *.local
  }
  FTPPassive : 1
  HTTPEnable : 0
  HTTPProxy : 127.0.0.1
  HTTPPort : 7890
}
`
	if got := ParseScutil(off).For("https://api.example.invalid"); got != "" {
		t.Fatalf("disabled proxy used: %q", got)
	}
	pac := `<dictionary> {
  ProxyAutoConfigEnable : 1
  ProxyAutoConfigURLString : http://pac.example.invalid/proxy.pac
}
`
	c := ParseScutil(pac)
	if !c.Auto || c.For("https://api.example.invalid") != "" {
		t.Fatalf("PAC only: auto=%v for=%q", c.Auto, c.For("https://api.example.invalid"))
	}
	// Only HTTPS set: an http URL goes direct (no SOCKS fallback).
	https := `<dictionary> {
  HTTPSEnable : 1
  HTTPSProxy : proxy.example.invalid
}
`
	c = ParseScutil(https)
	if got := c.For("https://a.example.invalid"); got != "http://proxy.example.invalid:80" {
		t.Errorf("https: %q", got)
	}
	if got := c.For("http://a.example.invalid"); got != "" {
		t.Errorf("http: %q", got)
	}
}

func TestG359WinInet(t *testing.T) {
	c := FromWinInet(WinInet{Enable: true, Server: "127.0.0.1:7890", Override: "localhost;127.*;10.*;*.corp.example.invalid;<local>"})
	for target, want := range map[string]string{
		"https://api.example.invalid":    "http://127.0.0.1:7890",
		"http://api.example.invalid":     "http://127.0.0.1:7890",
		"https://x.corp.example.invalid": "",
		"http://10.0.0.8":                "",
		"http://intranet":                "",
	} {
		if got := c.For(target); got != want {
			t.Errorf("%s: %q, want %q", target, got, want)
		}
	}
	c = FromWinInet(WinInet{Enable: true, Server: "http=h1.example.invalid:8080;https=h2.example.invalid:8443;socks=s.example.invalid:1080"})
	if got := c.For("https://a.example.invalid"); got != "http://h2.example.invalid:8443" {
		t.Errorf("per-scheme https: %q", got)
	}
	if got := c.For("http://a.example.invalid"); got != "http://h1.example.invalid:8080" {
		t.Errorf("per-scheme http: %q", got)
	}
	if got := c.For("ftp://a.example.invalid"); got != "socks5://s.example.invalid:1080" {
		t.Errorf("socks fallback: %q", got)
	}
	c = FromWinInet(WinInet{Enable: true, Server: "socks=s.example.invalid:1080"})
	if got := c.For("https://a.example.invalid"); got != "socks5://s.example.invalid:1080" {
		t.Errorf("socks only: %q", got)
	}
	if got := FromWinInet(WinInet{Server: "127.0.0.1:7890"}).For("https://a.example.invalid"); got != "" {
		t.Errorf("ProxyEnable 0 still proxied: %q", got)
	}
	if c := FromWinInet(WinInet{AutoConfig: "http://pac.example.invalid/x.pac"}); !c.Auto {
		t.Error("AutoConfigURL not seen")
	}
	c = FromWinInet(WinInet{Enable: true, Server: "https://h.example.invalid:443"})
	if got := c.For("http://a.example.invalid"); got != "https://h.example.invalid:443" {
		t.Errorf("scheme prefix: %q", got)
	}
}

func TestG359Env(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	c := FromEnv(env(map[string]string{
		"https_proxy": "http://user:pw@127.0.0.1:7890/",
		"HTTP_PROXY":  "127.0.0.1:7891",
		"no_proxy":    "corp.example.invalid,.lan,192.168.0.0/16",
	}))
	for target, want := range map[string]string{
		"https://api.example.invalid":    "http://127.0.0.1:7890",
		"http://api.example.invalid":     "http://127.0.0.1:7891",
		"https://corp.example.invalid":   "",
		"https://a.corp.example.invalid": "",
		"http://nas.lan":                 "",
		"http://192.168.1.2":             "",
		"http://localhost:3000":          "",
	} {
		if got := c.For(target); got != want {
			t.Errorf("%s: %q, want %q", target, got, want)
		}
	}
	if got := FromEnv(env(map[string]string{"ALL_PROXY": "socks5://127.0.0.1:1080"})).For("https://a.example.invalid"); got != "socks5://127.0.0.1:1080" {
		t.Errorf("all_proxy: %q", got)
	}
	if got := FromEnv(env(map[string]string{"SOCKS_SERVER": "127.0.0.1:1080"})).For("http://a.example.invalid"); got != "socks5://127.0.0.1:1080" {
		t.Errorf("SOCKS_SERVER: %q", got)
	}
	if got := FromEnv(env(map[string]string{"https_proxy": "http://127.0.0.1:7890", "no_proxy": "*"})).For("https://a.example.invalid"); got != "" {
		t.Errorf("no_proxy *: %q", got)
	}
	if got := FromEnv(env(nil)).For("https://a.example.invalid"); got != "" {
		t.Errorf("no env: %q", got)
	}
}

func TestG359Rules(t *testing.T) {
	c := Config{Single: &Proxy{Scheme: "http", Host: "p.example.invalid", Port: 8080}}
	c.Bypass, c.NoImplicit = ParseRules("<-loopback> https://*.secure.example.invalid; *.example.invalid:8443 [::1]", false)
	if !c.NoImplicit {
		t.Fatal("<-loopback> not read")
	}
	for target, want := range map[string]string{
		"http://localhost":                 "http://p.example.invalid:8080",
		"https://a.secure.example.invalid": "",
		"http://a.secure.example.invalid":  "http://p.example.invalid:8080",
		"https://a.example.invalid:8443":   "",
		"https://a.example.invalid":        "http://p.example.invalid:8080",
		"http://[::1]:9":                   "",
	} {
		if got := c.For(target); got != want {
			t.Errorf("%s: %q, want %q", target, got, want)
		}
	}
	v6 := Proxy{Scheme: "http", Host: "fd00::1", Port: 3128}
	if v6.URI() != "http://[fd00::1]:3128" {
		t.Errorf("v6 uri: %s", v6.URI())
	}
	if ParseProxy("host:notaport", "http") != nil || ParseProxy("gopher://h:1", "http") != nil {
		t.Error("bad proxy parsed")
	}
}

func TestG359ResolverCaches(t *testing.T) {
	now := time.Unix(1000, 0)
	loads := 0
	r := &Resolver{Now: func() time.Time { return now }, Load: func(context.Context) (Config, error) {
		loads++
		if loads == 3 {
			return Config{}, errors.New("scutil: boom")
		}
		return Config{HTTPS: &Proxy{Scheme: "http", Host: "127.0.0.1", Port: 7890}}, nil
	}}
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if got, err := r.Resolve(ctx, "https://a.example.invalid"); err != nil || got != "http://127.0.0.1:7890" {
			t.Fatalf("resolve: %q %v", got, err)
		}
	}
	if loads != 1 {
		t.Fatalf("loads = %d, want 1 inside the TTL", loads)
	}
	now = now.Add(31 * time.Second)
	r.Resolve(ctx, "https://a.example.invalid")
	now = now.Add(31 * time.Second)
	if got, _ := r.Resolve(ctx, "https://a.example.invalid"); got != "" || loads != 3 {
		t.Fatalf("an unreadable config: %q after %d loads, want direct", got, loads)
	}
}

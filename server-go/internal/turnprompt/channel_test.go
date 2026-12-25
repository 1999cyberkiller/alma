package turnprompt

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"
)

type digest struct {
	Length int    `json:"length"`
	Sha256 string `json:"sha256"`
}

func digestOf(s string) digest {
	sum := sha256.Sum256([]byte(s))
	return digest{len(utf16.Encode([]rune(s))), hex.EncodeToString(sum[:])}
}

type channelFixture struct {
	Files map[string]string `json:"files"`
	Dirs  []string          `json:"dirs"`
}

func buildChannelHome(t *testing.T, fx channelFixture) string {
	t.Helper()
	home := t.TempDir()
	groups := filepath.Join(home, ".config", "astra-app", "groups")
	for _, d := range fx.Dirs {
		if err := os.MkdirAll(filepath.Join(groups, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, h := range fx.Files {
		b, err := hex.DecodeString(h)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(groups, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(groups, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

func withChannelHome(t *testing.T, home string) {
	old := channelHome
	channelHome = func() (string, error) { return home, nil }
	t.Cleanup(func() { channelHome = old })
}

func TestChannelGolden(t *testing.T) {
	raw, err := os.ReadFile("testdata/channel-golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Source  string         `json:"source"`
		Fixture channelFixture `json:"fixture"`
		System  digest         `json:"system"`
		Dynamic digest         `json:"dynamic"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil || len(cases) != 9 {
		t.Fatal(err, len(cases))
	}
	for i, c := range cases {
		withChannelHome(t, buildChannelHome(t, c.Fixture))
		p, err := Channel(c.Source)
		if err != nil {
			t.Fatalf("%d %s: %v", i, c.Source, err)
		}
		if s, d := digestOf(p.System), digestOf(p.Dynamic); s != c.System || d != c.Dynamic {
			t.Errorf("%d %s: system %+v dynamic %+v %q", i, c.Source, s, d, p.Dynamic)
		}
	}
}

func TestChannelDiscord(t *testing.T) {
	withChannelHome(t, buildChannelHome(t, channelFixture{Files: map[string]string{"discord_2_a.log": "", "discord_1.log": "", "discord_2_b.log": ""}}))
	p, _ := Channel("discord")
	if !strings.Contains(p.Dynamic, "connected to these Discord channels:\n- Channel ID: 1.log (use `alma discord send 1.log \"message\"` to send, `alma discord messages 1.log` to read)\n- Channel ID: 2 (") {
		t.Fatalf("%q", p.Dynamic)
	}
	if strings.Count(p.Dynamic, "- Channel ID: 2 ") != 1 {
		t.Fatalf("dup: %q", p.Dynamic)
	}
	// A name Node would decode with replacement characters is Node's.
	// (APFS refuses such a name; ext4 takes it.)
	home := buildChannelHome(t, channelFixture{Dirs: []string{""}})
	if os.WriteFile(filepath.Join(home, ".config", "astra-app", "groups", "discord_\xff.log"), nil, 0o600) == nil {
		withChannelHome(t, home)
		if _, err := Channel("discord"); err != errChannelNode {
			t.Fatalf("non-UTF-8: %v", err)
		}
	}
	channelHome = func() (string, error) { return "", nil }
	if _, err := Channel("discord"); err != errChannelNode {
		t.Fatalf("no home: %v", err)
	}
	if p, err := Channel("telegram"); err != nil || !strings.HasPrefix(p.System, "\n\nTELEGRAM CHANNEL — ") || !strings.HasSuffix(p.System, "Never just agree verbally — write it down.") {
		t.Fatalf("telegram without a home: %v", err)
	}
}

func TestChannelBridge(t *testing.T) {
	withChannelHome(t, t.TempDir())
	w := httptest.NewRecorder()
	ServeChannel(w, httptest.NewRequest(http.MethodPost, ChannelPath, strings.NewReader(`{"source":"weixin"}`)))
	if !strings.HasPrefix(w.Body.String(), `{"result":{"system":"\n\nWECHAT CHANNEL — The user is chatting via WeChat (微信).`) || !strings.HasSuffix(w.Body.String(), `"dynamic":""}}`+"\n") {
		t.Fatal(w.Body.String()[:120])
	}
	channelHome = func() (string, error) { return "", os.ErrNotExist }
	w = httptest.NewRecorder()
	ServeChannel(w, httptest.NewRequest(http.MethodPost, ChannelPath, strings.NewReader(`{"source":"discord"}`)))
	if strings.TrimSpace(w.Body.String()) != `{"fallback":"turnchannel: node"}` {
		t.Fatal(w.Body.String())
	}
	t.Setenv("ALMA_NODE_TURN_CHANNEL", "")
	if got := ChannelChildEnv([]string{"A=1", ChannelEnv + "=old"}, "u"); strings.Join(got, " ") != "A=1 "+ChannelEnv+"=u" {
		t.Fatalf("%v", got)
	}
	t.Setenv("ALMA_NODE_TURN_CHANNEL", "1")
	if got := ChannelChildEnv([]string{ChannelEnv + "=old"}, "u"); len(got) != 0 {
		t.Fatalf("%v", got)
	}
}

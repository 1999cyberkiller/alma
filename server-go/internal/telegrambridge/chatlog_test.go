package telegrambridge

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func TestChatLogLine(t *testing.T) {
	ts := float64(1763548245123) // 2025-11-19T10:30:45.123Z
	for _, c := range []struct {
		name, body, file, line string
		ok                     bool
	}{
		{"user", `{"chatId":42,"from":"Ann","text":"hi\nthere\r","isBot":false,"timestamp":T,"messageId":7,"userId":42,"username":"ann"}`,
			"42_2025-11-19.log", "[10:30:45] [msg:7] [Ann (@ann) [id:42]]: hi there\r\n", true},
		{"no username", `{"chatId":42,"from":"Ann","text":"x","isBot":false,"timestamp":T,"messageId":7,"userId":42}`,
			"42_2025-11-19.log", "[10:30:45] [msg:7] [Ann (@unknown) [id:42]]: x\n", true},
		{"bot", `{"chatId":42,"from":"Alma","text":"ok","isBot":true,"timestamp":T,"messageId":1201,"userId":5}`,
			"42_2025-11-19.log", "[10:30:45] [msg:1201] [Alma]: ok\n", true},
		{"no ids", `{"chatId":-100,"from":"Bo","text":"🎤 \"v\"","isBot":false,"timestamp":T,"messageId":0}`,
			"-100_2025-11-19.log", "[10:30:45] [Bo]: 🎤 \"v\"\n", true},
		{"no text", `{"chatId":42,"from":"Ann","isBot":false,"timestamp":T}`, "", "", true},
		{"bad time", `{"chatId":42,"from":"Ann","text":"x","isBot":false,"timestamp":null}`, "", "", false},
		{"far time", `{"chatId":42,"from":"Ann","text":"x","isBot":false,"timestamp":8.6e15}`, "", "", false},
	} {
		raw := []byte(replaceT(c.body, jsonx.FormatNumber(ts)))
		v, err := jsonx.Parse(raw)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		o, _ := jsonx.AsObject(v)
		file, line, ok := chatLogLine("/d", o)
		if ok != c.ok || line != c.line || (c.file != "" && file != filepath.Join("/d", c.file)) {
			t.Errorf("%s: %q %q %v, want %q %q %v", c.name, file, line, ok, c.file, c.line, c.ok)
		}
	}
}

func replaceT(s, ts string) string {
	out := ""
	for _, r := range s {
		if r == 'T' {
			out += ts
		} else {
			out += string(r)
		}
	}
	return out
}

func TestChatLogAppends(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	s := New(Config{Logf: func(string, ...any) {}})
	for _, b := range []string{
		`{"chatId":9,"from":"Ann","text":"one","isBot":false,"timestamp":1763548245123,"messageId":1,"userId":9,"username":"ann"}`,
		`{"chatId":9,"from":"Alma","text":"two","isBot":true,"timestamp":1763548246123,"messageId":2}`,
	} {
		v, _ := jsonx.Parse([]byte(b))
		o, _ := jsonx.AsObject(v)
		if !s.chatLog(o) {
			t.Fatal("not written in Go")
		}
	}
	got, err := os.ReadFile(filepath.Join(home, ".config", "astra-app", "chats", "9_2025-11-19.log"))
	if err != nil {
		t.Fatal(err)
	}
	want := "[10:30:45] [msg:1] [Ann (@ann) [id:9]]: one\n[10:30:46] [msg:2] [Alma]: two\n"
	if string(got) != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

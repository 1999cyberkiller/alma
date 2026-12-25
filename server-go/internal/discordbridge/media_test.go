package discordbridge

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"os"
	"testing"
)

func TestMediaDecodeBase64JS(t *testing.T) {
	raw := []byte("\x00\xffhello, inline image\xfe")
	std := base64.StdEncoding.EncodeToString(raw)
	for _, s := range []string{std, base64.RawURLEncoding.EncodeToString(raw), std[:8] + "\n" + std[8:], std + "=garbage"} {
		if got := decodeBase64JS(s); !bytes.Equal(got, raw) {
			t.Errorf("decodeBase64JS(%q) = %q", s, got)
		}
	}
}

func TestMediaExtname(t *testing.T) {
	for in, want := range map[string]string{"/a/b.PNG": "png", "/a/.ogg": "", "/a/b": "", "/a.d/b": "", "/a/b.tar.MP3": "mp3"} {
		if got := extname(in); got != want {
			t.Errorf("extname(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMediaPlan(t *testing.T) {
	png := base64.StdEncoding.EncodeToString([]byte("PNG1"))
	gif := base64.StdEncoding.EncodeToString([]byte("GIF2"))
	cases := []struct {
		name, msg               string
		ok, voiceByTool, selfie bool
		inline                  string
		png, gif                bool
	}{
		{name: "empty", msg: `{"role":"assistant"}`, ok: true},
		{name: "tts tool", msg: `{"parts":[{"type":"tool-Bash","input":{"command":"alma tts hi"}}]}`, ok: true, voiceByTool: true},
		{name: "send wav", msg: `{"parts":[{"type":"tool-Bash","input":{"command":"astra-app send /x/a.wav"}}]}`, ok: true, voiceByTool: true},
		{name: "send txt", msg: `{"parts":[{"type":"tool-Bash","input":{"command":"astra-app send /x/a.txt"}}]}`, ok: true},
		{name: "selfie args", msg: `{"parts":[{"type":"tool-Bash","args":{"command":"alma  Selfie"}}]}`, ok: true, selfie: true},
		{name: "selfie invocation", msg: `{"parts":[{"type":"tool-Bash","toolInvocation":{"args":{"input":"alma selfie x"}}}]}`, ok: true, selfie: true},
		{name: "selfie result", msg: `{"parts":[{"type":"tool-Bash","result":"ran alma selfie"}]}`, ok: true, selfie: true},
		{name: "selfie text", msg: `{"parts":[{"type":"tool-Bash","text":"alma selfie"}]}`, ok: true, selfie: true},
		{name: "selfie not tool", msg: `{"parts":[{"type":"text","text":"alma selfie"}]}`, ok: true},
		{name: "input only", msg: `{"parts":[{"type":"tool-Bash","input":{"command":"alma selfie"}}]}`, ok: true},
		{name: "last image", msg: `{"parts":[{"type":"file","mediaType":"image/png","url":"data:image/png;base64,` + png + `"},{"type":"file","mediaType":"image/gif","url":"data:image/gif;base64,` + gif + `"},{"type":"file","mediaType":"text/plain","url":"data:text/plain;base64,QQ=="}]}`, ok: true, inline: "GIF2", gif: true},
		{name: "last image not data", msg: `{"parts":[{"type":"file","mediaType":"image/png","url":"data:image/png;base64,` + png + `"},{"type":"file","mediaType":"image/jpeg","url":"https://x/y.jpg"}]}`, ok: true},
		{name: "no url", msg: `{"parts":[{"type":"file","mediaType":"image/png","url":"data:image/png;base64,` + png + `"},{"type":"file","mediaType":"image/jpeg"}]}`, ok: true, inline: "PNG1", png: true},
		{name: "bad media type", msg: `{"parts":[{"type":"file","mediaType":5,"url":"x"}]}`},
		{name: "bad url", msg: `{"parts":[{"type":"file","mediaType":"image/png","url":5}]}`},
		{name: "bad command", msg: `{"parts":[{"type":"tool-Bash","input":{"command":5}}]}`},
		{name: "bad type", msg: `{"parts":[{"type":5}]}`},
		{name: "bad parts", msg: `{"parts":"x"}`},
		{name: "null part", msg: `{"parts":[null]}`},
	}
	for _, c := range cases {
		p, ok := plan(parseObj(t, c.msg))
		if ok != c.ok {
			t.Errorf("%s: ok %v", c.name, ok)
			continue
		}
		if !ok {
			continue
		}
		if p.voiceByTool != c.voiceByTool || p.selfie != c.selfie {
			t.Errorf("%s: voiceByTool %v selfie %v", c.name, p.voiceByTool, p.selfie)
		}
		got := ""
		if p.inline != nil {
			got = string(p.inline.data)
			if p.inline.png != c.png || p.inline.gif != c.gif {
				t.Errorf("%s: png %v gif %v", c.name, p.inline.png, p.inline.gif)
			}
		}
		if got != c.inline {
			t.Errorf("%s: inline %q, want %q", c.name, got, c.inline)
		}
	}
}

func TestMediaConvertToOpus(t *testing.T) {
	old := ffmpegRun
	defer func() { ffmpegRun = old }()
	var args []string
	ffmpegRun = func(_ context.Context, a []string) error {
		args = a
		in, _ := os.ReadFile(a[2])
		return os.WriteFile(a[len(a)-1], append([]byte("OGG:"), in...), 0o644)
	}
	out, err := convertToOpus(context.Background(), []byte("mp3"))
	if err != nil || string(out) != "OGG:mp3" {
		t.Fatalf("convertToOpus = %q, %v", out, err)
	}
	if len(args) != 12 || args[3] != "-c:a" || args[4] != "libopus" {
		t.Errorf("args %q", args)
	}
	for _, f := range []string{args[2], args[11]} {
		if _, err := os.Stat(f); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s left behind", f)
		}
	}
	ffmpegRun = func(context.Context, []string) error { return errors.New("no ffmpeg") }
	if _, err := convertToOpus(context.Background(), []byte("mp3")); err == nil {
		t.Error("a failed ffmpeg converted")
	}
}

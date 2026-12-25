//go:build contract

package contract

import (
	"bufio"
	"context"
	"encoding/base64"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Read Aloud / TTS. Nothing here downloads a model, installs an engine or
// synthesizes speech: the routes are exercised through their validation,
// unconfigured and bookkeeping paths. Not called at all: POST
// /api/tts/setup (creates a Python venv and downloads ~2 GB) and POST
// /api/tts/speech/ensure-model (downloads a model; it has no validation).

func TestTtsLocalStatusAndProviderErrors(t *testing.T) {
	c := newClient(t)

	// route: GET /api/tts/local-status
	ls := c.get("/api/tts/local-status").Want(200).Obj()
	assertShape(t, "local-status", ls, obj{
		"available": "bool", "ready": "bool", "hasPython": "bool", "hasUv": "bool", "isAppleSilicon": "bool",
		"hasVenv": "bool", "hasDeps": "bool", "hasModel": "bool", "hasScript": "bool",
		"isSettingUp": "bool", "setupProgress": "any", "setupMessage": "string", "setupError": "string",
	})
	if ls["ready"] != false || ls["hasScript"] != false || ls["isSettingUp"] != false {
		t.Errorf("sandbox local TTS should be unset: %v", ls)
	}

	// route: POST /api/tts/generate
	r := c.post("/api/tts/generate", map[string]any{}).Want(400)
	if got := str(r.Obj()["error"]); got != "text is required" {
		t.Errorf("generate without text error = %q", got)
	}
	prevProvider := dig(c.get("/api/settings").Want(200).Obj(), "tts", "provider")
	ctPatchSettingsReset(t, c, map[string]any{"tts": map[string]any{"provider": "local"}}, map[string]any{"tts": map[string]any{"provider": prevProvider}})
	r = c.post("/api/tts/generate", map[string]any{"text": "hi"}).Want(500)
	if got := str(r.Obj()["error"]); got != "TTS generation failed" {
		t.Errorf("generate unconfigured error = %q", got)
	}

	// route: POST /api/tts/test
	r = c.post("/api/tts/test", map[string]any{}).Want(400)
	if got := str(r.Obj()["error"]); got != "Local TTS not set up. Model download required (~2.2GB)." {
		t.Errorf("test local error = %q", got)
	}
	if k := str(dig(c.get("/api/settings").Want(200).Obj(), "tts", "apiKey")); k != "" {
		t.Fatalf("a tts.apiKey is configured; the openai case would call OpenAI")
	}
	c.put("/api/settings", map[string]any{"tts": map[string]any{"provider": "openai"}}).Want(200)
	r = c.post("/api/tts/test", map[string]any{"text": "x"}).Want(400)
	if got := str(r.Obj()["error"]); got != "OpenAI API key not configured" {
		t.Errorf("test openai error = %q", got)
	}
	c.put("/api/settings", map[string]any{"tts": map[string]any{"provider": "ct-nope"}}).Want(200)
	r = c.post("/api/tts/test", map[string]any{}).Want(400)
	if got := str(r.Obj()["error"]); got != "Unsupported TTS provider: ct-nope" {
		t.Errorf("test unknown provider error = %q", got)
	}
}

func TestTtsSpeechSplitAndValidation(t *testing.T) {
	c := newClient(t)

	// route: POST /api/tts/speech/split
	for _, body := range []map[string]any{{}, {"text": 5}} {
		r := c.post("/api/tts/speech/split", body).Want(400)
		if got := str(r.Obj()["error"]); got != "text is required" {
			t.Errorf("split %v error = %q", body, got)
		}
	}
	sp := c.post("/api/tts/speech/split", map[string]any{"text": "Hello there. How are you? 你好。再见！"}).Want(200).Obj()
	assertShape(t, "split", sp, obj{"sentences": arr{"string"}})
	want := []string{"Hello there.", "How are you?", "你好。", "再见！"}
	got := sp["sentences"].([]any)
	if len(got) != len(want) {
		t.Fatalf("sentences = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("sentence %d = %q, want %q", i, got[i], want[i])
		}
	}
	if s := c.post("/api/tts/speech/split", map[string]any{"text": ""}).Want(200).Obj()["sentences"].([]any); len(s) != 0 {
		t.Errorf("split of empty text = %v", s)
	}

	// route: POST /api/tts/speech/synthesize
	for _, body := range []map[string]any{{}, {"text": "   "}, {"text": 1}} {
		r := c.post("/api/tts/speech/synthesize", body).Want(400)
		if got := str(r.Obj()["error"]); got != "text is required" {
			t.Errorf("synthesize %v error = %q", body, got)
		}
	}

	// Blank text loads nothing.
	// route: POST /api/tts/speech/prewarm
	assertShape(t, "prewarm", c.post("/api/tts/speech/prewarm", map[string]any{"text": "  "}).Want(200).Obj(), obj{"ok": true})
	assertShape(t, "prewarm", c.post("/api/tts/speech/prewarm", map[string]any{}).Want(200).Obj(), obj{"ok": true})

	// route: GET /api/tts/speech/model-status
	ms := c.get("/api/tts/speech/model-status").Want(200).Obj()
	assertShape(t, "model-status", ms, obj{"zh": "bool", "en": "bool", "available": "bool", "engine": "string"})

	// Deleting a model that is not there is fine; status reads it absent.
	// route: POST /api/tts/speech/delete-model
	for _, lang := range []string{"zh", "en", "other"} {
		assertShape(t, "delete-model", c.post("/api/tts/speech/delete-model", map[string]any{"lang": lang}).Want(200).Obj(), obj{"ok": true})
	}
	ms = c.get("/api/tts/speech/model-status").Want(200).Obj()
	if ms["zh"] != false || ms["en"] != false {
		t.Errorf("model-status after delete = %v", ms)
	}
}

func TestTtsSpeechEngines(t *testing.T) {
	c := newClient(t)

	// route: GET /api/tts/speech/engines
	en := c.get("/api/tts/speech/engines").Want(200).Obj()
	assertShape(t, "engines", en, obj{
		"supported": "bool", "engine": "string", "override": "string|null", "active": "string",
		"engines": arr{obj{"id": "string", "installable": "bool", "installed": "bool", "installing": "any", "approxBytes": "number", "running": "bool"}},
	})
	ids := map[string]map[string]any{}
	for _, e := range en["engines"].([]any) {
		m := e.(map[string]any)
		ids[str(m["id"])] = m
	}
	for _, id := range []string{"cosyvoice2", "cosyvoice3", "qwen3"} {
		if ids[id] == nil {
			t.Errorf("engine %s missing from %v", id, en["engines"])
		}
	}
	if ids["qwen3"] != nil && ids["qwen3"]["installable"] != false {
		t.Errorf("qwen3 installable = %v", ids["qwen3"]["installable"])
	}

	// The engine follows settings tts.engine (when MLX is supported and no
	// ALMA_TTS_ENGINE override pins it).
	ctPatchSettingsReset(t, c, map[string]any{"tts": map[string]any{"engine": "cosyvoice3"}}, map[string]any{"tts": map[string]any{"engine": nil}})
	en2 := c.get("/api/tts/speech/engines").Want(200).Obj()
	switch {
	case en2["supported"] == false:
		if en2["engine"] != "sherpa" {
			t.Errorf("unsupported platform engine = %v, want sherpa", en2["engine"])
		}
	case en2["override"] == nil:
		if en2["engine"] != "cosyvoice3" {
			t.Errorf("engine with tts.engine=cosyvoice3 = %v", en2["engine"])
		}
		c.put("/api/settings", map[string]any{"tts": map[string]any{"engine": "ct-bogus"}}).Want(200)
		if e := c.get("/api/tts/speech/engines").Want(200).Obj()["engine"]; e != "cosyvoice2" {
			t.Errorf("engine with an invalid setting = %v, want the default cosyvoice2", e)
		}
	}

	// route: POST /api/tts/speech/engines/:id/install
	for _, id := range []string{"ct-nope", "qwen3", "sherpa"} {
		r := c.post("/api/tts/speech/engines/"+id+"/install", map[string]any{}).Want(400)
		if got := str(r.Obj()["error"]); got != "unknown engine" {
			t.Errorf("install %s error = %q", id, got)
		}
	}
	// (installing a real engine downloads gigabytes — not called.)

	// route: POST /api/tts/speech/engines/:id/cancel
	for _, id := range []string{"cosyvoice2", "ct-nope"} {
		assertShape(t, "cancel", c.post("/api/tts/speech/engines/"+id+"/cancel", map[string]any{}).Want(200).Obj(), obj{"ok": true})
	}

	// route: POST /api/tts/speech/engines/:id/remove
	for _, id := range []string{"ct-nope", "qwen3"} {
		r := c.post("/api/tts/speech/engines/"+id+"/remove", map[string]any{}).Want(400)
		if got := str(r.Obj()["error"]); got != "unknown engine" {
			t.Errorf("remove %s error = %q", id, got)
		}
	}
	if !(ids["cosyvoice2"] != nil && ids["cosyvoice2"]["installed"] == true) {
		// Removing an engine that is not installed is a no-op.
		assertShape(t, "remove", c.post("/api/tts/speech/engines/cosyvoice2/remove", map[string]any{}).Want(200).Obj(), obj{"ok": true})
		if e := c.get("/api/tts/speech/engines").Want(200).Obj(); dig(e, "engines", 0, "installed") == true && dig(e, "engines", 0, "id") == "cosyvoice2" {
			t.Errorf("cosyvoice2 installed after remove")
		}
	}
}

func TestTtsSpeechReferenceVoice(t *testing.T) {
	c := newClient(t)

	// route: POST /api/tts/speech/reference-voice
	for _, body := range []map[string]any{{}, {"name": "a.wav"}, {"data": "AAAA"}, {"name": 1, "data": "AAAA"}} {
		r := c.post("/api/tts/speech/reference-voice", body).Want(400)
		if got := str(r.Obj()["error"]); got != "name and data (base64) are required" {
			t.Errorf("reference-voice %v error = %q", body, got)
		}
	}
	r := c.post("/api/tts/speech/reference-voice", map[string]any{"name": "clip.exe", "data": "AAAA"}).Want(400)
	if got := str(r.Obj()["error"]); got != "unsupported audio type: .exe (use wav, mp3, flac, ogg)" {
		t.Errorf("bad extension error = %q", got)
	}
	r = c.post("/api/tts/speech/reference-voice", map[string]any{"name": "clip", "data": "AAAA"}).Want(400)
	if got := str(r.Obj()["error"]); got != "unsupported audio type: .? (use wav, mp3, flac, ogg)" {
		t.Errorf("no extension error = %q", got)
	}
	r = c.post("/api/tts/speech/reference-voice", map[string]any{"name": "clip.wav", "data": ""}).Want(400)
	if got := str(r.Obj()["error"]); got != "the audio file is empty" {
		t.Errorf("empty data error = %q", got)
	}

	data := []byte("RIFF ct reference " + uniq("voice"))
	p1 := str(c.post("/api/tts/speech/reference-voice", map[string]any{"name": "My Clip.WAV", "data": base64.StdEncoding.EncodeToString(data)}).Want(200).Obj()["path"])
	t.Cleanup(func() { os.Remove(p1) })
	if !regexp.MustCompile(`/\.config/astra-app/tts/voices/custom-[0-9a-f]{12}\.wav$`).MatchString(p1) {
		t.Errorf("reference path %q", p1)
	}
	if got, err := os.ReadFile(p1); err != nil || string(got) != string(data) {
		t.Errorf("stored clip = %q, %v", got, err)
	}
	// Same bytes: same file.
	if p := str(c.post("/api/tts/speech/reference-voice", map[string]any{"name": "x.wav", "data": base64.StdEncoding.EncodeToString(data)}).Want(200).Obj()["path"]); p != p1 {
		t.Errorf("same clip stored at %q, then %q", p1, p)
	}
	// A new clip replaces the previous custom one.
	p2 := str(c.post("/api/tts/speech/reference-voice", map[string]any{"name": "b.mp3", "data": base64.StdEncoding.EncodeToString(append(data, '2'))}).Want(200).Obj()["path"])
	t.Cleanup(func() { os.Remove(p2) })
	if filepath.Dir(p2) != filepath.Dir(p1) || !strings.HasSuffix(p2, ".mp3") {
		t.Errorf("second clip path %q", p2)
	}
	if _, err := os.Stat(p1); !os.IsNotExist(err) {
		t.Errorf("previous custom clip still present: %v", err)
	}
}

func TestTtsSpeechEventsStream(t *testing.T) {
	// route: GET /api/tts/speech/events
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", ctBase+"/api/tts/speech/events", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("events: %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("Cache-Control = %q", cc)
	}
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	if err != nil || line != "retry: 3000\n" {
		t.Errorf("first line %q, %v; want retry: 3000", line, err)
	}
}

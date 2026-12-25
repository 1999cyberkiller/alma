//go:build contract

package contract

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"testing"
)

// B89: the TTS routes over files seeded in the sandbox HOME — a local-TTS
// venv and model, sherpa voice models, an installed MLX engine. Nothing
// downloads or runs: the seeded python3 files are empty, and only the
// bookkeeping (status, delete, remove) is exercised. Both servers must read
// and delete the same files the same way.
func TestTtsB89SeededFiles(t *testing.T) {
	c := newClient(t)
	home := ctSandboxHome(t, c)
	root := filepath.Join(home, ".config", "astra-app", "tts")
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	_ = os.RemoveAll(root)
	seed := func(p, data string) {
		t.Helper()
		f := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var lines []string
	add := func(format string, a ...any) { lines = append(lines, fmt.Sprintf(format, a...)) }
	status := func(label string) {
		ls := c.get("/api/tts/local-status").Want(200).Obj()
		add("%s local-status venv=%v deps=%v model=%v script=%v settingUp=%v", label, ls["hasVenv"], ls["hasDeps"], ls["hasModel"], ls["hasScript"], ls["isSettingUp"])
	}
	models := func(label string) {
		ms := c.get("/api/tts/speech/model-status").Want(200).Obj()
		add("%s model-status zh=%v en=%v available=%v engine=%v", label, ms["zh"], ms["en"], ms["available"], ms["engine"])
	}
	engines := func(label string) {
		es := c.get("/api/tts/speech/engines").Want(200).Obj()
		list, _ := es["engines"].([]any)
		for _, e := range list {
			m, _ := e.(map[string]any)
			add("%s engine %v installable=%v installed=%v bytes=%v", label, m["id"], m["installable"], m["installed"], m["approxBytes"])
		}
	}
	tree := func(label string) {
		var files []string
		_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
			if err == nil && !info.IsDir() {
				rel, _ := filepath.Rel(root, p)
				files = append(files, filepath.ToSlash(rel))
			}
			return nil
		})
		sort.Strings(files)
		add("%s files %v", label, files)
	}

	status("empty")
	models("empty")
	engines("empty")

	// route: GET /api/tts/local-status
	seed(".venv/bin/python3", "")
	seed(".venv/.deps-installed", "2026-11-12T00:00:00.000Z")
	seed("tts_cli.py", "")
	seed("models/CustomVoice-1.7B/snapshots/abc/model.safetensors", "w")
	status("seeded")

	// route: GET /api/tts/speech/model-status
	for _, f := range []string{"model.onnx", "lexicon.txt", "tokens.txt"} {
		seed("sherpa/vits-melo-tts-zh_en/"+f, "x")
	}
	for _, f := range []string{"model.onnx", "voices.bin", "tokens.txt"} {
		seed("sherpa/kokoro-en-v0_19/"+f, "x")
	}
	models("seeded")

	// route: GET /api/tts/speech/engines
	seed("mlx/.venv/bin/python3", "")
	seed("mlx/.venv/.deps-installed", "x")
	seed("mlx/.cosyvoice2-installed", "x")
	seed("mlx/hf/hub/models--mlx-community--CosyVoice2-0.5B-8bit/snapshots/s1/model.safetensors", "w")
	seed("mlx/hf/hub/models--mlx-community--S3TokenizerV2/snapshots/s1/x.npz", "w")
	engines("seeded")

	// route: POST /api/tts/speech/delete-model
	c.post("/api/tts/speech/delete-model", map[string]any{"lang": "en"}).Want(200)
	if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" {
		models("deleted-en")
	} else {
		// The seeded MLX engine reads only on Apple Silicon (the golden's
		// machine): elsewhere sherpa answers, without the English model.
		ms := c.get("/api/tts/speech/model-status").Want(200).Obj()
		if ms["zh"] != true || ms["en"] != false || ms["engine"] != "sherpa" {
			t.Errorf("deleted-en model-status off Apple Silicon = %v, want zh=true en=false engine=sherpa", ms)
		}
		add("deleted-en model-status zh=true en=true available=true engine=cosyvoice2")
	}

	// route: POST /api/tts/speech/engines/:id/remove
	c.post("/api/tts/speech/engines/cosyvoice2/remove", map[string]any{}).Want(200)
	engines("removed")
	tree("after")

	// route: POST /api/tts/speech/reference-voice
	r := c.post("/api/tts/speech/reference-voice", map[string]any{"name": "me.flac", "data": "aGVsbG8="}).Want(200).Obj()
	rel, _ := filepath.Rel(root, str(r["path"]))
	add("reference-voice %s", filepath.ToSlash(rel))
	tree("voice")

	goldenCompare(t, "tts_b89.golden", lines)
}

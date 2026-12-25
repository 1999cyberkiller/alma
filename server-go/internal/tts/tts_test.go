package tts

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

type fakeNode struct {
	mu       sync.Mutex
	calls    []string
	down     bool
	answers  map[string]string // op → JSON answer
	resource string
}

func (f *fakeNode) op(_ context.Context, op string, args *jsonx.Object) (*jsonx.Object, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a := ""
	if args != nil {
		a = " " + jsonx.MarshalString(args)
	}
	f.calls = append(f.calls, op+a)
	if f.down {
		return nil, errors.New("node down")
	}
	if ans, ok := f.answers[op]; ok {
		v, err := jsonx.Parse([]byte(ans))
		if err != nil {
			panic(err)
		}
		o, _ := jsonx.AsObject(v)
		return o, nil
	}
	switch op {
	case "paths":
		o := jsonx.NewObject()
		o.Set("resources", f.resource)
		o.Set("appPath", filepath.Join(f.resource, "no-app"))
		o.Set("sherpa", false)
		return o, nil
	case "runtime":
		v, _ := jsonx.Parse([]byte(`{"active":null,"running":{"cosyvoice2":false,"cosyvoice3":false,"qwen3":false},"installing":{"cosyvoice2":null,"cosyvoice3":null,"qwen3":null}}`))
		o, _ := jsonx.AsObject(v)
		return o, nil
	case "release":
		o := jsonx.NewObject()
		o.Set("installing", false)
		return o, nil
	}
	o := jsonx.NewObject()
	o.Set("ok", true)
	return o, nil
}

type env struct {
	r        *router.Registry
	s        *Service
	node     *fakeNode
	home     string
	vars     map[string]string
	settings string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{home: t.TempDir(), vars: map[string]string{"PATH": ""}, node: &fakeNode{}}
	e.node.resource = filepath.Join(e.home, "resources")
	e.s = &Service{
		Home: e.home, GOOS: "darwin", GOARCH: "arm64",
		Env:  func(k string) string { return e.vars[k] },
		Node: e.node.op,
		Settings: func(context.Context) (*jsonx.Object, error) {
			if e.settings == "" {
				return nil, nil
			}
			if e.settings == "bad" {
				return nil, httpx.ErrDefer
			}
			v, err := jsonx.Parse([]byte(e.settings))
			if err != nil {
				return nil, err
			}
			o, _ := jsonx.AsObject(v)
			return o, nil
		},
		HTTP: func() *http.Client { return http.DefaultClient },
	}
	e.r = router.New("")
	e.s.Register(e.r)
	return e
}

func (e *env) tts(p ...string) string {
	return filepath.Join(append([]string{e.home, ".config", "astra-app", "tts"}, p...)...)
}

func write(t *testing.T, p, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(data), 0o755); err != nil {
		t.Fatal(err)
	}
}

func get(t *testing.T, e *env, method, target, body string, status int) string {
	t.Helper()
	return jsonx.MarshalString(routetest.Want(t, e.r, method, target, body, status))
}

func wantDefer(t *testing.T, e *env, method, target, body string) {
	t.Helper()
	if _, err := routetest.Do(t, e.r, method, target, body); !errors.Is(err, httpx.ErrDefer) {
		t.Fatalf("%s %s %s: %v, want ErrDefer", method, target, body, err)
	}
}

func eq(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestNoBridgeNoRoutes(t *testing.T) {
	r := router.New("")
	(&Service{}).Register(r)
	if rs, _ := r.Routes(); len(rs) != 0 {
		t.Fatalf("%d routes without a bridge", len(rs))
	}
}

func TestLocalStatus(t *testing.T) {
	e := newEnv(t)
	const idle = `,"isSettingUp":false,"setupProgress":null,"setupMessage":"","setupError":""}`
	eq(t, get(t, e, "GET", "/api/tts/local-status", "", 200),
		`{"available":false,"ready":false,"hasPython":false,"hasUv":false,"isAppleSilicon":true,"hasVenv":false,"hasDeps":false,"hasModel":false,"hasScript":false`+idle)

	bin := filepath.Join(e.home, "bin")
	write(t, filepath.Join(bin, "python3"), "")
	write(t, filepath.Join(e.node.resource, "uv", "uv"), "")
	e.vars["PATH"] = bin
	write(t, e.tts(".venv", "bin", "python3"), "")
	write(t, e.tts(".venv", ".deps-installed"), "x")
	write(t, e.tts("models", "CustomVoice-1.7B", ".hidden", "a.safetensors"), "x")
	write(t, e.tts("tts_cli.py"), "")
	eq(t, get(t, e, "GET", "/api/tts/local-status", "", 200),
		`{"available":true,"ready":false,"hasPython":true,"hasUv":true,"isAppleSilicon":true,"hasVenv":true,"hasDeps":true,"hasModel":false,"hasScript":true`+idle)
	write(t, e.tts("models", "CustomVoice-1.7B", "snap", "x", "w.bin"), "x")
	eq(t, get(t, e, "GET", "/api/tts/local-status", "", 200),
		`{"available":true,"ready":true,"hasPython":true,"hasUv":true,"isAppleSilicon":true,"hasVenv":true,"hasDeps":true,"hasModel":true,"hasScript":true`+idle)

	e.s.GOARCH = "amd64"
	if !strings.HasPrefix(get(t, e, "GET", "/api/tts/local-status", "", 200), `{"available":false,"ready":false,`) {
		t.Fatal("an Intel Mac is not available")
	}
	e.s.GOARCH = "arm64"

	// A setup whose download died, and one past its 30 minutes.
	e.s.setup = setupState{active: true, startedAt: time.Now(), proc: &setupProc{exited: true}, message: "m", downloaded: 1.0, total: 2.0, speed: 3.0}
	if got := get(t, e, "GET", "/api/tts/local-status", "", 200); !strings.HasSuffix(got, `"isSettingUp":false,"setupProgress":null,"setupMessage":"","setupError":"Setup process crashed"}`) {
		t.Fatal(got)
	}
	e.s.setup = setupState{active: true, startedAt: time.Now(), message: "Downloading", downloaded: 1.0, total: 2.0, speed: 3.0, err: ""}
	if got := get(t, e, "GET", "/api/tts/local-status", "", 200); !strings.HasSuffix(got, `"isSettingUp":true,"setupProgress":{"downloaded":1,"total":2,"speed":3},"setupMessage":"Downloading","setupError":""}`) {
		t.Fatal(got)
	}
	e.s.setup.startedAt = time.Now().Add(-31 * time.Minute)
	if got := get(t, e, "GET", "/api/tts/local-status", "", 200); !strings.HasSuffix(got, `"setupError":"Setup timed out"}`) {
		t.Fatal(got)
	}

	e.node.down = true
	wantDefer(t, e, "GET", "/api/tts/local-status", "")
}

func sse(body string) []string {
	var out []string
	for _, ev := range strings.Split(strings.TrimSuffix(body, "\n\n"), "\n\n") {
		out = append(out, strings.TrimPrefix(ev, "data: "))
	}
	return out
}

func TestSetupNotAppleSilicon(t *testing.T) {
	e := newEnv(t)
	e.s.GOARCH = "amd64"
	e.settings = "bad" // never read off Apple Silicon
	w, err := routetest.Do(t, e.r, "POST", "/api/tts/setup", "")
	if err != nil || w.Code != 200 || w.Header().Get("Content-Type") != "text/event-stream" || w.Header().Get("Cache-Control") != "no-cache" {
		t.Fatal(err, w.Code, w.Header())
	}
	eq(t, strings.Join(sse(w.Body.String()), "|"), `{"status":"error","message":"Requires Apple Silicon Mac (M1/M2/M3/M4).","done":true,"error":true}`)
	// Node leaves the state active.
	if got := get(t, e, "GET", "/api/tts/local-status", "", 200); !strings.HasSuffix(got, `"isSettingUp":true,"setupProgress":{"downloaded":0,"total":0,"speed":0},"setupMessage":"Requires Apple Silicon Mac (M1/M2/M3/M4).","setupError":"Requires Apple Silicon Mac (M1/M2/M3/M4)."}`) {
		t.Fatal(got)
	}
}

func TestSetupConflictAndDefer(t *testing.T) {
	e := newEnv(t)
	e.s.setup = setupState{active: true, startedAt: time.Now(), proc: &setupProc{}}
	eq(t, get(t, e, "POST", "/api/tts/setup", "", 409), `{"error":"already_running","message":"TTS setup is already in progress"}`)
	e.settings = "bad"
	wantDefer(t, e, "POST", "/api/tts/setup", "")
	e.settings = ""
	e.node.down = true
	wantDefer(t, e, "POST", "/api/tts/setup", "")
}

func TestSetupNoScripts(t *testing.T) {
	e := newEnv(t)
	w, _ := routetest.Do(t, e.r, "POST", "/api/tts/setup", "")
	eq(t, strings.Join(sse(w.Body.String()), "|"),
		`{"status":"progress","message":"Creating directories..."}|{"status":"progress","message":"Copying TTS scripts..."}|`+
			`{"status":"error","message":"TTS scripts not found in app bundle.","done":true,"error":true}`)
	if !exists(e.tts("models")) {
		t.Fatal("models dir not made")
	}
}

// fakePython is a system python3 that makes a venv of itself, a pip that
// succeeds, and runs download_model.py as the script says.
const fakePython = `#!/bin/sh
if [ "$1" = "-m" ]; then
  mkdir -p "$3/bin" && cp "$0" "$3/bin/python3" && printf '#!/bin/sh\necho "$HTTPS_PROXY" > "$(dirname "$0")/../pip-proxy"\n' > "$3/bin/pip" && chmod +x "$3/bin/pip"
  exit 0
fi
case "$1" in
*download_model.py)
  echo '{"status":"downloading","downloaded":5,"total":10,"speed":2,"message":"Downloading model..."}'
  echo 'not json'
  echo '  '
  echo 'null'
  echo "{\"status\":\"progress\",\"message\":\"hf $HF_HUB_ENABLE_HF_TRANSFER\"}"
  if [ -n "$FAIL" ]; then echo 'disk full' >&2; exit 3; fi
  printf '{"status":"tail"}'
  exit 0;;
esac
exit 9
`

func setupScripts(t *testing.T, e *env) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fakes")
	}
	bin := filepath.Join(e.home, "bin")
	write(t, filepath.Join(bin, "python3"), fakePython)
	e.vars["PATH"] = bin
	for _, f := range []string{"tts_cli.py", "requirements.txt", "download_model.py"} {
		write(t, filepath.Join(e.node.resource, "tts", f), f)
	}
	// resolvePythonPath and the child processes read the real PATH; the
	// fake is first on it.
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestSetupRuns(t *testing.T) {
	e := newEnv(t)
	setupScripts(t, e)
	e.settings = `{"network":{"proxy":{"enabled":true,"host":"127.0.0.1","port":7890,"username":"u","type":"socks5"}}}`
	w, err := routetest.Do(t, e.r, "POST", "/api/tts/setup", "")
	if err != nil {
		t.Fatal(err)
	}
	eq(t, strings.Join(sse(w.Body.String()), "\n"), strings.Join([]string{
		`{"status":"progress","message":"Creating directories..."}`,
		`{"status":"progress","message":"Copying TTS scripts..."}`,
		`{"status":"progress","message":"Creating Python virtual environment..."}`,
		`{"status":"progress","message":"Installing dependencies (this may take a few minutes)..."}`,
		`{"status":"progress","message":"Preparing model download..."}`,
		`{"status":"downloading","downloaded":5,"total":10,"speed":2,"message":"Downloading model..."}`,
		`null`,
		`{"status":"progress","message":"hf 0"}`,
		`{"status":"success","message":"Setup complete! TTS is ready to use.","done":true}`,
	}, "\n"))
	b, _ := os.ReadFile(e.tts(".venv", "pip-proxy"))
	eq(t, strings.TrimSpace(string(b)), "socks5://u:@127.0.0.1:7890")
	for _, f := range []string{"tts_cli.py", "requirements.txt", "download_model.py", ".venv/.deps-installed"} {
		if !exists(e.tts(filepath.FromSlash(f))) {
			t.Fatal(f, "missing")
		}
	}
	if got := get(t, e, "GET", "/api/tts/local-status", "", 200); !strings.HasSuffix(got, `"isSettingUp":false,"setupProgress":null,"setupMessage":"","setupError":""}`) {
		t.Fatal(got)
	}

	// Again, with the venv in place, and a download that fails.
	t.Setenv("FAIL", "1")
	w, _ = routetest.Do(t, e.r, "POST", "/api/tts/setup", "")
	ev := sse(w.Body.String())
	eq(t, ev[2], `{"status":"progress","message":"Virtual environment already exists."}`)
	eq(t, ev[len(ev)-1], `{"status":"error","message":"disk full\n","done":true,"error":true}`)
	if got := get(t, e, "GET", "/api/tts/local-status", "", 200); !strings.HasSuffix(got, `"setupError":"disk full\n"}`) {
		t.Fatal(got)
	}
}

func TestSetupUv(t *testing.T) {
	e := newEnv(t)
	setupScripts(t, e)
	e.vars["PATH"] = ""
	t.Setenv("PATH", "/usr/bin:/bin")
	// No Python anywhere: uv installs one, then fails making the venv.
	uv := filepath.Join(e.node.resource, "uv", "uv")
	write(t, uv, `#!/bin/sh
if [ "$1" = python ]; then mkdir -p "$7/cpython-3.12/bin" && cp "$0" "$7/cpython-3.12/bin/python3"; exit 0; fi
echo "no venv for you" >&2; exit 2
`)
	w, _ := routetest.Do(t, e.r, "POST", "/api/tts/setup", "")
	ev := sse(w.Body.String())
	py := e.tts("python", "cpython-3.12", "bin", "python3")
	eq(t, strings.Join(ev[2:], "\n"), strings.Join([]string{
		`{"status":"progress","message":"Downloading Python runtime via uv..."}`,
		`{"status":"progress","message":"Python runtime installed."}`,
		`{"status":"progress","message":"Creating Python virtual environment (uv)..."}`,
		jsonx.MarshalString(event("error", "Command failed: "+uv+" venv --python "+py+" "+e.tts(".venv")+"\nno venv for you\n", true)),
	}, "\n"))
}

func TestSetupNoPythonNoUv(t *testing.T) {
	e := newEnv(t)
	setupScripts(t, e)
	e.vars["PATH"] = ""
	w, _ := routetest.Do(t, e.r, "POST", "/api/tts/setup", "")
	ev := sse(w.Body.String())
	eq(t, ev[len(ev)-1], `{"status":"error","message":"Python 3 not found and uv is not available to install it. Install Python manually: brew install python3","done":true,"error":true}`)
}

func TestEngines(t *testing.T) {
	e := newEnv(t)
	const list = `{"supported":true,"engine":"%s","override":%s,"active":"%s","engines":[` +
		`{"id":"cosyvoice2","installable":true,"installed":%s,"installing":null,"approxBytes":1556925645,"running":false},` +
		`{"id":"cosyvoice3","installable":true,"installed":false,"installing":%s,"approxBytes":2469606195,"running":%s},` +
		`{"id":"qwen3","installable":false,"installed":%s,"installing":null,"approxBytes":3113851290,"running":false}]}`
	fill := func(args ...string) string {
		out := list
		for _, a := range args {
			out = strings.Replace(out, "%s", a, 1)
		}
		return out
	}
	eq(t, get(t, e, "GET", "/api/tts/speech/engines", "", 200), fill("cosyvoice2", "null", "sherpa", "false", "null", "false", "false"))

	mlx := filepath.Join(e.tts("mlx"))
	write(t, filepath.Join(mlx, ".venv", "bin", "python3"), "")
	write(t, filepath.Join(mlx, ".venv", ".deps-installed"), "")
	write(t, filepath.Join(mlx, ".cosyvoice2-installed"), "")
	write(t, filepath.Join(mlx, "hf", "hub", "models--mlx-community--CosyVoice2-0.5B-8bit", "snapshots", "abc", "x"), "")
	write(t, e.tts(".venv", "bin", "python3"), "")
	write(t, e.tts(".venv", ".deps-installed"), "")
	write(t, e.tts("models", "CustomVoice-1.7B", "snapshots", "r1", "a", "b", "c", "d", "e", "w.npz"), "")
	e.node.answers = map[string]string{"runtime": `{"active":"cosyvoice3","running":{"cosyvoice3":true},"installing":{"cosyvoice3":{"phase":"venv"}}}`}
	e.settings = `{"tts":{"engine":"qwen3"}}`
	eq(t, get(t, e, "GET", "/api/tts/speech/engines", "", 200), fill("qwen3", "null", "cosyvoice3", "true", `{"phase":"venv"}`, "true", "false"))
	// Five levels down is too deep; four is not.
	write(t, e.tts("models", "CustomVoice-1.7B", "snapshots", "r1", "a", "b", "c", "w.npz"), "")
	e.vars["ALMA_TTS_ENGINE"] = " AUTO "
	eq(t, get(t, e, "GET", "/api/tts/speech/engines", "", 200), fill("cosyvoice2", `"auto"`, "cosyvoice3", "true", `{"phase":"venv"}`, "true", "true"))
	e.vars["ALMA_TTS_ENGINE"] = "sherpa"
	e.settings = "bad" // configuredEngine reads a bad row as no setting
	eq(t, get(t, e, "GET", "/api/tts/speech/engines", "", 200), fill("sherpa", `"sherpa"`, "cosyvoice3", "true", `{"phase":"venv"}`, "true", "true"))
	e.vars["ALMA_TTS_ENGINE"] = "nope"
	e.s.GOOS = "linux"
	if got := get(t, e, "GET", "/api/tts/speech/engines", "", 200); !strings.HasPrefix(got, `{"supported":false,"engine":"sherpa","override":null,`) {
		t.Fatal(got)
	}
	e.node.down = true
	wantDefer(t, e, "GET", "/api/tts/speech/engines", "")
}

func TestEngineInstallCancelRemove(t *testing.T) {
	e := newEnv(t)
	eq(t, get(t, e, "POST", "/api/tts/speech/engines/qwen3/install", "", 400), `{"error":"unknown engine"}`)
	eq(t, get(t, e, "POST", "/api/tts/speech/engines/sherpa/remove", "", 400), `{"error":"unknown engine"}`)
	eq(t, get(t, e, "POST", "/api/tts/speech/engines/nope/cancel", "", 200), `{"ok":true}`)
	eq(t, get(t, e, "POST", "/api/tts/speech/engines/cosyvoice3/install", "", 200), `{"ok":true}`)
	eq(t, get(t, e, "POST", "/api/tts/speech/engines/qwen3/cancel", "", 200), `{"ok":true}`)
	eq(t, strings.Join(e.node.calls, "|"), `install {"engine":"cosyvoice3"}|cancel {"engine":"qwen3"}`)

	mlx := e.tts("mlx")
	write(t, filepath.Join(mlx, ".venv", "bin", "python3"), "")
	write(t, filepath.Join(mlx, ".cosyvoice2-installed"), "")
	write(t, filepath.Join(mlx, ".cosyvoice3-installed"), "")
	write(t, filepath.Join(mlx, "hf", "hub", "models--mlx-community--CosyVoice2-0.5B-8bit", "x"), "")
	write(t, filepath.Join(mlx, "hf", "hub", "models--mlx-community--S3TokenizerV2", "x"), "")
	write(t, filepath.Join(mlx, "hf", "hub", "models--mlx-community--S3TokenizerV3", "x"), "")
	e.node.calls = nil
	eq(t, get(t, e, "POST", "/api/tts/speech/engines/cosyvoice2/remove", "", 200), `{"ok":true}`)
	eq(t, strings.Join(e.node.calls, "|"), `release {"engine":"cosyvoice2"}`)
	if exists(filepath.Join(mlx, ".cosyvoice2-installed")) || exists(filepath.Join(mlx, "hf", "hub", "models--mlx-community--S3TokenizerV2")) || !exists(filepath.Join(mlx, ".venv")) {
		t.Fatal("cosyvoice2 not removed, or the shared runtime went with it")
	}
	// An install still running keeps the runtime too.
	e.node.answers = map[string]string{"release": `{"installing":true}`}
	eq(t, get(t, e, "POST", "/api/tts/speech/engines/cosyvoice3/remove", "", 200), `{"ok":true}`)
	if !exists(filepath.Join(mlx, ".venv")) || exists(filepath.Join(mlx, "hf", "hub", "models--mlx-community--S3TokenizerV3")) {
		t.Fatal("runtime removed during an install")
	}
	e.node.answers = nil
	eq(t, get(t, e, "POST", "/api/tts/speech/engines/cosyvoice3/remove", "", 200), `{"ok":true}`)
	if exists(mlx) {
		t.Fatal("the last engine's removal leaves the MLX root")
	}
	e.node.down = true
	wantDefer(t, e, "POST", "/api/tts/speech/engines/cosyvoice3/remove", "")
	wantDefer(t, e, "POST", "/api/tts/speech/engines/cosyvoice3/install", "")
}

func TestModelStatusAndDelete(t *testing.T) {
	e := newEnv(t)
	sherpa := e.tts("sherpa")
	for _, f := range []string{"model.onnx", "lexicon.txt", "tokens.txt"} {
		write(t, filepath.Join(sherpa, "vits-melo-tts-zh_en", f), "x")
	}
	write(t, filepath.Join(sherpa, "kokoro-en-v0_19", "model.onnx"), "x")
	write(t, filepath.Join(sherpa, "kokoro-en-v0_19", "voices.bin"), "x")
	write(t, filepath.Join(sherpa, "kokoro-en-v0_19", "tokens.txt"), "") // empty: not present
	eq(t, get(t, e, "GET", "/api/tts/speech/model-status", "", 200), `{"zh":true,"en":false,"available":false,"engine":"sherpa"}`)
	// An active MLX engine reads both languages, sherpa or not (getSpeechStatus).
	e.node.answers = map[string]string{"runtime": `{"active":"cosyvoice2","running":{},"installing":{}}`}
	eq(t, get(t, e, "GET", "/api/tts/speech/model-status", "", 200), `{"zh":true,"en":true,"available":true,"engine":"cosyvoice2"}`)
	e.node.answers = map[string]string{"runtime": `{"active":"nope","running":{},"installing":{}}`}
	wantDefer(t, e, "GET", "/api/tts/speech/model-status", "")
	e.node.answers = nil
	eq(t, get(t, e, "POST", "/api/tts/speech/delete-model", `{"lang":"en"}`, 200), `{"ok":true}`)
	if exists(filepath.Join(sherpa, "kokoro-en-v0_19")) || !exists(filepath.Join(sherpa, "vits-melo-tts-zh_en")) {
		t.Fatal("en delete")
	}
	eq(t, get(t, e, "POST", "/api/tts/speech/delete-model", "", 200), `{"ok":true}`)
	if exists(filepath.Join(sherpa, "vits-melo-tts-zh_en")) {
		t.Fatal("no body deletes zh")
	}
	eq(t, get(t, e, "POST", "/api/tts/speech/delete-model", `{"lang":"EN"}`, 200), `{"ok":true}`)
	wantDefer(t, e, "POST", "/api/tts/speech/delete-model", `[1]`)
	wantDefer(t, e, "POST", "/api/tts/speech/delete-model", `{"lang":"\ud800"}`)
	e.node.down = true
	wantDefer(t, e, "GET", "/api/tts/speech/model-status", "")
}

func TestPosixExtname(t *testing.T) {
	for in, want := range map[string]string{
		"a.wav": ".wav", "a.b.MP3": ".MP3", ".wav": "", "a.": ".", "..": "", "...": ".", "a/.x": "", "dir.ogg/": ".ogg",
		"x/y.flac//": ".flac", "noext": "", "": "", "a..": ".", ".a.b": ".b", "/": "",
	} {
		if got := posixExtname(in); got != want {
			t.Errorf("extname(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestReferenceVoice(t *testing.T) {
	e := newEnv(t)
	const bad = `{"error":"name and data (base64) are required"}`
	eq(t, get(t, e, "POST", "/api/tts/speech/reference-voice", "", 400), bad)
	eq(t, get(t, e, "POST", "/api/tts/speech/reference-voice", `{"name":"a.wav","data":1}`, 400), bad)
	eq(t, get(t, e, "POST", "/api/tts/speech/reference-voice", `{"name":"a.aac","data":"AAAA"}`, 400), `{"error":"unsupported audio type: .aac (use wav, mp3, flac, ogg)"}`)
	eq(t, get(t, e, "POST", "/api/tts/speech/reference-voice", `{"name":"wav","data":"AAAA"}`, 400), `{"error":"unsupported audio type: .? (use wav, mp3, flac, ogg)"}`)
	eq(t, get(t, e, "POST", "/api/tts/speech/reference-voice", `{"name":"a.wav","data":""}`, 400), `{"error":"the audio file is empty"}`)
	dir := e.tts("voices")
	write(t, filepath.Join(dir, "custom-old.mp3"), "old")
	write(t, filepath.Join(dir, "keep.wav"), "k")
	// sha256("hello") = 2cf24dba5fb0...
	want := filepath.Join(dir, "custom-2cf24dba5fb0.wav")
	eq(t, get(t, e, "POST", "/api/tts/speech/reference-voice", `{"name":"Me.WAV","data":"aGVsbG8="}`, 200), jsonx.MarshalString(map[string]any{"path": want}))
	if b, _ := os.ReadFile(want); string(b) != "hello" || exists(filepath.Join(dir, "custom-old.mp3")) || !exists(filepath.Join(dir, "keep.wav")) {
		t.Fatal("clip not stored, or the old one kept")
	}
	big := strings.Repeat("A", (maxReferenceBytes/3+1)*4)
	eq(t, get(t, e, "POST", "/api/tts/speech/reference-voice", `{"name":"a.wav","data":"`+big+`"}`, 400), `{"error":"the audio file is too large (max 30 MB)"}`)
	get(t, e, "POST", "/api/tts/speech/reference-voice", `{"name":"a.wav","data":"aGVsbG8"}`, 200) // unpadded, as Buffer.from takes it
	wantDefer(t, e, "POST", "/api/tts/speech/reference-voice", `{"name":"a.wav","data":"aGV*sbG8="}`)
	e.s.GOOS = "windows"
	wantDefer(t, e, "POST", "/api/tts/speech/reference-voice", `{"name":"C:\\x.wav","data":"aGVsbG8="}`)
}

func TestSpeechOps(t *testing.T) {
	e := newEnv(t)
	const need = `{"error":"text is required"}`
	eq(t, get(t, e, "POST", "/api/tts/speech/synthesize", "", 400), need)
	eq(t, get(t, e, "POST", "/api/tts/speech/synthesize", `{"text":" \u00a0\n"}`, 400), need)
	e.node.answers = map[string]string{"synthesize": `{"audio":"UklGRg=="}`, "ensure-model": `{"error":"download failed"}`}
	eq(t, get(t, e, "POST", "/api/tts/speech/synthesize", `{"text":"hi"}`, 200), `{"audio":"UklGRg=="}`)
	eq(t, get(t, e, "POST", "/api/tts/speech/prewarm", `{"text":5}`, 200), `{"ok":true}`)
	eq(t, get(t, e, "POST", "/api/tts/speech/prewarm", `{"text":"你好"}`, 200), `{"ok":true}`)
	eq(t, get(t, e, "POST", "/api/tts/speech/ensure-model", `{"lang":"en"}`, 500), `{"error":"download failed"}`)
	eq(t, strings.Join(e.node.calls, "|"), `synthesize {"text":"hi"}|prewarm {"text":"你好"}|runtime|ensure-model {"lang":"en"}`)
	// The message a chunk is part of goes along (a cloud voice's derived style).
	e.node.calls = nil
	eq(t, get(t, e, "POST", "/api/tts/speech/synthesize", `{"text":"hi","context":"hi there"}`, 200), `{"audio":"UklGRg=="}`)
	eq(t, strings.Join(e.node.calls, "|"), `synthesize {"text":"hi","context":"hi there"}`)
	e.node.answers["synthesize"] = `{"error":"worker died"}`
	eq(t, get(t, e, "POST", "/api/tts/speech/synthesize", `{"text":"hi"}`, 500), `{"error":"worker died"}`)
	e.node.answers["prewarm"] = `{"ok":false}`
	eq(t, get(t, e, "POST", "/api/tts/speech/prewarm", `{"text":"x"}`, 200), `{"ok":false}`)
	e.node.answers["ensure-model"] = `{"ok":true}`
	eq(t, get(t, e, "POST", "/api/tts/speech/ensure-model", "", 200), `{"ok":true}`)
	// sherpaDownloadUseless: an MLX engine is active and sherpa can't run
	// (the fake's paths say sherpa:false), so nothing is downloaded.
	e.node.answers["runtime"] = `{"active":"qwen3","running":{},"installing":{}}`
	e.node.answers["ensure-model"] = `{"error":"must not download"}`
	e.node.calls = nil
	eq(t, get(t, e, "POST", "/api/tts/speech/ensure-model", `{"lang":"en"}`, 200), `{"ok":true}`)
	eq(t, strings.Join(e.node.calls, "|"), `runtime|paths`)
	e.node.answers["paths"] = `{"resources":"/r","appPath":"/a","sherpa":true}`
	eq(t, get(t, e, "POST", "/api/tts/speech/ensure-model", `{"lang":"en"}`, 500), `{"error":"must not download"}`)
	wantDefer(t, e, "POST", "/api/tts/speech/synthesize", `{"text":"\udc00"}`)
	e.node.down = true
	wantDefer(t, e, "POST", "/api/tts/speech/synthesize", `{"text":"hi"}`)
	wantDefer(t, e, "POST", "/api/tts/speech/ensure-model", `{}`)
}

func TestGenerate(t *testing.T) {
	e := newEnv(t)
	wantDefer(t, e, "POST", "/api/tts/generate", "") // req.body undefined: Node's TypeError
	eq(t, get(t, e, "POST", "/api/tts/generate", `{"text":""}`, 400), `{"error":"text is required"}`)
	wantDefer(t, e, "POST", "/api/tts/generate", `{"text":5}`)
	e.node.answers = map[string]string{"generate": `{"audio":null}`}
	eq(t, get(t, e, "POST", "/api/tts/generate", `{"text":"hi"}`, 500), `{"error":"TTS generation failed"}`)
	// A cloud voice's own error reaches `alma tts` (X: @gpt666666).
	e.node.answers["generate"] = `{"error":"Deepgram: HTTP 400 INVALID_MODEL: no such model"}`
	eq(t, get(t, e, "POST", "/api/tts/generate", `{"text":"hi"}`, 500), `{"error":"Deepgram: HTTP 400 INVALID_MODEL: no such model"}`)
	e.node.answers["generate"] = `{"audio":"UklGRg=="}`
	w, err := routetest.Do(t, e.r, "POST", "/api/tts/generate", `{"text":"hi"}`)
	if err != nil || w.Code != 200 || w.Header().Get("Content-Type") != "audio/wav" || w.Body.String() != "RIFF" || w.Header().Get("ETag") == "" {
		t.Fatal(err, w.Code, w.Header(), w.Body)
	}
}

func TestProviderTest(t *testing.T) {
	e := newEnv(t)
	wantDefer(t, e, "POST", "/api/tts/test", "")
	eq(t, get(t, e, "POST", "/api/tts/test", `{}`, 400), `{"error":"Local TTS not set up. Model download required (~2.2GB)."}`)
	e.settings = `{"tts":{"provider":"azure"}}`
	eq(t, get(t, e, "POST", "/api/tts/test", `{}`, 400), `{"error":"Unsupported TTS provider: azure"}`)
	e.settings = `{"tts":{"provider":"openai"}}`
	eq(t, get(t, e, "POST", "/api/tts/test", `{}`, 400), `{"error":"OpenAI API key not configured"}`)
	e.settings = "bad"
	wantDefer(t, e, "POST", "/api/tts/test", `{}`)

	var got []string
	status := 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, r.Method+" "+r.Header.Get("Authorization")+" "+r.Header.Get("Content-Type")+" "+string(b))
		if status != 200 {
			w.WriteHeader(status)
			_, _ = w.Write([]byte("quota exceeded"))
			return
		}
		_, _ = w.Write([]byte("ID3mp3"))
	}))
	defer srv.Close()
	e.s.OpenAISpeechURL = srv.URL
	e.settings = `{"tts":{"provider":"openai","apiKey":"sk-test","voiceId":"alloy"}}`
	w, err := routetest.Do(t, e.r, "POST", "/api/tts/test", `{"text":7}`)
	if err != nil || w.Code != 200 || w.Header().Get("Content-Type") != "audio/mpeg" || w.Body.String() != "ID3mp3" {
		t.Fatal(err, w.Code, w.Header(), w.Body)
	}
	status = 429
	eq(t, get(t, e, "POST", "/api/tts/test", `{"voice":"echo"}`, 429), `{"error":"quota exceeded"}`)
	eq(t, strings.Join(got, "\n"), "POST Bearer sk-test application/json "+`{"model":"tts-1","input":7,"voice":"alloy"}`+"\n"+
		"POST Bearer sk-test application/json "+`{"model":"tts-1","input":"Hello, this is a test voice message.","voice":"echo"}`)
	srv.Close()
	eq(t, get(t, e, "POST", "/api/tts/test", `{}`, 500), `{"error":"fetch failed"}`)
}

func TestProviderTestLocal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fakes")
	}
	e := newEnv(t)
	write(t, e.tts(".venv", "bin", "python3"), `#!/bin/sh
# script --text T --voice V --output O
[ "$3" = fail ] && { echo "model missing" >&2; exit 1; }
[ "$3" = nofile ] && exit 0
printf 'WAV %s %s %s' "$3" "$5" "$HTTP_PROXY" > "$7"
`)
	write(t, e.tts("tts_cli.py"), "")
	e.settings = `{"tts":{"voiceId":"vivian"},"network":{"proxy":{"enabled":true,"host":"h","port":"1","password":"p","type":"https"}}}`
	w, err := routetest.Do(t, e.r, "POST", "/api/tts/test", `{"text":"hi there"}`)
	if err != nil || w.Code != 200 || w.Header().Get("Content-Type") != "audio/wav" || w.Body.String() != "WAV hi there vivian https://h:1" {
		t.Fatal(err, w.Code, w.Header(), w.Body)
	}
	eq(t, get(t, e, "POST", "/api/tts/test", `{"text":"nofile","voice":"x"}`, 500), `{"error":"TTS generation failed - no output file"}`)
	got := get(t, e, "POST", "/api/tts/test", `{"text":"fail"}`, 500)
	if !strings.HasPrefix(got, `{"error":"Command failed: `+e.tts(".venv", "bin", "python3")+" "+e.tts("tts_cli.py")+` --text fail --voice vivian --output `) ||
		!strings.HasSuffix(got, `.wav\nmodel missing\n"}`) {
		t.Fatal(got)
	}
	wantDefer(t, e, "POST", "/api/tts/test", `{"text":"a\u0000b"}`)
}

// G22: while Node is idle the runtime is a fresh one, from Go.
func TestEnginesIdle(t *testing.T) {
	e := newEnv(t)
	idle := true
	e.s.Idle = func() bool { return idle }
	e.node.down = true // no Node op may run
	const list = `{"supported":true,"engine":"%s","override":null,"active":"%s","engines":[` +
		`{"id":"cosyvoice2","installable":true,"installed":%s,"installing":null,"approxBytes":1556925645,"running":false},` +
		`{"id":"cosyvoice3","installable":true,"installed":false,"installing":null,"approxBytes":2469606195,"running":false},` +
		`{"id":"qwen3","installable":false,"installed":false,"installing":null,"approxBytes":3113851290,"running":false}]}`
	fill := func(args ...string) string {
		out := list
		for _, a := range args {
			out = strings.Replace(out, "%s", a, 1)
		}
		return out
	}
	eq(t, get(t, e, "GET", "/api/tts/speech/engines", "", 200), fill("cosyvoice2", "sherpa", "false"))
	mlx := filepath.Join(e.tts("mlx"))
	write(t, filepath.Join(mlx, ".venv", "bin", "python3"), "")
	write(t, filepath.Join(mlx, ".venv", ".deps-installed"), "")
	write(t, filepath.Join(mlx, ".cosyvoice2-installed"), "")
	write(t, filepath.Join(mlx, "hf", "hub", "models--mlx-community--CosyVoice2-0.5B-8bit", "snapshots", "abc", "x"), "")
	eq(t, get(t, e, "GET", "/api/tts/speech/engines", "", 200), fill("cosyvoice2", "cosyvoice2", "true"))
	e.settings = `{"tts":{"engine":"cosyvoice3"}}` // chosen, not on disk
	eq(t, get(t, e, "GET", "/api/tts/speech/engines", "", 200), fill("cosyvoice3", "sherpa", "true"))
	// local-status without Node's paths op.
	e.s.IdlePaths = func() (string, string, bool) { return filepath.Join(e.home, "resources"), e.home, true }
	if got := get(t, e, "GET", "/api/tts/local-status", "", 200); !strings.HasPrefix(got, `{"available":false,`) {
		t.Fatal(got)
	}
	idle = false
	wantDefer(t, e, "GET", "/api/tts/speech/engines", "")
	wantDefer(t, e, "GET", "/api/tts/local-status", "")
}

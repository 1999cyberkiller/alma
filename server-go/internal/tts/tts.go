// Package tts is the Go port of the /api/tts routes in electron/server.ts
// (B89): the older local-TTS (Qwen3) status, setup and test, the provider
// test call, and Read Aloud's engine catalog, model files and reference
// voices (electron/tts/mlx/engines.ts, install.ts, voice.ts;
// electron/tts/sherpa/models.ts; electron/tts-python.ts).
//
// Go owns what is on disk and the processes a request starts and waits on:
// the local-TTS setup (uv, the venv, the model download script, and the
// setup state GET /local-status reports), the local test synthesis
// (tts_cli.py), the OpenAI provider call, the engine catalog and install
// markers, deleting a voice model or an engine, and storing a reference
// clip. The speech runtime itself — the sherpa worker, the MLX engine
// workers and the engine installs — are long-lived children of Node's
// speech runtime, which Node's channel voice replies share, so the routes
// that drive it go through narrow ops (nodebridge.Client.Speech):
// synthesize, generate, prewarm, ensure-model, install, cancel, and the
// runtime state the engine list shows. GET /api/tts/speech/events (G183,
// events.go) relays that runtime's event stream while Node is up.
package tts

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the route group's kill-switch name (speechtext's too).
const Group = "tts"

// Op runs a Node speech op (nodebridge.Client.Speech).
type Op func(ctx context.Context, op string, args *jsonx.Object) (*jsonx.Object, error)

// Service serves the group.
type Service struct {
	// Settings reads the stored settings object (nil without a row);
	// an error defers the route.
	Settings func(ctx context.Context) (*jsonx.Object, error)
	// Node runs the speech runtime's ops.
	Node Op
	// Idle (G22) reports a lazy Node child that has not started; nil:
	// never. Its speech runtime would be a fresh one: no worker running,
	// no install, the configured engine active when it is on disk.
	Idle func() bool
	// IdlePaths (G22) are the child's process.resourcesPath and
	// app.getAppPath() while it is idle; ok false leaves them to Node.
	IdlePaths func() (resources, appPath string, ok bool)
	// IdleSherpa (G22) is sherpaWorker.available() for the idle child: a
	// bun, the worker script and sherpa-onnx-node's entry on disk.
	IdleSherpa func() (available, ok bool)
	// HTTP is the client the provider test sends through (Node's global
	// fetch).
	HTTP func() *http.Client
	// NodeEvents (G183) opens Node's own /api/tts/speech/events once Node
	// is up, without waking it; nil leaves the route to Node.
	NodeEvents func(ctx context.Context) (io.ReadCloser, error)
	// OpenAISpeechURL is where the OpenAI provider test goes (tests point
	// it at a local fake).
	OpenAISpeechURL string
	// Cloud (G196) speaks cleaned text with the cloud voice picked in
	// Settings (cloudstt.Service.Speak), about being the cleaned message
	// it is part of ("" none, G197); ok false leaves it to Node.
	Cloud func(ctx context.Context, text, about string) (wav []byte, ok bool, err error)

	// Home, GOOS, GOARCH and Env stand in for os.homedir(), process.platform,
	// process.arch and process.env in tests.
	Home         string
	GOOS, GOARCH string
	Env          func(string) string

	// CloudReady (G344) is cloudTtsReady (cloudstt.Service.Ready): ok
	// false when it could not be read.
	CloudReady func(ctx context.Context) (ready, ok bool)
	// Local (G344) runs the on-device voice's worker in Go where sherpa
	// can't run; Spawn and Now stand in for the worker's process and the
	// clock in tests.
	Local bool
	Spawn SpawnFunc
	Now   func() time.Time

	setup  setupState
	mu     sync.Mutex
	events eventHub
	speech *localSpeech
}

// DefaultOpenAISpeechURL is the endpoint Node's /api/tts/test calls.
const DefaultOpenAISpeechURL = "https://api.openai.com/v1/audio/speech"

// Register adds the group's routes. Without a Node bridge none are Go's.
func (s *Service) Register(r *router.Registry) {
	if s.Node == nil || s.Settings == nil {
		return
	}
	r.Handle(http.MethodGet, "/api/tts/local-status", Group, false, s.localStatus)
	r.Handle(http.MethodPost, "/api/tts/setup", Group, false, s.runSetup)
	r.Handle(http.MethodPost, "/api/tts/generate", Group, true, s.generate)
	r.Handle(http.MethodPost, "/api/tts/test", Group, true, s.test)
	r.Handle(http.MethodPost, "/api/tts/speech/synthesize", Group, true, s.synthesize)
	r.Handle(http.MethodPost, "/api/tts/speech/prewarm", Group, true, s.prewarm)
	r.Handle(http.MethodPost, "/api/tts/speech/ensure-model", Group, true, s.ensureModel)
	r.Handle(http.MethodPost, "/api/tts/speech/delete-model", Group, true, s.deleteModel)
	r.Handle(http.MethodGet, "/api/tts/speech/engines", Group, false, s.engines)
	r.Handle(http.MethodPost, "/api/tts/speech/reference-voice", Group, true, s.referenceVoice)
	r.Handle(http.MethodPost, "/api/tts/speech/engines/:id/install", Group, false, s.installEngine)
	r.Handle(http.MethodPost, "/api/tts/speech/engines/:id/cancel", Group, false, s.cancelEngine)
	r.Handle(http.MethodPost, "/api/tts/speech/engines/:id/remove", Group, false, s.removeEngine)
	r.Handle(http.MethodGet, "/api/tts/speech/model-status", Group, false, s.modelStatus)
	if s.NodeEvents != nil {
		r.Handle(http.MethodGet, "/api/tts/speech/events", Group, false, s.speechEvents) // G183
	}
}

func (s *Service) goos() string {
	if s.GOOS != "" {
		return s.GOOS
	}
	return runtime.GOOS
}

func (s *Service) goarch() string {
	if s.GOARCH != "" {
		return s.GOARCH
	}
	return runtime.GOARCH
}

func (s *Service) getenv(k string) string {
	if s.Env != nil {
		return s.Env(k)
	}
	return os.Getenv(k)
}

func (s *Service) home() string {
	if s.Home != "" {
		return s.Home
	}
	h, _ := os.UserHomeDir()
	return h
}

// platform and arch are process.platform and process.arch.
func (s *Service) platform() string {
	if g := s.goos(); g == "windows" {
		return "win32"
	} else {
		return g
	}
}

func (s *Service) arch() string {
	switch a := s.goarch(); a {
	case "amd64":
		return "x64"
	case "386":
		return "ia32"
	default:
		return a
	}
}

func (s *Service) isWin() bool { return s.goos() == "windows" }

// appleSilicon is process.arch === 'arm64' && process.platform === 'darwin'
// (mlxSupported).
func (s *Service) appleSilicon() bool { return s.goos() == "darwin" && s.goarch() == "arm64" }

// ttsRoot is ~/.config/astra-app/tts.
func (s *Service) ttsRoot() string { return filepath.Join(s.home(), ".config", "astra-app", "tts") }

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// appPaths are the Electron facts Go cannot read itself.
type appPaths struct {
	resources, appPath string
	sherpa             bool
}

// idle reports the G22 idle answers.
func (s *Service) idle() bool { return s.Idle != nil && s.Idle() }

// setupPaths are appPaths without sherpa's availability (a native module's
// load only Node can try): from Go while Node is idle.
func (s *Service) setupPaths(ctx context.Context) (appPaths, bool) {
	if s.idle() && s.IdlePaths != nil {
		if res, app, ok := s.IdlePaths(); ok {
			return appPaths{resources: res, appPath: app}, true
		}
	}
	return s.appPaths(ctx)
}

// runtime is the runtime op: a fresh runtime's state while Node is idle.
func (s *Service) runtime(ctx context.Context) (*jsonx.Object, error) {
	o, err := s.nodeRuntime(ctx)
	if err == nil {
		s.overlayRuntime(o) // G344: Go's workers and cooldowns
	}
	return o, err
}

func (s *Service) nodeRuntime(ctx context.Context) (*jsonx.Object, error) {
	if !s.idle() {
		return s.Node(ctx, "runtime", nil)
	}
	settings, err := s.Settings(ctx)
	if err != nil {
		settings = nil // configuredEngine's catch
	}
	o := jsonx.NewObject()
	// router.activeMlxEngine(): the preferred engine when installed (a
	// fresh router has no cooldowns).
	if id := s.configuredEngine(settings); id != "sherpa" && s.engineInstalled(id) {
		o.Set("active", id)
	} else {
		o.Set("active", nil)
	}
	running, installing := jsonx.NewObject(), jsonx.NewObject()
	for _, e := range Engines {
		running.Set(e.ID, false)
		installing.Set(e.ID, nil)
	}
	o.Set("running", running)
	o.Set("installing", installing)
	return o, nil
}

func (s *Service) appPaths(ctx context.Context) (appPaths, bool) {
	o, err := s.Node(ctx, "paths", nil)
	if err != nil {
		return appPaths{}, false
	}
	res, ok1 := o.Val("resources").(string)
	app, ok2 := o.Val("appPath").(string)
	sh, ok3 := o.Val("sherpa").(bool)
	if !ok1 || !ok2 || !ok3 {
		return appPaths{}, false
	}
	return appPaths{resources: res, appPath: app, sherpa: sh}, true
}

// findOnPath is tts-python.ts's findOnPath: the first PATH entry holding
// command (with a PATHEXT extension on Windows, lower then upper case).
func (s *Service) findOnPath(command string) string {
	sep := string(os.PathListSeparator)
	if s.isWin() {
		sep = ";"
	} else {
		sep = ":"
	}
	exts := []string{""}
	if s.isWin() {
		pe := s.getenv("PATHEXT")
		if pe == "" {
			pe = ".EXE;.CMD;.BAT;.COM"
		}
		exts = strings.Split(pe, ";")
	}
	for _, dir := range strings.Split(s.getenv("PATH"), sep) {
		if dir == "" {
			continue
		}
		for _, ext := range exts {
			name := command
			if s.isWin() {
				name = command + strings.ToLower(ext)
			}
			if c := filepath.Join(dir, name); exists(c) {
				return c
			}
			if s.isWin() {
				if c := filepath.Join(dir, command+strings.ToUpper(ext)); exists(c) {
					return c
				}
			}
		}
	}
	return ""
}

// resolveUvPath: bundled (resources/uv/uv) → dev vendor dir → PATH.
func (s *Service) resolveUvPath(p appPaths) string {
	uv := "uv"
	if s.isWin() {
		uv = "uv.exe"
	}
	if p.resources != "" {
		if c := filepath.Join(p.resources, "uv", uv); exists(c) {
			return c
		}
	}
	pa := s.platform() + "-" + s.arch()
	for _, c := range []string{
		filepath.Join(p.appPath, "vendor", "uv", pa, uv),
		filepath.Join(p.appPath, "..", "vendor", "uv", pa, uv),
	} {
		if exists(c) {
			return c
		}
	}
	return s.findOnPath("uv")
}

// pythonCmd is the system Python's name.
func (s *Service) pythonCmd() string {
	if s.isWin() {
		return "python"
	}
	return "python3"
}

// venvBin is the venv's bin dir and python's name in it.
func (s *Service) venvBin() (string, string) {
	if s.isWin() {
		return "Scripts", "python.exe"
	}
	return "bin", "python3"
}

// resolvePythonPath: the venv's python → a uv-managed one under
// ttsDir/python → the system python3.
func (s *Service) resolvePythonPath(ttsDir string) string {
	binDir, py := s.venvBin()
	if c := filepath.Join(ttsDir, ".venv", binDir, py); exists(c) {
		return c
	}
	pyDir := filepath.Join(ttsDir, "python")
	if exists(pyDir) {
		if entries, err := os.ReadDir(pyDir); err == nil {
			for _, e := range entries {
				if c := filepath.Join(pyDir, e.Name(), binDir, py); exists(c) {
					return c
				}
				if c := filepath.Join(pyDir, e.Name(), "install", binDir, py); exists(c) {
					return c
				}
			}
		}
	}
	return s.findOnPath(s.pythonCmd())
}

// --- request helpers -------------------------------------------------------

// body is express.json's req.body for the common case; ok=false defers.
// Bodies with lone surrogate escapes or invalid UTF-8 are Node's: their
// strings would not survive the trip through Go unchanged.
func body(r *http.Request, raw []byte, over bool) (*jsonx.Object, bool) {
	if hasSurrogateEscape(raw) {
		return nil, false
	}
	return httpx.JSONBody(r, raw, over)
}

func hasSurrogateEscape(b []byte) bool {
	for i := 0; i+3 < len(b); i++ {
		if b[i] == '\\' && b[i+1] == 'u' && (b[i+2] == 'd' || b[i+2] == 'D') {
			switch b[i+3] {
			case '8', '9', 'a', 'b', 'c', 'd', 'e', 'f', 'A', 'B', 'C', 'D', 'E', 'F':
				return true
			}
		}
	}
	return false
}

func okJSON(w http.ResponseWriter, r *http.Request) {
	o := jsonx.NewObject()
	o.Set("ok", true)
	httpx.JSON(w, r, http.StatusOK, o)
}

// field is `v?.k` for a parsed JSON value.
func field(v any, k string) any {
	if o, ok := jsonx.AsObject(v); ok {
		return o.Val(k)
	}
	return nil
}

// or is `a || b`.
func or(a, b any) any {
	if jsonx.Truthy(a) {
		return a
	}
	return b
}

// canceled reports a client that went away (nothing more to write).
func canceled(r *http.Request) bool { return r.Context().Err() != nil }

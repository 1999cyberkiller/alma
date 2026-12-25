package linuxscreen

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image/jpeg"
	"io"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func TestG202eKeysyms(t *testing.T) {
	for name, want := range map[string]uint32{"Return": 0xff0d, "F5": 0xffc2, "a": 0x61, "ctrl": 0xffe3, "Page_Up": 0xff55} {
		if got, ok := Keysym(name); !ok || got != want {
			t.Fatalf("%s: %x %v", name, got, ok)
		}
	}
	if _, ok := Keysym("nope"); ok {
		t.Fatal("nope")
	}
	for ch, want := range map[rune]uint32{'A': 0x41, 'é': 0xe9, '中': 0x01004e2d, '\n': 0xff0d, '\t': 0xff09} {
		if got := CharKeysym(ch); got != want {
			t.Fatalf("%q: %x", ch, got)
		}
	}
}

func TestG202eRawFrames(t *testing.T) {
	// 1x2 BGRx with 8-byte rows.
	data := []byte{1, 2, 3, 0, 9, 9, 9, 9, 4, 5, 6, 0, 9, 9, 9, 9}
	if got := RawToRGBA(data, RawFrame{"BGRx", 1, 2, 8}); !bytes.Equal(got, []byte{3, 2, 1, 255, 6, 5, 4, 255}) {
		t.Fatal(got)
	}
	if got := RawToRGBA([]byte{10, 20, 30, 40}, RawFrame{"RGBA", 1, 1, 4}); !bytes.Equal(got, []byte{10, 20, 30, 255}) {
		t.Fatal(got)
	}
	if RawToRGBA(make([]byte, 4), RawFrame{"NV12", 1, 1, 4}) != nil || RawToRGBA(make([]byte, 4), RawFrame{"BGRx", 2, 1, 8}) != nil {
		t.Fatal("read what it cannot")
	}
}

var (
	pLeft  = SystemDisplay{ID: 0, Label: "DELL U2720Q", Bounds: Rect{0, 0, 1920, 1080}, Scale: 1}
	pRight = SystemDisplay{ID: 1, Label: "LG", Bounds: Rect{1920, 0, 1280, 1024}, Scale: 1, Primary: true}
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func fp(v float64) *float64 { return &v }

func TestG202eStreamMonitors(t *testing.T) {
	ms := StreamMonitors(PortalStream{Width: 3200, Height: 1080}, []SystemDisplay{pLeft, pRight})
	if len(ms) != 2 || ms[0].ID != 0 || ms[0].Name != "DELL U2720Q" || ms[0].Primary || ms[1].Name != "LG" || !ms[1].Primary {
		t.Fatalf("%+v", ms)
	}
	if ms[0].Crop != (Rect{0, 0, 0.6, 1}) {
		t.Fatalf("%+v", ms[0].Crop)
	}
	if c := ms[1].Crop; !near(c.X, 0.6) || !near(c.Width, 0.4) || !near(c.Height, 1024.0/1080) {
		t.Fatalf("%+v", c)
	}
	// A stream of one monitor offers nothing.
	if StreamMonitors(PortalStream{X: fp(1920), Y: fp(0), Width: 1280, Height: 1024}, []SystemDisplay{pLeft, pRight}) != nil {
		t.Fatal("one monitor")
	}
	// No position and one monitor's size: not the workspace.
	if StreamMonitors(PortalStream{Width: 1920, Height: 1080}, []SystemDisplay{pLeft, pRight}) != nil {
		t.Fatal("one size")
	}
	if StreamMonitors(PortalStream{Width: 3200, Height: 1080}, []SystemDisplay{pLeft}) != nil {
		t.Fatal("one display")
	}
	// A layout that does not start at 0,0.
	a, b := pLeft, pRight
	a.Bounds, b.Bounds = Rect{-1920, 0, 1920, 1080}, Rect{0, 0, 1920, 1080}
	ms = StreamMonitors(PortalStream{Width: 3840, Height: 1080}, []SystemDisplay{a, b})
	if len(ms) != 2 || ms[0].Crop.X != 0 || ms[1].Crop.X != 0.5 {
		t.Fatalf("%+v", ms)
	}
	// Unnamed monitors are numbered.
	a.Label, b.Label = "", ""
	if ms = StreamMonitors(PortalStream{Width: 3840, Height: 1080}, []SystemDisplay{a, b}); ms[1].Name != "Display 2" || ms[0].Scale != 1 {
		t.Fatalf("%+v", ms)
	}
}

func TestG202eCropRaw(t *testing.T) {
	// 4x1 BGRx, stride 20: cut the right half.
	data := []byte{1, 1, 1, 0, 2, 2, 2, 0, 3, 3, 3, 0, 4, 4, 4, 0, 9, 9, 9, 9}
	got, f, ok := CropRaw(data, RawFrame{"BGRx", 4, 1, 20}, Rect{0.5, 0, 0.5, 1})
	if !ok || f != (RawFrame{"BGRx", 2, 1, 8}) || !bytes.Equal(got, []byte{3, 3, 3, 0, 4, 4, 4, 0}) {
		t.Fatal(got, f, ok)
	}
	if _, _, ok := CropRaw(make([]byte, 4), RawFrame{"BGRx", 2, 1, 8}, Rect{0, 0, 1, 1}); ok {
		t.Fatal("short")
	}
}

func TestG202eHelperOutput(t *testing.T) {
	pixels := []byte{1, 2, 3, 10, 5, 6, 7, 8}
	stream := append([]byte("{\"type\":\"status\",\"state\":\"ready\"}\nnot json\n{\"type\":\"frame\",\"size\":8}\n"), pixels...)
	stream = append(stream, "{\"type\":\"same\"}\n"...)
	for _, r := range []io.Reader{bytes.NewReader(stream), iotest.OneByteReader(bytes.NewReader(stream)), iotest.HalfReader(bytes.NewReader(stream))} {
		var got []string
		err := ReadHelper(r, func(msg map[string]any, data []byte) {
			got = append(got, msg["type"].(string)+":"+string(data))
		})
		want := []string{"status:", "frame:" + string(pixels), "same:"}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatal(got, err)
		}
	}
	// A frame cut short ends the stream quietly.
	n := 0
	if err := ReadHelper(strings.NewReader("{\"type\":\"frame\",\"size\":8}\nabc"), func(map[string]any, []byte) { n++ }); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestG202eWarnings(t *testing.T) {
	log := strings.Join([]string{
		"0:00:00.1 4242 0x55d0 WARN basesrc gstbasesrc.c:3132:gst_base_src_loop:<src> pausing",
		"0:00:01.2 4242 0x55d0 WARN pipewiresrc gstpipewiresrc.c:681:on_state_changed:<pipewiresrc0> error: no more input formats",
		"",
	}, "\n")
	if got := LastWarning(log); got != "error: no more input formats" {
		t.Fatal(got)
	}
	if got := LastWarning("Traceback\nValueError: bad fd\n"); got != "ValueError: bad fd" {
		t.Fatal(got)
	}
	if LastWarning("") != "" || len([]rune(LastWarning(strings.Repeat("é", 400)))) != 300 {
		t.Fatal("cut")
	}
}

// The helper is electron/screen-portal.py, word for word.
func TestG202eHelperSource(t *testing.T) {
	want, err := os.ReadFile(filepath.Join("..", "..", "..", "electron", "screen-portal.py"))
	if err != nil {
		t.Skip("no electron/ beside server-go:", err)
	}
	if strings.ReplaceAll(string(want), "\r\n", "\n") != strings.ReplaceAll(portalSource, "\r\n", "\n") {
		t.Fatal("internal/linuxscreen/screen-portal.py differs from electron/screen-portal.py: copy it again")
	}
}

// fakePortal is screen-portal.py in the test: it answers commands the way
// the helper would, and no python3 runs.
type fakePortal struct {
	name      string
	args, env []string
	stdout    *io.PipeWriter
	stderr    *io.PipeWriter
	exit      chan int
	cmds      chan map[string]any
	onStart   func(h *fakePortal)
	onShot    func(h *fakePortal)
	quitOnce  sync.Once
}

func (h *fakePortal) say(msg map[string]any, data []byte) {
	b, _ := json.Marshal(msg)
	h.stdout.Write(append(append(b, '\n'), data...))
}

func (h *fakePortal) quit(code int, stderr string) {
	h.quitOnce.Do(func() {
		if stderr != "" {
			h.stderr.Write([]byte(stderr))
		}
		h.stdout.Close()
		h.stderr.Close()
		h.exit <- code
	})
}

func (h *fakePortal) spawn(name string, args, env []string) (*PortalProc, error) {
	h.name, h.args, h.env = name, args, env
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	errR, errW := io.Pipe()
	h.stdout, h.stderr = outW, errW
	h.exit = make(chan int, 1)
	h.cmds = make(chan map[string]any, 100)
	go func() {
		if h.onStart != nil {
			h.onStart(h)
		}
		sc := bufio.NewScanner(inR)
		for sc.Scan() {
			var cmd map[string]any
			json.Unmarshal(sc.Bytes(), &cmd)
			h.cmds <- cmd
			if cmd["cmd"] == "shot" && h.onShot != nil {
				h.onShot(h)
			}
		}
		// Stdin ended: the helper stops.
		h.quit(0, "")
	}()
	return &PortalProc{
		Stdin: inW, Stdout: outR, Stderr: errR,
		Wait: func() int { return <-h.exit },
		Kill: func() { h.quit(-1, ""); inR.Close() },
	}, nil
}

// next is the helper's next n commands, shots left out.
func (h *fakePortal) next(t *testing.T, n int) []map[string]any {
	t.Helper()
	var got []map[string]any
	for len(got) < n {
		select {
		case c := <-h.cmds:
			if c["cmd"] != "shot" {
				got = append(got, c)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("only %d commands: %v", len(got), got)
		}
	}
	return got
}

func ready(width, height float64, spans bool) func(h *fakePortal) {
	return func(h *fakePortal) {
		h.say(map[string]any{"type": "status", "state": "asking", "restoring": false}, nil)
		h.say(map[string]any{"type": "status", "state": "ready", "x": nil, "y": nil, "width": width, "height": height, "spans": spans}, nil)
	}
}

func portalOpts(t *testing.T, h *fakePortal) PortalOptions {
	dir := t.TempDir()
	env := map[string]string{"XDG_DATA_HOME": filepath.Join(dir, "data")}
	return PortalOptions{
		TokenFile: filepath.Join(dir, "screen-portal-token"),
		LogDir:    filepath.Join(dir, "logs"),
		Version:   "9.9.9",
		Getenv:    func(k string) string { return env[k] },
		Home:      filepath.Join(dir, "home"),
		Exe:       "/opt/Alma/alma",
		Spawn:     h.spawn,
		Sleep:     func(time.Duration) {},
		Monitors:  func() []SystemDisplay { return []SystemDisplay{pLeft} },
	}
}

func openPortalT(t *testing.T, h *fakePortal, o PortalOptions) *PortalScreen {
	t.Helper()
	p, err := OpenPortalScreen(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

func jpegSize(t *testing.T, data string) (int, int, [3]uint32) {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	r, g, bl, _ := img.At(img.Bounds().Dx()/2, img.Bounds().Dy()/2).RGBA()
	return img.Bounds().Dx(), img.Bounds().Dy(), [3]uint32{r >> 8, g >> 8, bl >> 8}
}

func bgrx(w, h int, at func(x int) [3]byte) []byte {
	out := make([]byte, w*4*h)
	for y := range h {
		for x := range w {
			c := at(x)
			copy(out[(y*w+x)*4:], []byte{c[0], c[1], c[2], 0})
		}
	}
	return out
}

func input(t *testing.T, p *PortalScreen, js string) error {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(js), &m); err != nil {
		t.Fatal(err)
	}
	o := jsonx.NewObject()
	for k, v := range m {
		o.Set(k, v)
	}
	return p.Input(o)
}

func TestG202ePortalSession(t *testing.T) {
	h := &fakePortal{onStart: ready(1920, 1080, false)}
	var replies []func(h *fakePortal)
	var rmu sync.Mutex
	h.onShot = func(h *fakePortal) {
		rmu.Lock()
		r := replies[0]
		replies = replies[1:]
		rmu.Unlock()
		r(h)
	}
	reply := func(r func(h *fakePortal)) {
		rmu.Lock()
		replies = append(replies, r)
		rmu.Unlock()
	}
	asked := 0
	o := portalOpts(t, h)
	o.OnAsking = func() { asked++ }
	p := openPortalT(t, h, o)
	if asked != 1 {
		t.Fatal("asked", asked)
	}
	if h.name != "python3" || len(h.args) != 6 || h.args[0] != "-I" || h.args[1] != "-c" || h.args[2] != portalSource ||
		h.args[3] != o.TokenFile || h.args[4] != "me.cyberkiller1999.astra.desk" || h.args[5] != `[{"x":0,"y":0,"width":1920,"height":1080}]` {
		t.Fatalf("%q", h.args[3:])
	}
	if env := strings.Join(h.env, "\n"); !strings.Contains(env, "\nGST_DEBUG=2\n") || !strings.HasSuffix(env, "\nGST_DEBUG_NO_COLOR=1") {
		t.Fatal("env")
	}
	if _, ok := p.Displays(); ok {
		t.Fatal("one monitor offers none")
	}

	// A JPEG passes through.
	reply(func(h *fakePortal) {
		h.say(map[string]any{"type": "frame", "format": "jpeg", "width": 1280, "height": 720, "stride": 0, "size": 4}, []byte("JPEG"))
	})
	f, err := p.Shot(1280, 0.7, nil)
	if err != nil || f.Data != base64.StdEncoding.EncodeToString([]byte("JPEG")) || f.Width != 1280 || f.Height != 720 {
		t.Fatal(f, err)
	}
	if got := h.next(t, 1); got[0]["cmd"] != "config" || got[0]["max_width"] != 1280.0 || got[0]["quality"] != 70.0 {
		t.Fatal(got)
	}
	// Nothing new: the last picture stands, and the config is not sent again.
	reply(func(h *fakePortal) { h.say(map[string]any{"type": "same"}, nil) })
	if f2, err := p.Shot(1280, 0.7, nil); err != nil || f2 != f {
		t.Fatal(f2, err)
	}
	// Raw pixels become a JPEG no wider than asked.
	reply(func(h *fakePortal) {
		h.say(map[string]any{"type": "frame", "format": "BGRx", "width": 8, "height": 4, "stride": 32, "size": 128},
			bgrx(8, 4, func(int) [3]byte { return [3]byte{255, 0, 0} }))
	})
	f, err = p.Shot(4, 0.9, nil)
	if err != nil {
		t.Fatal(err)
	}
	if w, hh, c := jpegSize(t, f.Data); w != 4 || hh != 2 || f.Width != 4 || f.Height != 2 || c[2] < 200 || c[0] > 60 {
		t.Fatal(w, hh, c, f.Width)
	}
	h.next(t, 1) // its config
	// A format it can't read.
	reply(func(h *fakePortal) {
		h.say(map[string]any{"type": "frame", "format": "NV12", "width": 1, "height": 1, "stride": 4, "size": 4}, make([]byte, 4))
	})
	if _, err := p.Shot(4, 0.9, nil); err == nil || err.Error() != "The screen stream sent pixels in NV12, which Alma can't read" {
		t.Fatal(err)
	}

	// Keys: pressed in order, released in reverse; Command means ctrl.
	if err := input(t, p, `{"kind":"key","key":"cmd+c"}`); err != nil {
		t.Fatal(err)
	}
	keys := func(got []map[string]any) [][2]float64 {
		var out [][2]float64
		for _, c := range got {
			if c["cmd"] != "keysym" {
				t.Fatal(c)
			}
			out = append(out, [2]float64{c["keysym"].(float64), c["state"].(float64)})
		}
		return out
	}
	if got := keys(h.next(t, 4)); !reflect.DeepEqual(got, [][2]float64{{0xffe3, 1}, {0x63, 1}, {0x63, 0}, {0xffe3, 0}}) {
		t.Fatal(got)
	}
	// Explicit Super stays Super (Omarchy / Hyprland combos).
	if err := input(t, p, `{"kind":"key","key":"super+return"}`); err != nil {
		t.Fatal(err)
	}
	if got := keys(h.next(t, 4)); !reflect.DeepEqual(got, [][2]float64{{0xffeb, 1}, {0xff0d, 1}, {0xff0d, 0}, {0xffeb, 0}}) {
		t.Fatal(got)
	}
	if err := input(t, p, `{"kind":"key","key":"cmd+nope"}`); err == nil || err.Error() != "Unknown key: cmd+nope" {
		t.Fatal(err)
	}
	if err := input(t, p, `{"kind":"text","text":"é中"}`); err != nil {
		t.Fatal(err)
	}
	if got := keys(h.next(t, 4)); !reflect.DeepEqual(got, [][2]float64{{0xe9, 1}, {0xe9, 0}, {0x01004e2d, 1}, {0x01004e2d, 0}}) {
		t.Fatal(got)
	}
	p.Wake()
	if got := keys(h.next(t, 2)); !reflect.DeepEqual(got, [][2]float64{{0xffe1, 1}, {0xffe1, 0}}) {
		t.Fatal(got)
	}
	// The wheel goes the other way round from the phone's swipe.
	if err := input(t, p, `{"kind":"scroll","x":0.5,"y":0.25,"dx":3,"dy":-4}`); err != nil {
		t.Fatal(err)
	}
	if got := h.next(t, 2); !reflect.DeepEqual(got, []map[string]any{{"cmd": "motion", "x": 0.5, "y": 0.25}, {"cmd": "axis", "dx": -3.0, "dy": 4.0}}) {
		t.Fatal(got)
	}
	// A click, paced like a hand.
	if err := input(t, p, `{"kind":"pointer","action":"click","x":0.1,"y":0.2,"button":"right"}`); err != nil {
		t.Fatal(err)
	}
	if got := h.next(t, 3); !reflect.DeepEqual(got, []map[string]any{{"cmd": "motion", "x": 0.1, "y": 0.2}, {"cmd": "button", "button": 273.0, "state": 1.0}, {"cmd": "button", "button": 273.0, "state": 0.0}}) {
		t.Fatal(got)
	}

	// The desktop entry and the log.
	entry, err := os.ReadFile(filepath.Join(o.Getenv("XDG_DATA_HOME"), "applications", "me.cyberkiller1999.astra.desk.desktop"))
	if err != nil || string(entry) != "[Desktop Entry]\nType=Application\nName=Alma\nExec=\"/opt/Alma/alma\" %U\nIcon=alma\nNoDisplay=true\n" {
		t.Fatal(string(entry), err)
	}
	p.Close()
	waitFor(t, func() bool { return p.failed() != nil })
	b, _ := os.ReadFile(filepath.Join(o.LogDir, "screen-sharing.log"))
	if s := string(b); !strings.HasPrefix(s, "\n--- ") || !strings.Contains(s, "Z Alma 9.9.9 ---\n") || !strings.Contains(s, "stream 1920x1080 at ?,?\n") || !strings.Contains(s, "helper exited (0)\n") {
		t.Fatal(s)
	}
	if _, err := p.Shot(1280, 0.7, nil); err == nil || err.Error() != "The screen sharing helper stopped (0)" {
		t.Fatal(err)
	}
	if err := input(t, p, `{"kind":"key","key":"a"}`); err == nil {
		t.Fatal("input after the end")
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); {
		if time.Now().After(end) {
			t.Fatal("timed out")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestG202ePortalSpanning(t *testing.T) {
	h := &fakePortal{onStart: ready(3200, 1080, true)}
	// 32x10 BGRx: red on the left monitor, blue on the right.
	frame := bgrx(32, 10, func(x int) [3]byte {
		if x < 19 {
			return [3]byte{0, 0, 255}
		}
		return [3]byte{255, 0, 0}
	})
	first := true
	h.onShot = func(h *fakePortal) {
		if first {
			first = false
			h.say(map[string]any{"type": "frame", "format": "BGRx", "width": 32, "height": 10, "stride": 128, "size": len(frame)}, frame)
			return
		}
		h.say(map[string]any{"type": "same"}, nil)
	}
	o := portalOpts(t, h)
	o.Monitors = func() []SystemDisplay { return []SystemDisplay{pLeft, pRight} }
	p := openPortalT(t, h, o)
	ds, ok := p.Displays()
	if !ok || len(ds) != 2 || ds[0].Name != "DELL U2720Q" || ds[1].Name != "LG" || !ds[1].Primary || ds[1].Width != 1280 {
		t.Fatalf("%+v", ds)
	}
	// The primary monitor by default, asked for wide enough to cut it out.
	f, err := p.Shot(640, 0.5, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := h.next(t, 1)[0]; got["max_width"] != 1600.0 || got["quality"] != 50.0 {
		t.Fatal(got)
	}
	if w, hh, c := jpegSize(t, f.Data); w != 13 || hh != 9 || c[2] < 200 || c[0] > 60 {
		t.Fatal(w, hh, c)
	}
	// Input without a display lands on the monitor shown.
	if err := input(t, p, `{"kind":"pointer","action":"move","x":0.5,"y":0.5}`); err != nil {
		t.Fatal(err)
	}
	if got := h.next(t, 1)[0]; !near(got["x"].(float64), 0.8) || !near(got["y"].(float64), 0.5*1024/1080) {
		t.Fatal(got)
	}
	// The other monitor, cut again from the last frame on a still screen.
	f, err = p.Shot(640, 0.5, new(int64))
	if err != nil {
		t.Fatal(err)
	}
	if got := h.next(t, 1)[0]; got["max_width"] != 1067.0 {
		t.Fatal(got)
	}
	if w, hh, c := jpegSize(t, f.Data); w != 19 || hh != 10 || c[0] < 200 || c[2] > 60 {
		t.Fatal(w, hh, c)
	}
	one := int64(1)
	if err := input(t, p, `{"kind":"pointer","action":"move","x":0.5,"y":0.5,"display_id":1}`); err != nil {
		t.Fatal(err)
	}
	if got := h.next(t, 1)[0]; !near(got["x"].(float64), 0.8) {
		t.Fatal(got)
	}
	if err := input(t, p, `{"kind":"pointer","action":"move","x":0.5,"y":0.5}`); err != nil {
		t.Fatal(err)
	}
	if got := h.next(t, 1)[0]; !near(got["x"].(float64), 0.3) {
		t.Fatal(got)
	}
	// Back to the first, cut again.
	if f, err = p.Shot(640, 0.5, &one); err != nil {
		t.Fatal(err)
	}
	if w, hh, c := jpegSize(t, f.Data); w != 13 || hh != 9 || c[2] < 200 {
		t.Fatal(w, hh, c)
	}
}

func TestG202ePortalFailures(t *testing.T) {
	cases := []struct {
		name  string
		start func(h *fakePortal)
		want  string
	}{
		{"no gi", func(h *fakePortal) {
			h.quit(1, "Traceback (most recent call last):\nModuleNotFoundError: No module named 'gi'\n")
		}, "Install python3-gi and the GStreamer introspection data (gir1.2-gstreamer-1.0) to stream this screen"},
		{"stopped", func(h *fakePortal) { h.quit(2, "boom\nlast words\n") }, "The screen sharing helper stopped (2): last words"},
		{"killed", func(h *fakePortal) { h.quit(-1, "") }, "The screen sharing helper stopped (killed)"},
		{"refused", func(h *fakePortal) {
			h.say(map[string]any{"type": "error", "message": "The portal refused"}, nil)
			h.quit(1, "")
		}, "The portal refused"},
	}
	for _, c := range cases {
		h := &fakePortal{onStart: c.start}
		asked := false
		o := portalOpts(t, h)
		o.OnAsking = func() { asked = true }
		if _, err := OpenPortalScreen(context.Background(), o); err == nil || err.Error() != c.want {
			t.Fatal(c.name, err)
		}
		if asked {
			t.Fatal(c.name, "asked")
		}
	}
	// A restored session asks nobody.
	h := &fakePortal{onStart: func(h *fakePortal) {
		h.say(map[string]any{"type": "status", "state": "asking", "restoring": true}, nil)
		h.say(map[string]any{"type": "status", "state": "ready", "width": 1920, "height": 1080, "x": 0, "y": 0}, nil)
	}}
	o := portalOpts(t, h)
	o.OnAsking = func() { t.Error("asked") }
	openPortalT(t, h, o)

	// The spawn failing.
	o.Spawn = func(string, []string, []string) (*PortalProc, error) {
		return nil, io.ErrClosedPipe
	}
	if _, err := OpenPortalScreen(context.Background(), o); err != io.ErrClosedPipe {
		t.Fatal(err)
	}
}

func TestG202ePortalNoPicture(t *testing.T) {
	h := &fakePortal{onStart: func(h *fakePortal) {
		h.stderr.Write([]byte("0:00:01.2 4242 0x55d0 WARN pipewiresrc gstpipewiresrc.c:681:on_state_changed:<pipewiresrc0> error: no more input formats\n"))
		ready(1920, 1080, false)(h)
	}}
	h.onShot = func(h *fakePortal) { h.say(map[string]any{"type": "same"}, nil) }
	o := portalOpts(t, h)
	now := time.Unix(1000, 0)
	o.Now = func() time.Time { now = now.Add(time.Second); return now }
	polls := 0
	o.Sleep = func(d time.Duration) {
		if d != 200*time.Millisecond {
			t.Fatal(d)
		}
		polls++
	}
	p := openPortalT(t, h, o)
	waitFor(t, func() bool {
		b, _ := os.ReadFile(filepath.Join(o.LogDir, "screen-sharing.log"))
		return strings.Contains(string(b), "no more input formats")
	})
	if _, err := p.Shot(1280, 0.7, nil); err == nil || err.Error() != "The screen stream sent no picture: error: no more input formats" {
		t.Fatal(err)
	}
	// Now: once for the log, once for the deadline 5s on, once per look.
	if polls != 5 {
		t.Fatal(polls)
	}
}

func TestG202ePortalStuck(t *testing.T) {
	h := &fakePortal{onStart: ready(1920, 1080, false)}
	o := portalOpts(t, h)
	o.ShotReply = 50 * time.Millisecond
	p := openPortalT(t, h, o)
	if _, err := p.Shot(1280, 0.7, nil); err == nil || err.Error() != "The screen sharing helper stopped answering" {
		t.Fatal(err)
	}
	// Its stdin is closed, so it ends.
	waitFor(t, func() bool {
		b, _ := os.ReadFile(filepath.Join(o.LogDir, "screen-sharing.log"))
		return strings.Contains(string(b), "helper exited (0)")
	})
}

func TestG202ePortalCancel(t *testing.T) {
	h := &fakePortal{onStart: ready(1920, 1080, false)}
	ctx, cancel := context.WithCancel(context.Background())
	p, err := OpenPortalScreen(ctx, portalOpts(t, h))
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	waitFor(t, func() bool { return p.failed() != nil })
	if _, err := p.Shot(1280, 0.7, nil); err == nil || err.Error() != "The screen sharing helper stopped (0)" {
		t.Fatal(err)
	}
}

func TestG202ePortalLogRotates(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "screen-sharing.log")
	if err := os.WriteFile(file, bytes.Repeat([]byte("x"), portalLogMaxBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	log, done := openPortalLog(dir, "1.2.3", time.Date(2026, 12, 10, 3, 4, 5, 0, time.UTC))
	log("hello")
	done()
	if st, err := os.Stat(file + ".1"); err != nil || st.Size() != portalLogMaxBytes+1 {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(file); string(b) != "\n--- 2026-12-10T03:04:05.000Z Alma 1.2.3 ---\nhello\n" {
		t.Fatalf("%q", b)
	}
	// An AppImage's entry starts the AppImage, and an unchanged entry is left alone.
	env := map[string]string{"APPIMAGE": "/home/u/Alma.AppImage"}
	home := t.TempDir()
	if err := ensureDesktopEntry(func(k string) string { return env[k] }, home, "/x"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(home, ".local", "share", "applications", "me.cyberkiller1999.astra.desk.desktop"))
	if !strings.Contains(string(b), "Exec=\"/home/u/Alma.AppImage\" %U\n") {
		t.Fatal(string(b))
	}
}

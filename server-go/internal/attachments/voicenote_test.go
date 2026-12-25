package attachments

import (
	"bytes"
	"encoding/binary"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// The cases of electron/personal/voiceNote.test.ts.

// testWav is a mono 16-bit PCM WAV of seconds at rate, loud in its second half.
func testWav(seconds float64, rate int, extraChunk bool) []byte {
	frames := int(math.Round(seconds * float64(rate)))
	var b bytes.Buffer
	le := func(v any) { binary.Write(&b, binary.LittleEndian, v) }
	list := 0
	if extraChunk {
		list = 12
	}
	b.WriteString("RIFF")
	le(uint32(36 + list + frames*2))
	b.WriteString("WAVEfmt ")
	for _, v := range []any{uint32(16), uint16(1), uint16(1), uint32(rate), uint32(rate * 2), uint16(2), uint16(16)} {
		le(v)
	}
	if extraChunk {
		b.WriteString("LIST")
		le(uint32(4))
		b.WriteString("INFO")
	}
	b.WriteString("data")
	le(uint32(frames * 2))
	for i := range frames {
		amp := 0.05
		if float64(i) >= float64(frames)/2 {
			amp = 0.8
		}
		le(int16(math.Round(math.Sin(float64(i)/5) * amp * 32767)))
	}
	return b.Bytes()
}

func TestWavInfo(t *testing.T) {
	d, wf, ok, err := wavInfo(testWav(2, 16000, false))
	if !ok || err != nil || d != 2000 || len(wf) != waveformBars {
		t.Fatalf("2s wav: %v %d %v %v", d, len(wf), ok, err)
	}
	sum := func(xs []float64) (s float64) {
		for _, x := range xs {
			s += x
		}
		return
	}
	if first, last := sum(wf[:20]), sum(wf[len(wf)-20:]); !(last > first*5) {
		t.Fatalf("loud half: first %v last %v", first, last)
	}
	if d, _, ok, _ := wavInfo(testWav(0.5, 22050, true)); !ok || d != 500 {
		t.Fatalf("LIST chunk: %v %v", d, ok)
	}
	for _, b := range [][]byte{make([]byte, 100), []byte(strings.Repeat("ftypM4A ", 10)), nil} {
		if _, _, ok, err := wavInfo(b); ok || err != nil {
			t.Fatalf("not a wav taken: %q", b)
		}
	}
	odd := testWav(0.1, 8000, false)
	binary.LittleEndian.PutUint16(odd[34:], 12)
	if _, _, _, err := wavInfo(odd); err != ErrExotic {
		t.Fatalf("12-bit: %v", err)
	}
}

func TestDownsampleWaveform(t *testing.T) {
	for _, c := range []struct {
		in   []float64
		bars int
		want []float64
	}{
		{[]float64{0, 0, 1, 1}, 2, []float64{0, 1}},
		{[]float64{0.2, 0.4}, 64, []float64{0.5, 1}},
		{[]float64{0, 0, 0}, 2, []float64{0, 0}},
		{nil, 8, []float64{}},
	} {
		if got := downsampleWaveform(c.in, c.bars); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%v/%d: %v, want %v", c.in, c.bars, got, c.want)
		}
	}
}

func TestNormalizeVoiceNote(t *testing.T) {
	v := (&VoiceNote{URL: "/api/gallery/cache/a.m4a", MediaType: "audio/mp4", DurationMs: 4210.6, Waveform: []float64{0.5, 2, -1, 0, 0.33333}}).Normalize()
	if v == nil || v.DurationMs != 4211 || !reflect.DeepEqual(v.Waveform, []float64{0.5, 1, 0, 0, 0.333}) {
		t.Fatalf("clamp/round: %+v", v)
	}
	big := make([]float64, 500)
	for i := range big {
		big[i] = float64(i) / 500
	}
	v = (&VoiceNote{URL: "/api/gallery/cache/a.m4a", MediaType: "audio/mp4", DurationMs: 1, Waveform: big}).Normalize()
	if len(v.Waveform) != waveformBars || v.Waveform[len(v.Waveform)-1] != 1 {
		t.Fatalf("downsample: %v", v.Waveform)
	}
	if (&VoiceNote{URL: "/api/gallery/cache/a.m4a", MediaType: "image/png"}).Normalize() != nil {
		t.Fatal("image kept")
	}
	for _, u := range []string{"/etc/passwd", "/api/gallery/cache/../secrets.db", "/api/gallery/cache/a/b.m4a", ""} {
		if (&VoiceNote{URL: u, MediaType: "audio/mp4"}).Normalize() != nil {
			t.Fatalf("%q kept", u)
		}
	}
	if v := (&VoiceNote{URL: "/api/gallery/cache/a.wav", MediaType: "Audio/WAV; x=1", DurationMs: 99e9}).Normalize(); v == nil || v.MediaType != "audio/wav" || v.DurationMs != maxVoiceMs {
		t.Fatalf("type/duration: %+v", v)
	}
}

func TestVoiceMediaType(t *testing.T) {
	for in, want := range map[string]string{"a.M4A": "audio/mp4", "reply.wav": "audio/wav", "x.ogg": "audio/ogg", "x": "application/octet-stream", "a.mp3": "audio/mpeg", "v.opus": "audio/ogg"} {
		if got := voiceMediaType(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestUploadVoiceNote(t *testing.T) {
	dir := t.TempDir()
	s := &Service{DataDir: dir}
	post := func(ct string, body []byte, hdr map[string]string) (int, *jsonx.Object) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/api/voice-notes", bytes.NewReader(body))
		if ct != "" {
			r.Header.Set("Content-Type", ct)
		}
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		if err := s.uploadVoiceNote(w, r, body, false); err != nil {
			t.Fatalf("deferred: %v", err)
		}
		v, err := jsonx.Parse(w.Body.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		o, _ := jsonx.AsObject(v)
		return w.Code, o
	}
	if code, o := post("audio/mp4", nil, nil); code != 400 || o.Val("error") != "No audio in request body" {
		t.Fatalf("empty: %d %v", code, o)
	}
	mp3 := []byte("ID3-not-really")
	code, o := post("", mp3, map[string]string{"X-Alma-Filename": "a%2Fb%20c.MP3"})
	name := "attachment-" + hash16(mp3) + ".mp3"
	if code != 200 || o.Val("url") != marker+name || o.Val("mediaType") != "audio/mpeg" || o.Val("size") != float64(len(mp3)) {
		t.Fatalf("mp3: %d %s", code, jsonx.MarshalString(o))
	}
	if b, err := os.ReadFile(filepath.Join(dir, "gallery_cache", name)); err != nil || !bytes.Equal(b, mp3) {
		t.Fatalf("stored: %q %v", b, err)
	}
	// A WAV is analysed from its own bytes, whatever a converter makes of it.
	code, o = post("audio/x-wav", testWav(1, 8000, false), nil)
	if code != 200 || o.Val("durationMs") != float64(1000) {
		t.Fatalf("wav: %d %s", code, jsonx.MarshalString(o))
	}
	// Defers: a body over the route's limit, repeated name headers.
	r := httptest.NewRequest(http.MethodPost, "/api/voice-notes", nil)
	r.Header.Add("X-Alma-Filename", "a.mp3")
	r.Header.Add("X-Alma-Filename", "b.mp3")
	if err := s.uploadVoiceNote(httptest.NewRecorder(), r, mp3, false); err == nil {
		t.Fatal("repeated header served")
	}
	if err := s.uploadVoiceNote(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", nil), make([]byte, VoiceLimit+1), false); err == nil {
		t.Fatal("over 25mb served")
	}
}

func TestJsRound(t *testing.T) {
	for in, want := range map[float64]float64{0.49999999999999994: 0, 0.5: 1, 2.5: 3, -2.5: -2, -0.4: 0, -0.6: -1, 1234.5: 1235} {
		if got := jsRound(in); got != want {
			t.Errorf("Math.round(%v) = %v, want %v", in, got, want)
		}
	}
}

// TestNormalizeVoiceRaw: normalizeVoiceNote on a client's metadata.voice.
func TestNormalizeVoiceRaw(t *testing.T) {
	big := make([]any, 5000)
	for i := range big {
		big[i] = 1.0
	}
	for _, c := range []struct {
		name, in, want, why string
	}{
		{"plain", `{"url":"/api/gallery/cache/v.m4a","mediaType":"audio/mp4","durationMs":4210.6,"waveform":[0.5,2,-1,"x",null,0.33333]}`,
			`{"url":"/api/gallery/cache/v.m4a","mediaType":"audio/mp4","durationMs":4211,"waveform":[0.5,1,0,0,0,0.333]}`, ""},
		{"localhost", `{"url":"http://LOCALHOST:24001/api/gallery/cache/v.m4a?t=1#x","mediaType":" Audio/X-M4A ;codecs=aac"}`,
			`{"url":"/api/gallery/cache/v.m4a","mediaType":"audio/x-m4a","durationMs":0,"waveform":[]}`, ""},
		{"loopback https", `{"url":"https://127.0.0.1/api/gallery/cache/v.wav","mediaType":"audio/wav","durationMs":-5,"waveform":{}}`,
			`{"url":"/api/gallery/cache/v.wav","mediaType":"audio/wav","durationMs":0,"waveform":[]}`, ""},
		{"long", `{"url":"/api/gallery/cache/v.ogg","mediaType":"audio/ogg","durationMs":99e9,"waveform":"x"}`,
			`{"url":"/api/gallery/cache/v.ogg","mediaType":"audio/ogg","durationMs":1800000,"waveform":[]}`, ""},
		{"duration string", `{"url":"/api/gallery/cache/v.mp3","mediaType":"audio/mpeg","durationMs":"5"}`,
			`{"url":"/api/gallery/cache/v.mp3","mediaType":"audio/mpeg","durationMs":0,"waveform":[]}`, ""},
		{"other host", `{"url":"http://example.com/api/gallery/cache/v.m4a","mediaType":"audio/mp4"}`, "", ""},
		{"newline", `{"url":"http://localhost/api/gallery/cache/v.m4a?\n","mediaType":"audio/mp4"}`, "", ""},
		{"traversal", `{"url":"/api/gallery/cache/a..b","mediaType":"audio/mp4"}`, "", ""},
		{"dir", `{"url":"/api/gallery/cache/a/b.m4a","mediaType":"audio/mp4"}`, "", ""},
		{"image", `{"url":"/api/gallery/cache/v.png","mediaType":"image/png"}`, "", ""},
		{"no type", `{"url":"/api/gallery/cache/v.m4a"}`, "", ""},
		{"array", `[1]`, "", ""},
		{"null", `null`, "", ""},
		{"string", `"/api/gallery/cache/v.m4a"`, "", ""},
		{"long url", `{"url":"/api/gallery/cache/v.m4a?` + strings.Repeat("a", 600) + `","mediaType":"audio/mp4"}`, "", ""},
		{"unicode url", `{"url":"/api/gallery/cache/v.m4a?é","mediaType":"audio/mp4"}`, "", "voice url not ASCII"},
		{"unicode type", `{"url":"/api/gallery/cache/v.m4a","mediaType":"audio/mp4\u212a"}`, "", "voice media type not ASCII"},
	} {
		v, err := jsonx.Parse([]byte(c.in))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		got, why := NormalizeVoiceRaw(v)
		if why != c.why {
			t.Errorf("%s: why %q, want %q", c.name, why, c.why)
			continue
		}
		s := ""
		if got != nil {
			s = string(jsonx.Marshal(got))
		}
		if s != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, s, c.want)
		}
	}
	o := jsonx.NewObject()
	o.Set("url", "/api/gallery/cache/v.m4a")
	o.Set("mediaType", "audio/mp4")
	o.Set("waveform", big)
	got, _ := NormalizeVoiceRaw(o)
	if wf, _ := got.Val("waveform").([]any); len(wf) != waveformBars || wf[0] != 1.0 {
		t.Fatalf("downsample: %v", got.Val("waveform"))
	}
}

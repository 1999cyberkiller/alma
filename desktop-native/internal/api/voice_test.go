package api

import (
	"encoding/json"
	"testing"
)

func TestVoiceDecode(t *testing.T) {
	var m Message
	if err := json.Unmarshal([]byte(`{"id":"m1","threadId":"t","message":{"id":"m1","role":"user","parts":[]},
		"metadata":{"voice":{"url":"/api/gallery/cache/attachment-ab.m4a","mediaType":"audio/mp4","durationMs":4210.4,"waveform":[0.1,1.5,-2,0.5]}}}`), &m); err != nil {
		t.Fatal(err)
	}
	v, ok := m.Voice()
	if !ok {
		t.Fatal("voice not decoded")
	}
	if v.URL != "/api/gallery/cache/attachment-ab.m4a" || v.MediaType != "audio/mp4" || v.DurationMs != 4210 {
		t.Fatalf("got %+v", v)
	}
	want := []float64{0.1, 1, 0, 0.5}
	for i, w := range want {
		if v.Waveform[i] != w {
			t.Fatalf("waveform %v, want %v", v.Waveform, want)
		}
	}
	if v.Ext() != ".m4a" {
		t.Fatalf("ext %q", v.Ext())
	}
}

func TestVoiceDecodeEdges(t *testing.T) {
	long := make([]float64, 100)
	for i := range long {
		long[i] = 0.5
	}
	lb, _ := json.Marshal(long)
	cases := []struct {
		name, raw string
		ok        bool
		url, ext  string
		n         int
	}{
		{"legacy loopback", `{"url":"http://localhost:24001/api/gallery/cache/a.wav","mediaType":"audio/wav"}`, true, "/api/gallery/cache/a.wav", ".wav", 0},
		{"no url", `{"mediaType":"audio/mp4","durationMs":10}`, false, "", "", 0},
		{"not an object", `"x"`, false, "", "", 0},
		{"clipped waveform", `{"url":"/api/gallery/cache/b.mp3","mediaType":"audio/mpeg","waveform":` + string(lb) + `}`, true, "/api/gallery/cache/b.mp3", ".mp3", 64},
		{"type from url", `{"url":"/api/gallery/cache/c.wav","durationMs":"bad","waveform":["x",null]}`, true, "/api/gallery/cache/c.wav", ".wav", 2},
	}
	for _, c := range cases {
		v, ok := DecodeVoice(json.RawMessage(c.raw))
		if ok != c.ok {
			t.Fatalf("%s: ok=%v", c.name, ok)
		}
		if !ok {
			continue
		}
		if v.URL != c.url || v.Ext() != c.ext || len(v.Waveform) != c.n || v.DurationMs != 0 && c.name == "type from url" {
			t.Fatalf("%s: got %+v ext %s", c.name, v, v.Ext())
		}
	}
	// metadata nested in the UI message (message.metadata) counts too.
	var m Message
	if err := json.Unmarshal([]byte(`{"id":"m2","message":{"id":"m2","role":"assistant","parts":[],"metadata":{"voice":{"url":"/api/gallery/cache/d.m4a"}}}}`), &m); err != nil {
		t.Fatal(err)
	}
	if v, ok := m.Voice(); !ok || v.URL != "/api/gallery/cache/d.m4a" {
		t.Fatalf("nested: %+v %v", v, ok)
	}
}

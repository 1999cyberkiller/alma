package api

import "testing"

// The Web UI open by a LAN address: the server names an uploaded image
// http://localhost:24001/…, which in that browser is nothing
// (Discord: doraemon).
func TestOwnInTheBrowser(t *testing.T) {
	old := inBrowser
	t.Cleanup(func() { inBrowser = old })
	c := NewClient("http://192.168.1.5:24001")
	const up = "http://localhost:24001/api/gallery/cache/upload-1.jpg"

	inBrowser = true
	for u, want := range map[string]string{
		up: "http://192.168.1.5:24001/api/gallery/cache/upload-1.jpg",
		"http://192.168.1.5:24001/api/gallery/cache/a.jpg": "http://192.168.1.5:24001/api/gallery/cache/a.jpg",
		"/api/gallery/cache/a.jpg":                         "http://192.168.1.5:24001/api/gallery/cache/a.jpg",
		"http://localhost:5173/index.html":                 "http://localhost:5173/index.html",
		"https://example.com/api/x":                        "https://example.com/api/x",
	} {
		if got := c.Own(u); got != want {
			t.Errorf("Own(%s) = %s, want %s", u, got, want)
		}
	}

	inBrowser = false
	if got := NewClient("http://127.0.0.1:24001").Own(up); got != up {
		t.Errorf("the desktop app's own server: %s", got)
	}
}

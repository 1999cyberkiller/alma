package nupdate

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// GitHub out of reach (many users in China): the notes, translations
// included, come from release-notes.json beside the feed, so a Chinese UI
// no longer shows the feed's English (Discord: 光明). A list that lags the
// feed gives way to GitHub, and stands in when GitHub fails too.
func TestNotesBesideTheFeed(t *testing.T) {
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()
	mux.HandleFunc("/latest-mac.yml", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("version: 0.4.880\nproduct: astra-app-native\nfiles:\n  - url: astra-app-0.4.880-mac-arm64.zip\n    sha512: x\n    size: 1\nreleaseNotes: |\n  - feed in English\n"))
	})
	zh := func(en, cn string) string {
		return en + "\\n\\n<details lang=\\\"zh-CN\\\">\\n<summary>中文</summary>\\n\\n" + cn + "\\n\\n</details>\\n"
	}
	list := `[{"tag_name":"v0.4.880","body":"` + zh("- c", "- 丙") + `"},{"tag_name":"v0.4.879","body":"` + zh("- b", "- 乙") + `"},{"tag_name":"v0.4.878","body":"- installed"}]`
	mux.HandleFunc("/release-notes.json", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(list)) })
	githubUp := false
	mux.HandleFunc("/releases", func(w http.ResponseWriter, r *http.Request) {
		if !githubUp {
			http.Error(w, "unreachable", http.StatusBadGateway)
			return
		}
		w.Write([]byte(`[{"tag_name":"v0.4.880","body":"- c from GitHub"},{"tag_name":"v0.4.879","body":"- b from GitHub"}]`))
	})

	cfg := &Config{URL: srv.URL + "/", Channel: "latest", Product: "astra-app-native", Version: "0.4.878", GOOS: "darwin", GOARCH: "arm64"}
	u := &Updater{Config: cfg, NotesBesideFeed: true, NotesURL: srv.URL + "/releases", Language: func() string { return "zh" }}
	up, err := u.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if want := "## 0.4.880\n\n- 丙\n\n## 0.4.879\n\n- 乙"; up.Notes != want {
		t.Fatalf("notes beside the feed =\n%s\nwant\n%s", up.Notes, want)
	}

	// The list has not caught up with the feed: GitHub answers.
	list = `[{"tag_name":"v0.4.879","body":"` + zh("- b", "- 乙") + `"}]`
	githubUp = true
	if up, err = u.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if want := "## 0.4.880\n\n- c from GitHub\n\n## 0.4.879\n\n- b from GitHub"; up.Notes != want {
		t.Fatalf("notes from GitHub =\n%s\nwant\n%s", up.Notes, want)
	}

	// Neither has it: the lagging list, under the feed's own notes.
	githubUp = false
	if up, err = u.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(up.Notes, "- feed in English") || !strings.HasSuffix(up.Notes, "## 0.4.879\n\n- 乙") {
		t.Fatalf("notes from the lagging list = %q", up.Notes)
	}

	// Off, the list beside the feed is not read.
	u.NotesBesideFeed = false
	list = `[{"tag_name":"v0.4.880","body":"- beside"}]`
	githubUp = true
	if up, err = u.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(up.Notes, "beside") {
		t.Fatalf("notes read the list with NotesBesideFeed off: %q", up.Notes)
	}
}

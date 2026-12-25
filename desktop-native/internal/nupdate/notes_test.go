package nupdate

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMergeNotesSpansEveryVersionSinceTheInstalledOne(t *testing.T) {
	rels := []release{
		{TagName: "v0.4.880", Body: "## 0.4.880\r\n\r\n- c"},
		{TagName: "v0.4.879", Body: "- b"}, // no heading of its own
		{TagName: "v0.4.878", Body: "## 0.4.878\n\n- a"},
		{TagName: "v0.4.877", Body: "## 0.4.877\n\n- installed"},
		{TagName: "v0.4.881", Body: "## 0.4.881\n\n- newer than offered"},
		{TagName: "v0.4.879-beta.1", Body: "- beta", Prerelease: true},
		{TagName: "v0.4.879", Body: "- duplicate"},
	}
	got := mergeNotes(rels, "0.4.877", "0.4.880", "en")
	want := "## 0.4.880\n\n- c\n\n## 0.4.879\n\n- b\n\n## 0.4.878\n\n- a"
	if got != want {
		t.Fatalf("mergeNotes =\n%s\nwant\n%s", got, want)
	}
}

func TestCheckShowsNotesSinceInstalledVersion(t *testing.T) {
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()
	mux.HandleFunc("/latest-mac.yml", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("version: 0.4.880\nproduct: astra-app-native\nfiles:\n  - url: astra-app-0.4.880-mac-arm64.zip\n    sha512: x\n    size: 1\nreleaseNotes: |\n  ## 0.4.880\n\n  - feed\n"))
	})
	releases := `[{"tag_name":"v0.4.879","body":"## 0.4.879\n\n- b"},{"tag_name":"v0.4.878","body":"- a"}]`
	mux.HandleFunc("/releases", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(releases)) })

	cfg := &Config{URL: srv.URL + "/", Channel: "latest", Product: "astra-app-native", Version: "0.4.877", GOOS: "darwin", GOARCH: "arm64"}
	u := &Updater{Config: cfg, NotesURL: srv.URL + "/releases"}
	up, err := u.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// The releases list has not caught up with the feed yet: the feed's own
	// notes stay on top.
	if !strings.HasPrefix(up.Notes, "## 0.4.880") || !strings.Contains(up.Notes, "## 0.4.879\n\n- b") || !strings.Contains(up.Notes, "## 0.4.878\n\n- a") {
		t.Fatalf("notes = %q", up.Notes)
	}

	// The list unreachable: the feed's notes alone.
	u.NotesURL = srv.URL + "/missing"
	up, err = u.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(up.Notes) != "## 0.4.880\n\n- feed" {
		t.Fatalf("fallback notes = %q", up.Notes)
	}
}

const testAtom = `<?xml version="1.0" encoding="UTF-8"?>
<feed xmlns="http://www.w3.org/2005/Atom">
  <entry>
    <id>tag:github.com,2008:Repository/1109049119/v0.4.880</id>
    <content type="html">&lt;h2&gt;Bug Fixes&lt;/h2&gt;
&lt;ul&gt;
&lt;li&gt;Fixed &lt;strong&gt;Settings → Projects&lt;/strong&gt; showing a raw &lt;code&gt;&amp;lt;name&amp;gt;&lt;/code&gt; tag.&lt;/li&gt;
&lt;li&gt;a2&lt;/li&gt;
&lt;/ul&gt;</content>
  </entry>
  <entry>
    <id>tag:github.com,2008:Repository/1109049119/v0.4.879</id>
    <content type="html">&lt;h2&gt;0.4.879&lt;/h2&gt;
&lt;h3&gt;Features&lt;/h3&gt;
&lt;ul&gt;
&lt;li&gt;b&lt;/li&gt;
&lt;/ul&gt;</content>
  </entry>
</feed>`

// The API refusing (its 60 an hour per address, shared behind a proxy) left
// a check several versions behind with the feed's own notes only: the Atom
// feed stands in, and the list read last stands in for both.
func TestNotesFallBackToAtomThenCache(t *testing.T) {
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()
	mux.HandleFunc("/latest-mac.yml", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("version: 0.4.880\nproduct: astra-app-native\nfiles:\n  - url: astra-app-0.4.880-mac-arm64.zip\n    sha512: x\n    size: 1\nreleaseNotes: |\n  - feed\n"))
	})
	mux.HandleFunc("/releases", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "rate limit exceeded", http.StatusForbidden)
	})
	atomUp := true
	mux.HandleFunc("/releases.atom", func(w http.ResponseWriter, r *http.Request) {
		if !atomUp {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		w.Write([]byte(testAtom))
	})

	cfg := &Config{URL: srv.URL + "/", Channel: "latest", Product: "astra-app-native", Version: "0.4.878", GOOS: "darwin", GOARCH: "arm64"}
	u := &Updater{Config: cfg, NotesURL: srv.URL + "/releases", NotesFeedURL: srv.URL + "/releases.atom", CacheDir: t.TempDir()}
	up, err := u.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := "## 0.4.880\n\n## Bug Fixes\n\n- Fixed **Settings → Projects** showing a raw `<name>` tag.\n- a2\n\n## 0.4.879\n\n### Features\n\n- b"
	if up.Notes != want {
		t.Fatalf("notes from the Atom feed =\n%s\nwant\n%s", up.Notes, want)
	}

	atomUp = false
	up, err = u.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if up.Notes != want {
		t.Fatalf("notes from the cache =\n%s\nwant\n%s", up.Notes, want)
	}
}

// The release body publish-platform.yml writes: English, then each
// translation folded under a <details> named by its summary.
const localizedBody = "## Features\n- Added **update scheduling**.\n\n" +
	"<details lang=\"zh-CN\">\n<summary>中文</summary>\n\n## 新功能\n- 新增**更新计划**。\n\n</details>\n\n" +
	"<details lang=\"ja\">\n<summary>日本語</summary>\n\n## 新機能\n- **更新スケジュール**を追加。\n\n</details>\n"

func TestLocalizeNotesPicksTheUILanguage(t *testing.T) {
	for _, tc := range []struct{ lang, want string }{
		{"zh", "## 新功能\n- 新增**更新计划**。"},
		{"ja", "## 新機能\n- **更新スケジュール**を追加。"},
		{"en", "## Features\n- Added **update scheduling**."},
		{"", "## Features\n- Added **update scheduling**."},
		{"fr", "## Features\n- Added **update scheduling**."},
	} {
		if got := localizeNotes(localizedBody, tc.lang); got != tc.want {
			t.Errorf("localizeNotes(%q) =\n%s\nwant\n%s", tc.lang, got, tc.want)
		}
	}

	// A release with only one translation, and one from before
	// translations: English for the rest.
	zhOnly := "- a\r\n\r\n<details>\r\n<summary>中文</summary>\r\n\r\n- 甲\r\n</details>"
	if got := localizeNotes(zhOnly, "ja"); got != "- a" {
		t.Errorf("ja without a ja section = %q", got)
	}
	if got := localizeNotes(zhOnly, "zh"); got != "- 甲" {
		t.Errorf("zh = %q", got)
	}
	if got := localizeNotes("## Fixes\n\n- old", "zh"); got != "## Fixes\n\n- old" {
		t.Errorf("old release = %q", got)
	}
	// An empty translation is no translation.
	if got := localizeNotes("- a\n\n<details><summary>中文</summary>\n\n</details>", "zh"); got != "- a" {
		t.Errorf("empty zh section = %q", got)
	}
	// A <details> that belongs to the notes themselves stays in every
	// language's English.
	own := "- a\n\n<details>\n<summary>Full log</summary>\n\n- x\n</details>"
	if got := localizeNotes(own, "zh"); got != own {
		t.Errorf("notes' own details = %q", got)
	}
	// The lang attribute names a section whose summary isn't a known name.
	if got := localizeNotes("- a\n\n<details lang=\"ja\"><summary>JP</summary>\n\n- あ\n</details>", "ja"); got != "- あ" {
		t.Errorf("lang attribute = %q", got)
	}
}

// GitHub's Atom feed renders the same body with bare <details> and
// <summary> (attributes dropped, as in releases.atom today).
const localizedAtom = `<?xml version="1.0" encoding="UTF-8"?>
<feed xmlns="http://www.w3.org/2005/Atom">
  <entry>
    <id>tag:github.com,2008:Repository/1109049119/v0.4.880</id>
    <content type="html">&lt;h2&gt;Features&lt;/h2&gt;
&lt;ul&gt;
&lt;li&gt;Added &lt;strong&gt;update scheduling&lt;/strong&gt;.&lt;/li&gt;
&lt;li&gt;Fixed &lt;code&gt;&amp;lt;name&amp;gt;&lt;/code&gt;.&lt;/li&gt;
&lt;/ul&gt;
&lt;details&gt;
&lt;summary&gt;中文&lt;/summary&gt;
&lt;h2&gt;新功能&lt;/h2&gt;
&lt;ul&gt;
&lt;li&gt;新增&lt;strong&gt;更新计划&lt;/strong&gt;。&lt;/li&gt;
&lt;li&gt;修复 &lt;code&gt;&amp;lt;name&amp;gt;&lt;/code&gt;。&lt;/li&gt;
&lt;/ul&gt;
&lt;/details&gt;
&lt;details&gt;
&lt;summary&gt;日本語&lt;/summary&gt;
&lt;h2&gt;新機能&lt;/h2&gt;
&lt;ul&gt;
&lt;li&gt;&lt;strong&gt;更新スケジュール&lt;/strong&gt;を追加。&lt;/li&gt;
&lt;/ul&gt;
&lt;/details&gt;</content>
  </entry>
</feed>`

func TestAtomNotesKeepTheirTranslations(t *testing.T) {
	rels, err := decodeReleasesAtom(strings.NewReader(localizedAtom))
	if err != nil {
		t.Fatal(err)
	}
	if len(rels) != 1 {
		t.Fatalf("releases = %d", len(rels))
	}
	for _, tc := range []struct{ lang, want string }{
		{"en", "## Features\n\n- Added **update scheduling**.\n- Fixed `<name>`."},
		{"zh", "## 新功能\n\n- 新增**更新计划**。\n- 修复 `<name>`。"},
		{"ja", "## 新機能\n\n- **更新スケジュール**を追加。"},
	} {
		if got := localizeNotes(rels[0].Body, tc.lang); got != tc.want {
			t.Errorf("atom %s =\n%q\nwant\n%q", tc.lang, got, tc.want)
		}
	}
}

// An update several versions ahead spans releases from before the
// translations and after: each in the UI language where it has one.
func TestMergeNotesAcrossTranslatedAndOldReleases(t *testing.T) {
	rels := []release{
		{TagName: "v0.4.882", Body: localizedBody},
		{TagName: "v0.4.881", Body: "## Bug Fixes\n- old fix"},
		{TagName: "v0.4.880", Body: "## 0.4.880\n\n- en\n\n<details>\n<summary>中文</summary>\n\n- 中\n</details>"},
	}
	got := mergeNotes(rels, "0.4.879", "0.4.882", "zh")
	want := "## 0.4.882\n\n## 新功能\n- 新增**更新计划**。\n\n## 0.4.881\n\n## Bug Fixes\n- old fix\n\n## 0.4.880\n\n- 中"
	if got != want {
		t.Fatalf("zh =\n%s\nwant\n%s", got, want)
	}
	got = mergeNotes(rels, "0.4.879", "0.4.882", "ja")
	want = "## 0.4.882\n\n## 新機能\n- **更新スケジュール**を追加。\n\n## 0.4.881\n\n## Bug Fixes\n- old fix\n\n## 0.4.880\n\n- en"
	if got != want {
		t.Fatalf("ja =\n%s\nwant\n%s", got, want)
	}
	got = mergeNotes(rels, "0.4.879", "0.4.882", "en")
	want = "## 0.4.882\n\n## Features\n- Added **update scheduling**.\n\n## 0.4.881\n\n## Bug Fixes\n- old fix\n\n## 0.4.880\n\n- en"
	if got != want {
		t.Fatalf("en =\n%s\nwant\n%s", got, want)
	}
}

// Check reads the language as it stands, through the API and the Atom feed.
func TestCheckShowsNotesInTheUILanguage(t *testing.T) {
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()
	mux.HandleFunc("/latest-mac.yml", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("version: 0.4.880\nproduct: astra-app-native\nfiles:\n  - url: astra-app-0.4.880-mac-arm64.zip\n    sha512: x\n    size: 1\nreleaseNotes: |\n  ## Features\n  - feed\n"))
	})
	body, _ := json.Marshal(localizedBody)
	mux.HandleFunc("/releases", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"tag_name":"v0.4.880","body":` + string(body) + `}]`))
	})
	mux.HandleFunc("/releases.atom", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(localizedAtom)) })

	lang := "zh"
	cfg := &Config{URL: srv.URL + "/", Channel: "latest", Product: "astra-app-native", Version: "0.4.879", GOOS: "darwin", GOARCH: "arm64"}
	u := &Updater{Config: cfg, NotesURL: srv.URL + "/releases", NotesFeedURL: srv.URL + "/releases.atom", Language: func() string { return lang }}
	for _, tc := range []struct{ url, lang, want string }{
		{"/releases", "zh", "新增**更新计划**。"},
		{"/releases", "ja", "**更新スケジュール**を追加。"},
		{"/releases", "en", "Added **update scheduling**."},
		{"/missing", "zh", "新增**更新计划**。"}, // the Atom feed stands in
		{"/missing", "ja", "**更新スケジュール**を追加。"},
	} {
		u.NotesURL, lang = srv.URL+tc.url, tc.lang
		up, err := u.Check(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(up.Notes, tc.want) || strings.Contains(up.Notes, "<details") || strings.Contains(up.Notes, "<summary") {
			t.Errorf("%s %s notes = %q", tc.url, tc.lang, up.Notes)
		}
		if tc.lang != "en" && strings.Contains(up.Notes, "update scheduling") {
			t.Errorf("%s %s notes keep the English: %q", tc.url, tc.lang, up.Notes)
		}
	}
}

package macnotify

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/store"
)

// ── a minimal bplist00 writer (writeBinaryPlist in the Node test) ──

type kv struct {
	k string
	v any
}

// dict keeps key order, as a JS object literal does.
type dict []kv

func writeBinaryPlist(root any) []byte {
	var objects [][]byte
	ref := func(n int) []byte { b := make([]byte, 2); binary.BigEndian.PutUint16(b, uint16(n)); return b }
	lenMarker := func(kind byte, n int) []byte {
		if n < 15 {
			return []byte{kind<<4 | byte(n)}
		}
		b := []byte{kind<<4 | 0x0f, 0x11, 0, 0}
		binary.BigEndian.PutUint16(b[2:], uint16(n))
		return b
	}
	var add func(v any) int
	add = func(v any) int {
		i := len(objects)
		objects = append(objects, nil)
		var out []byte
		switch v := v.(type) {
		case bool:
			out = []byte{0x08}
			if v {
				out = []byte{0x09}
			}
		case int:
			out = make([]byte, 9)
			out[0] = 0x13
			binary.BigEndian.PutUint64(out[1:], uint64(int64(v)))
		case time.Time:
			out = make([]byte, 9)
			out[0] = 0x33
			binary.BigEndian.PutUint64(out[1:], math.Float64bits(float64(v.UnixMilli())/1000-macEpoch))
		case string:
			ascii := true
			for _, r := range v {
				if r > 0x7f {
					ascii = false
				}
			}
			if ascii {
				out = append(lenMarker(0x5, len(v)), v...)
			} else {
				u := utf16.Encode([]rune(v))
				out = lenMarker(0x6, len(u))
				for _, c := range u {
					out = binary.BigEndian.AppendUint16(out, c)
				}
			}
		case []any:
			refs := make([]int, len(v))
			for j, e := range v {
				refs[j] = add(e)
			}
			out = lenMarker(0xa, len(refs))
			for _, r := range refs {
				out = append(out, ref(r)...)
			}
		case dict:
			kr := make([]int, len(v))
			for j, e := range v {
				kr[j] = add(e.k)
			}
			vr := make([]int, len(v))
			for j, e := range v {
				vr[j] = add(e.v)
			}
			out = lenMarker(0xd, len(v))
			for _, r := range append(kr, vr...) {
				out = append(out, ref(r)...)
			}
		default:
			panic(fmt.Sprintf("writeBinaryPlist: %T", v))
		}
		objects[i] = out
		return i
	}
	top := add(root)
	buf := []byte("bplist00")
	offsets := make([]int, len(objects))
	for i, o := range objects {
		offsets[i] = len(buf)
		buf = append(buf, o...)
	}
	tableAt := len(buf)
	for _, o := range offsets {
		buf = binary.BigEndian.AppendUint32(buf, uint32(o))
	}
	trailer := make([]byte, 32)
	trailer[6] = 4
	trailer[7] = 2
	binary.BigEndian.PutUint64(trailer[8:], uint64(len(objects)))
	binary.BigEndian.PutUint64(trailer[16:], uint64(top))
	binary.BigEndian.PutUint64(trailer[24:], uint64(tableAt))
	return append(buf, trailer...)
}

var defaultDate = time.Date(2026, 11, 4, 9, 30, 0, 0, time.UTC)

func record(app string, req dict) []byte {
	return writeBinaryPlist(dict{{"app", app}, {"date", defaultDate}, {"req", req}, {"uuid", "x"}, {"styl", 1}, {"srce", []any{"a", "b"}}})
}

func TestParseBinaryPlist(t *testing.T) {
	d := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	long := ""
	for i := 0; i < 40; i++ {
		long += "y"
	}
	v, err := ParseBinaryPlist(writeBinaryPlist(dict{
		{"s", "hello"}, {"u", "Grüße 你好 👋"}, {"n", 42}, {"neg", -7}, {"t", true}, {"f", false},
		{"d", d}, {"a", []any{"x", 1}}, {"long", long},
	}))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"s": "hello", "u": "Grüße 你好 👋", "n": 42.0, "neg": -7.0, "t": true, "f": false, "d": d, "a": []any{"x", 1.0}, "long": long}
	if !reflect.DeepEqual(v, want) {
		t.Fatalf("got %#v\nwant %#v", v, want)
	}
	if got := v.(map[string]any)["d"].(time.Time).Format("2006-01-02T15:04:05.000Z"); got != "2026-01-02T03:04:05.000Z" {
		t.Fatal(got)
	}
}

func TestParseBinaryPlistRejects(t *testing.T) {
	xml := []byte(fmt.Sprintf("%-64s", `<?xml version="1.0"?><plist></plist>`))
	if _, err := ParseBinaryPlist(xml); err == nil {
		t.Fatal("xml parsed")
	}
	if _, err := ParseBinaryPlist([]byte("bplist00")); err == nil {
		t.Fatal("short parsed")
	}
	bad := writeBinaryPlist(dict{{"a", "b"}})
	binary.BigEndian.PutUint64(bad[len(bad)-16:], 99) // top object out of range
	if _, err := ParseBinaryPlist(bad); err == nil {
		t.Fatal("bad top parsed")
	}
	// A table offset past the end, and a self-referencing array: errors, not panics.
	past := writeBinaryPlist(dict{{"a", "b"}})
	at := int(binary.BigEndian.Uint64(past[len(past)-8:]))
	binary.BigEndian.PutUint32(past[at:], 0xfffffff0)
	if _, err := ParseBinaryPlist(past); err == nil {
		t.Fatal("offset past end parsed")
	}
	loop := writeBinaryPlist([]any{"x"})
	at = int(binary.BigEndian.Uint64(loop[len(loop)-8:]))
	arr := int(binary.BigEndian.Uint32(loop[at:]))
	loop[arr+1], loop[arr+2] = 0, 0 // the array's element is itself
	if _, err := ParseBinaryPlist(loop); err == nil {
		t.Fatal("cycle parsed")
	}
}

// Apple's own writer (plutil), where there is one.
func TestParseBinaryPlistPlutil(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("plutil is macOS")
	}
	if _, err := os.Stat("/usr/bin/plutil"); err != nil {
		t.Skip("no plutil")
	}
	file := filepath.Join(t.TempDir(), "p.plist")
	xml := `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>app</key><string>com.tinyspeck.slackmacgap</string><key>date</key><real>784000000.5</real><key>req</key><dict><key>titl</key><string>Amy — #general</string><key>body</key><string>Lunch at 12? 🍜</string></dict><key>big</key><integer>5000000000</integer></dict></plist>`
	if err := os.WriteFile(file, []byte(xml), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("/usr/bin/plutil", "-convert", "binary1", file).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	b, _ := os.ReadFile(file)
	v, err := ParseBinaryPlist(b)
	if err != nil {
		t.Fatal(err)
	}
	m := v.(map[string]any)
	req := m["req"].(map[string]any)
	if m["app"] != "com.tinyspeck.slackmacgap" || m["date"] != 784000000.5 || m["big"] != 5000000000.0 ||
		req["titl"] != "Amy — #general" || req["body"] != "Lunch at 12? 🍜" {
		t.Fatalf("%#v", m)
	}
}

func TestDecodeRecord(t *testing.T) {
	n, ok := DecodeRecord(7, "com.tinyspeck.slackmacgap", record("com.tinyspeck.slackmacgap", dict{{"titl", "Amy"}, {"subt", "#general"}, {"body", "Lunch?"}}))
	if !ok {
		t.Fatal("not decoded")
	}
	want := Notification{RecID: 7, BundleID: "com.tinyspeck.slackmacgap", App: "Slack", Title: "Amy", Subtitle: "#general", Body: "Lunch?", DeliveredAt: defaultDate}
	if !reflect.DeepEqual(n, want) {
		t.Fatalf("%+v", n)
	}
	if _, ok := DecodeRecord(1, "x", record("com.x.app", dict{{"titl", "  "}})); ok {
		t.Fatal("blank decoded")
	}
	if _, ok := DecodeRecord(1, "x", []byte("nope")); ok {
		t.Fatal("garbage decoded")
	}
	// No app in the record: the row's bundle id.
	n, ok = DecodeRecord(2, "com.Example.CoolApp", writeBinaryPlist(dict{{"req", dict{{"body", "hi"}}}}))
	if !ok || n.BundleID != "com.example.coolapp" || n.App != "Coolapp" || !n.DeliveredAt.IsZero() {
		t.Fatalf("%+v", n)
	}
}

func TestApps(t *testing.T) {
	if AppName("com.apple.MobileSMS") != "Messages" || AppName("com.example.coolapp") != "Coolapp" || AppName("_system_center_:x") != "X" {
		t.Fatal(AppName("com.apple.MobileSMS"), AppName("com.example.coolapp"))
	}
	for _, c := range []struct {
		id    string
		muted []string
		want  bool
	}{
		{"me.cyberkiller1999.astra.desk", nil, true},
		{"com.apple.screentime.notifications", nil, true},
		{"com.tinyspeck.slackmacgap", nil, false},
		{"com.tinyspeck.slackmacgap", []string{"COM.tinyspeck.slackmacgap"}, true},
	} {
		if got := IsSkippedApp(c.id, c.muted); got != c.want {
			t.Errorf("IsSkippedApp(%q, %v) = %v", c.id, c.muted, got)
		}
	}
}

func nt(recID int64, bundleID, title, body string) Notification {
	return Notification{RecID: recID, BundleID: bundleID, App: AppName(bundleID), Title: title, Body: body}
}

func TestBatching(t *testing.T) {
	batches := BatchByApp([]Notification{nt(3, "a.slack", "c", ""), nt(1, "a.slack", "a", ""), nt(2, "b.mail", "m", ""), nt(4, "a.slack", "d", "")}, 2)
	var got [][]string
	for _, b := range batches {
		row := []string{b.BundleID}
		for _, i := range b.Items {
			row = append(row, i.Title)
		}
		got = append(got, row)
	}
	if !reflect.DeepEqual(got, [][]string{{"a.slack", "c", "d"}, {"b.mail", "m"}}) {
		t.Fatal(got)
	}

	s, text, key := BatchText(Batch{BundleID: "x", App: "X", Items: []Notification{nt(1, "x", "Amy", "Lunch?")}})
	if s != "Amy" || text != "Lunch?" || key != "x:amy" {
		t.Fatal(s, text, key)
	}
	bob := nt(2, "x", "Bob", "CI red")
	bob.Subtitle = "#eng"
	s, text, key = BatchText(Batch{BundleID: "x", App: "X", Items: []Notification{nt(1, "x", "Amy", "Lunch?"), bob}})
	if s != "2 notifications" || text != "- Amy: Lunch?\n- Bob (#eng): CI red" || key != "x" {
		t.Fatalf("%q %q %q", s, text, key)
	}
	// Title only, and a subtitle equal to the title.
	same := nt(3, "x", "Amy", "")
	same.Subtitle = "Amy"
	_, text, _ = BatchText(Batch{BundleID: "x", Items: []Notification{same, nt(4, "x", "Amy", "hi")}})
	if text != "- Amy\n- Amy: hi" {
		t.Fatalf("%q", text)
	}

	// One chat keeps one key however many notifications a batch holds.
	keys := map[string]bool{}
	for k := 1; k <= 3; k++ {
		var items []Notification
		for i := 0; i < k; i++ {
			items = append(items, nt(int64(i+1), "com.tencent.xinwechat", "Amy", fmt.Sprintf("m%d", i)))
		}
		_, _, key := BatchText(Batch{BundleID: "com.tencent.xinwechat", App: "WeChat", Items: items})
		keys[key] = true
	}
	if !reflect.DeepEqual(keys, map[string]bool{"com.tencent.xinwechat:amy": true}) {
		t.Fatal(keys)
	}
}

// ── the watcher ──

type fakeRow struct {
	recID  int64
	bundle string
	data   []byte
}

type rig struct {
	w        *Watcher
	rows     *[]fakeRow
	batches  *[]Batch
	statuses *[]string
	enabled  *bool
	muted    *[]string
	touch    func(string)
	seen     *int
}

func setup(t *testing.T, initial []fakeRow) rig {
	dir := t.TempDir()
	db := filepath.Join(dir, "db")
	if err := os.WriteFile(db, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	rows := append([]fakeRow(nil), initial...)
	var batches []Batch
	var statuses []string
	enabled := true
	var muted []string
	seen := 0
	r := rig{rows: &rows, batches: &batches, statuses: &statuses, enabled: &enabled, muted: &muted, seen: &seen}
	reader := func(file string, after *int64) (ReadResult, error) {
		if _, err := os.Stat(file); err != nil {
			return ReadResult{}, err
		}
		var res ReadResult
		counts := map[string]int{}
		var order []string
		for _, row := range rows {
			res.MaxRecID = max(res.MaxRecID, row.recID)
			if counts[row.bundle] == 0 {
				order = append(order, row.bundle)
			}
			counts[row.bundle]++
			if after != nil && row.recID > *after {
				res.Rows = append(res.Rows, Row{RecID: row.recID, BundleID: row.bundle, Data: row.data})
			}
		}
		if after == nil {
			for _, b := range order {
				res.Apps = append(res.Apps, AppCount{BundleID: b, Count: counts[b]})
			}
		}
		return res, nil
	}
	r.w = &Watcher{
		Enabled:  func() bool { return enabled },
		Muted:    func() []string { return muted },
		OnBatch:  func(b Batch) { batches = append(batches, b) },
		OnStatus: func(s string) { statuses = append(statuses, s) },
		OnSeen:   func() { seen++ },
		WorkDir:  filepath.Join(dir, "work"),
		Reader:   reader,
		DBPaths:  []string{db},
		GOOS:     "darwin",
	}
	tick := time.Now().Truncate(time.Second)
	r.touch = func(v string) {
		if err := os.WriteFile(db, []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
		tick = tick.Add(time.Second)
		if err := os.Chtimes(db, tick, tick); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func slack(id int64, body string) fakeRow {
	return fakeRow{id, "com.tinyspeck.slackmacgap", record("com.tinyspeck.slackmacgap", dict{{"titl", "Amy"}, {"body", body}})}
}

func bodies(b Batch) []string {
	var out []string
	for _, n := range b.Items {
		out = append(out, n.Body)
	}
	return out
}

func TestWatcherHistoryThenNew(t *testing.T) {
	r := setup(t, []fakeRow{slack(1, "old")})
	r.w.Poll()
	if r.w.Status() != StatusOK || len(*r.batches) != 0 {
		t.Fatal(r.w.Status(), *r.batches)
	}
	*r.rows = append(*r.rows, slack(2, "new one"), slack(3, "another"),
		fakeRow{4, "me.cyberkiller1999.astra.desk", record("me.cyberkiller1999.astra.desk", dict{{"titl", "Alma"}, {"body", "its own"}})})
	r.w.Poll() // unchanged file: not read again
	if len(*r.batches) != 0 {
		t.Fatal("read an unchanged file")
	}
	r.touch("v2")
	r.w.Poll()
	if len(*r.batches) != 1 || !reflect.DeepEqual(bodies((*r.batches)[0]), []string{"new one", "another"}) {
		t.Fatalf("%+v", *r.batches)
	}
	apps := r.w.SeenApps(30)
	if len(apps) != 1 || apps[0].BundleID != "com.tinyspeck.slackmacgap" || apps[0].App != "Slack" || apps[0].Count != 2 || apps[0].LastAt == "" {
		t.Fatalf("%+v", apps)
	}
	if *r.statuses == nil || (*r.statuses)[0] != StatusOK || len(*r.statuses) != 1 {
		t.Fatal(*r.statuses)
	}
	info := r.w.Info()
	if s, _ := info.Get("status"); s != StatusOK {
		t.Fatal(info)
	}
}

func TestWatcherSeedsApps(t *testing.T) {
	r := setup(t, []fakeRow{
		slack(1, "old"),
		{2, "com.tencent.xinWeChat", record("com.tencent.xinWeChat", dict{{"titl", "A"}, {"body", "b"}})},
		{3, "com.apple.controlcenter", record("com.apple.controlcenter", dict{{"titl", "x"}, {"body", "y"}})},
	})
	r.w.Poll()
	if len(*r.batches) != 0 || *r.seen != 1 {
		t.Fatal(*r.batches, *r.seen)
	}
	var got [][2]any
	for _, a := range r.w.SeenApps(30) {
		got = append(got, [2]any{a.BundleID, a.Count})
	}
	if !reflect.DeepEqual(got, [][2]any{{"com.tinyspeck.slackmacgap", 0}, {"com.tencent.xinwechat", 0}}) {
		t.Fatal(got)
	}
	*r.rows = append(*r.rows, slack(4, "new one"))
	r.touch("v2")
	r.w.Poll()
	apps := r.w.SeenApps(30)
	if len(apps) != 2 || apps[0].App != "Slack" || apps[0].Count != 1 {
		t.Fatalf("%+v", apps)
	}
}

func TestWatcherMuted(t *testing.T) {
	r := setup(t, []fakeRow{slack(1, "old")})
	r.w.Poll()
	*r.muted = []string{"com.tinyspeck.slackmacgap"}
	*r.rows = append(*r.rows, slack(2, "muted"))
	r.touch("v2")
	r.w.Poll()
	if len(*r.batches) != 0 {
		t.Fatal(*r.batches)
	}
	if a := r.w.SeenApps(30); a[0].App != "Slack" || a[0].Count != 1 {
		t.Fatalf("%+v", a)
	}
}

func TestWatcherOffStartsOver(t *testing.T) {
	r := setup(t, []fakeRow{slack(1, "old")})
	r.w.Poll()
	*r.enabled = false
	*r.rows = append(*r.rows, slack(2, "while off"))
	r.touch("v2")
	r.w.Poll()
	if r.w.Status() != StatusOff {
		t.Fatal(r.w.Status())
	}
	*r.enabled = true
	r.w.Poll()
	if len(*r.batches) != 0 {
		t.Fatal(*r.batches)
	}
	*r.rows = append(*r.rows, slack(3, "after"))
	r.touch("v3")
	r.w.Poll()
	if len(*r.batches) != 1 || !reflect.DeepEqual(bodies((*r.batches)[0]), []string{"after"}) {
		t.Fatalf("%+v", *r.batches)
	}
}

func TestWatcherNeedsAccess(t *testing.T) {
	r := setup(t, nil)
	blocked := &Watcher{
		Enabled: func() bool { return true },
		OnBatch: func(Batch) {},
		WorkDir: filepath.Join(t.TempDir(), "work2"),
		Reader: func(string, *int64) (ReadResult, error) {
			return ReadResult{}, fmt.Errorf("open: %w", fs.ErrPermission)
		},
		DBPaths: r.w.DBPaths,
		GOOS:    "darwin",
	}
	blocked.Poll()
	if blocked.Status() != StatusNeedsAccess {
		t.Fatal(blocked.Status())
	}
	r.w.Poll()
	if !reflect.DeepEqual(*r.statuses, []string{StatusOK}) {
		t.Fatal(*r.statuses)
	}
	// Another failure is an error, with its message.
	b2 := &Watcher{Enabled: blocked.Enabled, OnBatch: blocked.OnBatch, WorkDir: blocked.WorkDir, DBPaths: blocked.DBPaths, GOOS: "darwin",
		Reader: func(string, *int64) (ReadResult, error) { return ReadResult{}, errors.New("malformed") }}
	b2.Poll()
	if b2.Status() != StatusError || b2.Err() != "malformed" {
		t.Fatal(b2.Status(), b2.Err())
	}
}

func TestWatcherOffMac(t *testing.T) {
	w := &Watcher{
		Enabled: func() bool { return true },
		OnBatch: func(Batch) {},
		WorkDir: t.TempDir(),
		Reader:  func(string, *int64) (ReadResult, error) { return ReadResult{}, nil },
		GOOS:    "linux",
	}
	w.Poll()
	if w.Status() != StatusUnsupported {
		t.Fatal(w.Status())
	}
	// No database anywhere on a Mac: unsupported too.
	w2 := &Watcher{Enabled: w.Enabled, OnBatch: w.OnBatch, WorkDir: w.WorkDir, Reader: w.Reader, DBPaths: []string{filepath.Join(t.TempDir(), "nope", "db")}, GOOS: "darwin"}
	w2.Poll()
	if w2.Status() != StatusUnsupported {
		t.Fatal(w2.Status())
	}
}

// The reader the app uses, on a database laid out like Notification Center's,
// through the copy (db + db-wal) the watcher reads.
func TestSQLiteReader(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "db")
	db, err := store.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`CREATE TABLE app (app_id INTEGER PRIMARY KEY, identifier VARCHAR)`,
		`CREATE TABLE record (rec_id INTEGER PRIMARY KEY, app_id INTEGER, data BLOB)`,
		`INSERT INTO app VALUES (1, 'com.tinyspeck.slackmacgap'), (2, 'com.tencent.xinwechat'), (3, NULL)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	ins := func(id, app int64, data any) {
		if _, err := db.Exec(`INSERT INTO record VALUES (?, ?, ?)`, id, app, data); err != nil {
			t.Fatal(err)
		}
	}
	ins(1, 1, slack(1, "old").data)
	ins(2, 2, record("com.tencent.xinwechat", dict{{"titl", "A"}, {"body", "b"}}))
	ins(3, 1, slack(3, "old 2").data)
	ins(4, 3, []byte("x"))

	var batches []Batch
	w := &Watcher{
		Enabled: func() bool { return true },
		OnBatch: func(b Batch) { batches = append(batches, b) },
		WorkDir: filepath.Join(dir, "work"),
		Reader:  SQLiteReader(store.Open),
		DBPaths: []string{src},
		GOOS:    "darwin",
	}
	w.Poll()
	if w.Status() != StatusOK {
		t.Fatal(w.Status(), w.Err())
	}
	var ids []string
	for _, a := range w.SeenApps(30) {
		ids = append(ids, a.BundleID)
	}
	if !reflect.DeepEqual(ids, []string{"com.tinyspeck.slackmacgap", "com.tencent.xinwechat"}) {
		t.Fatal(ids)
	}
	ins(5, 1, slack(5, "new").data)
	ins(6, 2, "text, not a blob")
	ins(7, 2, record("com.tencent.xinwechat", dict{{"titl", "A"}, {"body", "c"}}))
	w.Poll()
	if w.Status() != StatusOK {
		t.Fatal(w.Status(), w.Err())
	}
	sort.Slice(batches, func(i, j int) bool { return batches[i].BundleID < batches[j].BundleID })
	// com.tencent… sorts before com.tinyspeck…
	if len(batches) != 2 || !reflect.DeepEqual(bodies(batches[0]), []string{"c"}) || !reflect.DeepEqual(bodies(batches[1]), []string{"new"}) {
		t.Fatalf("%+v", batches)
	}

	// The reader on its own: the cursor, and the max of the copy.
	res, err := SQLiteReader(store.Open)(filepath.Join(dir, "work", "notifications.db"), ptr(int64(5)))
	if err != nil || res.MaxRecID != 7 || len(res.Rows) != 1 || res.Rows[0].RecID != 7 {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := SQLiteReader(store.Open)(filepath.Join(dir, "missing.db"), nil); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
}

func ptr[T any](v T) *T { return &v }

func TestFilterBatch(t *testing.T) {
	n := func(id int64, title, body, sub string) Notification {
		return Notification{RecID: id, BundleID: "feishu", App: "Feishu", Title: title, Body: body, Subtitle: sub}
	}
	b := Batch{BundleID: "feishu", App: "Feishu", Items: []Notification{
		n(1, "项目周会群", "张三: 下午三点开会", ""), n(2, "李四", "在吗", ""), n(3, "闲聊群", "Boss：今晚上线", ""), n(4, "Other", "hi", "Release Team"),
	}}
	ids := func(x Batch) []int64 {
		var out []int64
		for _, i := range x.Items {
			out = append(out, i.RecID)
		}
		return out
	}
	for _, c := range []struct {
		ignore, only []string
		want         []int64
	}{
		{nil, nil, []int64{1, 2, 3, 4}},
		{[]string{"  "}, []string{""}, []int64{1, 2, 3, 4}},
		{[]string{"闲聊"}, nil, []int64{1, 2, 4}},
		{[]string{"张三", "release"}, nil, []int64{2, 3}},
		{nil, []string{"boss", "李四"}, []int64{2, 3}},
		{[]string{"闲聊群"}, []string{"boss", "李四"}, []int64{2}},
	} {
		if got := ids(FilterBatch(b, c.ignore, c.only)); !reflect.DeepEqual(got, c.want) {
			t.Errorf("ignore %q only %q: %v, want %v", c.ignore, c.only, got, c.want)
		}
	}
	mid := Batch{Items: []Notification{n(5, "Chat", "会议: 张三 也来", "")}}
	if got := ids(FilterBatch(mid, []string{"张三"}, nil)); !reflect.DeepEqual(got, []int64{5}) {
		t.Errorf("sender read past the start of the body: %v", got)
	}
}

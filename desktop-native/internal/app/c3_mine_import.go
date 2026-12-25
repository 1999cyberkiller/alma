package app

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"unicode/utf16"
)

// Minesweeper best times from the Electron app: MinesweeperWindow kept
// them in localStorage alma-minesweeper-best-times, which Chromium stores
// in {userData}/Local Storage/leveldb. When the native file
// (gwmScoresFile) does not exist yet, the times are read once from there
// and written to it, so a record set in Electron survives the switch.
//
// This is a read-only LevelDB reader, just enough for that one key: the
// write-ahead logs (*.log) and the sorted tables (*.ldb, *.sst; blocks
// raw or Snappy-compressed). The newest sequence number wins; a deletion
// means no times.

const c3MineLSKey = "alma-minesweeper-best-times"

// c3MineLSDir is the Electron profile's localStorage (app.getPath
// ('userData') of the "alma" package); tests point it elsewhere.
var c3MineLSDir = func() string {
	d, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(d, "astra-app", "Local Storage", "leveldb")
}

var c3MineImportOnce sync.Once

// c3MineScoresDefault is the real scores file: only it imports, so tests
// that point gwmScoresFile elsewhere never read a real profile.
var c3MineScoresDefault = gwmScoresFile

// c3MineImport returns the Electron best times as JSON, and writes them to
// path, when path does not exist; nil when there is nothing to import.
// It runs once per process.
func c3MineImport(path string) []byte {
	if path == "" || path != c3MineScoresDefault() {
		return nil
	}
	var out []byte
	c3MineImportOnce.Do(func() { out = c3MineImportFrom(c3MineLSDir(), path) })
	return out
}

func c3MineImportFrom(dir, path string) []byte {
	if dir == "" || path == "" {
		return nil
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		return nil
	}
	v, ok := c3LSRead(dir, c3MineLSKey)
	if !ok {
		return nil
	}
	var got map[string]gwmBestTime
	if json.Unmarshal([]byte(v), &got) != nil || len(got) == 0 {
		return nil
	}
	raw := []byte(v)
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	_ = os.WriteFile(path, raw, 0o644)
	return raw
}

// c3LSEntry is one version of a key.
type c3LSEntry struct {
	seq     uint64
	deleted bool
	origin  string
	value   []byte
}

// c3LSRead finds localStorage key in any origin of the leveldb at dir,
// preferring the packaged app's file:// origin.
func c3LSRead(dir, key string) (string, bool) {
	files, _ := os.ReadDir(dir)
	suffix := []byte("\x00\x01" + key)
	best := map[string]c3LSEntry{}
	add := func(userKey []byte, seq uint64, deleted bool, value []byte) {
		if len(userKey) < 1 || userKey[0] != '_' || !bytes.HasSuffix(userKey, suffix) {
			return
		}
		origin := string(userKey[1 : len(userKey)-len(suffix)])
		if e, ok := best[origin]; ok && e.seq >= seq {
			return
		}
		best[origin] = c3LSEntry{seq: seq, deleted: deleted, origin: origin, value: append([]byte{}, value...)}
	}
	for _, f := range files {
		name := f.Name()
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		switch filepath.Ext(name) {
		case ".log":
			c3LDBLog(raw, add)
		case ".ldb", ".sst":
			c3LDBTable(raw, add)
		}
	}
	var live []c3LSEntry
	for _, e := range best {
		if !e.deleted {
			live = append(live, e)
		}
	}
	if len(live) == 0 {
		return "", false
	}
	sort.Slice(live, func(i, j int) bool {
		fi, fj := strings.HasPrefix(live[i].origin, "file://"), strings.HasPrefix(live[j].origin, "file://")
		if fi != fj {
			return fi
		}
		return live[i].seq > live[j].seq
	})
	return c3LSValue(live[0].value)
}

// c3LSValue decodes Chromium's localStorage value: a 0 byte then UTF-16LE,
// or a 1 byte then Latin-1.
func c3LSValue(v []byte) (string, bool) {
	if len(v) == 0 {
		return "", false
	}
	switch v[0] {
	case 0:
		v = v[1:]
		u := make([]uint16, len(v)/2)
		for i := range u {
			u[i] = binary.LittleEndian.Uint16(v[2*i:])
		}
		return string(utf16.Decode(u)), true
	case 1:
		r := make([]rune, len(v)-1)
		for i, b := range v[1:] {
			r[i] = rune(b)
		}
		return string(r), true
	}
	return "", false
}

type c3LDBAdd func(userKey []byte, seq uint64, deleted bool, value []byte)

func c3Uvarint(b []byte) (uint64, []byte, bool) {
	v, n := binary.Uvarint(b)
	if n <= 0 {
		return 0, nil, false
	}
	return v, b[n:], true
}

func c3VarBytes(b []byte) ([]byte, []byte, bool) {
	n, rest, ok := c3Uvarint(b)
	if !ok || uint64(len(rest)) < n {
		return nil, nil, false
	}
	return rest[:n], rest[n:], true
}

// c3LDBLog reads a write-ahead log: 32 KiB blocks of fragments, each
// record a write batch.
func c3LDBLog(raw []byte, add c3LDBAdd) {
	const block = 32768
	var rec []byte
	for off := 0; off+7 <= len(raw); {
		if left := block - off%block; left < 7 {
			off += left
			continue
		}
		n := int(binary.LittleEndian.Uint16(raw[off+4:]))
		typ := raw[off+6]
		if off+7+n > len(raw) {
			return
		}
		frag := raw[off+7 : off+7+n]
		off += 7 + n
		switch typ {
		case 1: // full
			c3LDBBatch(frag, add)
			rec = nil
		case 2: // first
			rec = append([]byte{}, frag...)
		case 3: // middle
			rec = append(rec, frag...)
		case 4: // last
			c3LDBBatch(append(rec, frag...), add)
			rec = nil
		default: // zero padding at the end of a block
			if n == 0 {
				off += block - off%block
			}
		}
	}
}

func c3LDBBatch(b []byte, add c3LDBAdd) {
	if len(b) < 12 {
		return
	}
	seq := binary.LittleEndian.Uint64(b)
	count := binary.LittleEndian.Uint32(b[8:])
	b = b[12:]
	for i := uint32(0); i < count && len(b) > 0; i++ {
		tag := b[0]
		var key, val []byte
		var ok bool
		if key, b, ok = c3VarBytes(b[1:]); !ok {
			return
		}
		if tag == 1 {
			if val, b, ok = c3VarBytes(b); !ok {
				return
			}
		}
		add(key, seq+uint64(i), tag != 1, val)
	}
}

// c3LDBTable reads a sorted table through its index block.
func c3LDBTable(raw []byte, add c3LDBAdd) {
	if len(raw) < 48 || binary.LittleEndian.Uint64(raw[len(raw)-8:]) != 0xdb4775248b80fb57 {
		return
	}
	foot := raw[len(raw)-48:]
	var ok bool
	if _, foot, ok = c3Uvarint(foot); !ok { // metaindex offset
		return
	}
	if _, foot, ok = c3Uvarint(foot); !ok { // metaindex size
		return
	}
	io, foot, ok := c3Uvarint(foot)
	if !ok {
		return
	}
	is, _, ok := c3Uvarint(foot)
	if !ok {
		return
	}
	index, ok := c3LDBBlock(raw, io, is)
	if !ok {
		return
	}
	c3LDBEntries(index, func(_, h []byte) {
		o, h, ok := c3Uvarint(h)
		if !ok {
			return
		}
		s, _, ok := c3Uvarint(h)
		if !ok {
			return
		}
		data, ok := c3LDBBlock(raw, o, s)
		if !ok {
			return
		}
		c3LDBEntries(data, func(k, v []byte) {
			if len(k) < 8 {
				return
			}
			tail := binary.LittleEndian.Uint64(k[len(k)-8:])
			add(k[:len(k)-8], tail>>8, tail&0xff != 1, v)
		})
	})
}

// c3LDBBlock is a block's contents, uncompressed.
func c3LDBBlock(raw []byte, off, size uint64) ([]byte, bool) {
	if off+size+5 > uint64(len(raw)) {
		return nil, false
	}
	b := raw[off : off+size]
	switch raw[off+size] {
	case 0:
		return b, true
	case 1:
		return c3Snappy(b)
	}
	return nil, false
}

// c3LDBEntries walks a block's prefix-compressed entries.
func c3LDBEntries(b []byte, fn func(k, v []byte)) {
	if len(b) < 4 {
		return
	}
	nr := binary.LittleEndian.Uint32(b[len(b)-4:])
	end := len(b) - 4 - 4*int(nr)
	if end < 0 {
		return
	}
	b = b[:end]
	var key []byte
	for len(b) > 0 {
		shared, rest, ok := c3Uvarint(b)
		if !ok {
			return
		}
		unshared, rest, ok := c3Uvarint(rest)
		if !ok {
			return
		}
		vlen, rest, ok := c3Uvarint(rest)
		if !ok || shared > uint64(len(key)) || unshared+vlen > uint64(len(rest)) {
			return
		}
		key = append(key[:shared], rest[:unshared]...)
		fn(key, rest[unshared:unshared+vlen])
		b = rest[unshared+vlen:]
	}
}

// c3Snappy decodes a Snappy block.
func c3Snappy(src []byte) ([]byte, bool) {
	n, src, ok := c3Uvarint(src)
	if !ok || n > 64<<20 {
		return nil, false
	}
	dst := make([]byte, 0, n)
	for len(src) > 0 {
		tag := src[0]
		src = src[1:]
		switch tag & 3 {
		case 0: // literal
			l := int(tag >> 2)
			if l >= 60 {
				nb := l - 59
				if len(src) < nb {
					return nil, false
				}
				l = 0
				for i := 0; i < nb; i++ {
					l |= int(src[i]) << (8 * i)
				}
				src = src[nb:]
			}
			l++
			if len(src) < l {
				return nil, false
			}
			dst = append(dst, src[:l]...)
			src = src[l:]
			continue
		}
		var l, off int
		switch tag & 3 {
		case 1:
			if len(src) < 1 {
				return nil, false
			}
			l = 4 + int(tag>>2&7)
			off = int(tag&0xe0)<<3 | int(src[0])
			src = src[1:]
		case 2:
			if len(src) < 2 {
				return nil, false
			}
			l = 1 + int(tag>>2)
			off = int(binary.LittleEndian.Uint16(src))
			src = src[2:]
		case 3:
			if len(src) < 4 {
				return nil, false
			}
			l = 1 + int(tag>>2)
			off = int(binary.LittleEndian.Uint32(src))
			src = src[4:]
		}
		if off <= 0 || off > len(dst) {
			return nil, false
		}
		for i := 0; i < l; i++ { // copies may overlap
			dst = append(dst, dst[len(dst)-off])
		}
	}
	return dst, uint64(len(dst)) == n
}

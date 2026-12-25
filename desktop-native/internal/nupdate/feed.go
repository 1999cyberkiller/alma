// Package nupdate is the native app's auto-updater. It reads the same kind
// of feed electron-updater reads for the Electron app (an electron-builder
// `latest-mac.yml`: version, files with sha512 and size, release notes),
// by default on the Electron app's own channel ("latest": latest-mac.yml,
// latest.yml, latest-linux.yml), so installed Electron apps update to the
// native one (see z1_latest.go). Every native feed also carries `product:
// astra-app-native`, and a feed without it (an Electron build's) is refused.
//
// Install downloads the platform's zip, checks its size and sha512 against
// the feed, unpacks it next to the installed app, checks the new app
// (macOS: a valid code signature from the same team, the same bundle
// identifier, the feed's version) and leaves a helper process waiting for
// the app to exit, which then swaps the new app in, and opens it again
// when Relaunch asked for that. See PACKAGING.md.
package nupdate

import (
	"bufio"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Product is the `product:` every native feed carries.
const Product = "astra-app-native"

// DefaultChannel is the channel native builds use unless the packager or
// ALMA_UPDATE_CHANNEL names another.
const DefaultChannel = "latest"

// DefaultURL is where feeds and artifacts are published. Astra has no feed
// yet: a build updates itself only when it was packaged with -feed-url
// (Alma's feed, https://updates.alma.now/, would turn it back into Alma).
const DefaultURL = ""

// File is one artifact of a feed.
type File struct {
	URL    string
	SHA512 string // base64 of the SHA-512 digest, as electron-builder writes it
	Size   int64
}

// Feed is an electron-builder update feed (latest-mac.yml and friends),
// with the native app's product marker.
type Feed struct {
	Version      string
	Product      string
	Files        []File
	Path         string
	SHA512       string
	ReleaseDate  string
	ReleaseNotes string
}

// ParseFeed reads the subset of YAML that electron-builder writes for a
// feed: top-level scalars (plain, quoted, or | / > block scalars) and the
// `files:` list of url/sha512/size maps.
func ParseFeed(text string) (*Feed, error) {
	f := &Feed{}
	lines := splitLines(text)
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		if line[0] == ' ' || line[0] == '\t' || line[0] == '-' {
			return nil, fmt.Errorf("feed line %d: unexpected indentation", i+1)
		}
		key, rest, ok := strings.Cut(line, ":")
		if !ok {
			return nil, fmt.Errorf("feed line %d: no key", i+1)
		}
		key = strings.TrimSpace(key)
		rest = strings.TrimSpace(rest)
		if key == "files" && rest == "" {
			var files []File
			var cur *File
			for i+1 < len(lines) {
				next := lines[i+1]
				t := strings.TrimSpace(next)
				if t == "" {
					i++
					continue
				}
				if next[0] != ' ' && next[0] != '-' {
					break
				}
				i++
				if strings.HasPrefix(t, "- ") || t == "-" {
					files = append(files, File{})
					cur = &files[len(files)-1]
					t = strings.TrimSpace(strings.TrimPrefix(t, "-"))
					if t == "" {
						continue
					}
				}
				if cur == nil {
					return nil, fmt.Errorf("feed line %d: files entry outside a list item", i+1)
				}
				k, v, ok := strings.Cut(t, ":")
				if !ok {
					return nil, fmt.Errorf("feed line %d: no key", i+1)
				}
				v = unquote(strings.TrimSpace(v))
				switch strings.TrimSpace(k) {
				case "url":
					cur.URL = v
				case "sha512":
					cur.SHA512 = v
				case "size":
					n, err := strconv.ParseInt(v, 10, 64)
					if err != nil {
						return nil, fmt.Errorf("feed line %d: size %q", i+1, v)
					}
					cur.Size = n
				}
			}
			f.Files = files
			continue
		}
		var val string
		if rest == "|" || rest == "|-" || rest == "|+" || rest == ">" || rest == ">-" || rest == ">+" {
			var block []string
			for i+1 < len(lines) {
				next := lines[i+1]
				if strings.TrimSpace(next) != "" && next[0] != ' ' && next[0] != '\t' {
					break
				}
				block = append(block, next)
				i++
			}
			val = blockScalar(block, rest)
		} else {
			val = unquote(rest)
		}
		switch key {
		case "version":
			f.Version = val
		case "product":
			f.Product = val
		case "path":
			f.Path = val
		case "sha512":
			f.SHA512 = val
		case "releaseDate":
			f.ReleaseDate = val
		case "releaseNotes":
			f.ReleaseNotes = val
		}
	}
	if f.Version == "" {
		return nil, errors.New("feed has no version")
	}
	return f, nil
}

func splitLines(s string) []string {
	var out []string
	sc := bufio.NewScanner(strings.NewReader(s))
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	for sc.Scan() {
		out = append(out, strings.TrimRight(sc.Text(), "\r"))
	}
	return out
}

// blockScalar joins the lines of a | or > scalar without their common
// indentation; | keeps line breaks, > folds them into spaces.
func blockScalar(lines []string, style string) string {
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	indent := -1
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		n := len(l) - len(strings.TrimLeft(l, " \t"))
		if indent < 0 || n < indent {
			indent = n
		}
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		if len(l) >= indent && indent > 0 {
			out[i] = l[indent:]
		} else {
			out[i] = strings.TrimSpace(l)
		}
	}
	sep := "\n"
	if strings.HasPrefix(style, ">") {
		sep = " "
	}
	s := strings.Join(out, sep)
	if !strings.HasSuffix(style, "-") && s != "" && sep == "\n" {
		s += "\n"
	}
	return s
}

func unquote(v string) string {
	if len(v) >= 2 {
		switch {
		case v[0] == '\'' && v[len(v)-1] == '\'':
			return strings.ReplaceAll(v[1:len(v)-1], "''", "'")
		case v[0] == '"' && v[len(v)-1] == '"':
			if s, err := strconv.Unquote(v); err == nil {
				return s
			}
			return v[1 : len(v)-1]
		}
	}
	// A trailing comment.
	if i := strings.Index(v, " #"); i >= 0 {
		v = strings.TrimSpace(v[:i])
	}
	return v
}

// quote writes a scalar as electron-builder does: plain when that is
// unambiguous, else single-quoted.
func quote(s string) string {
	if s == "" {
		return "''"
	}
	plain := true
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./+=", r)) {
			plain = false
			break
		}
	}
	if plain && !strings.ContainsAny(s[:1], "-+=") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// Marshal writes the feed in electron-builder's layout, which
// electron-updater-style readers (and scripts/verify-release-feed.ts) parse.
func (f *Feed) Marshal() []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "version: %s\n", quote(f.Version))
	if f.Product != "" {
		fmt.Fprintf(&b, "product: %s\n", quote(f.Product))
	}
	b.WriteString("files:\n")
	for _, file := range f.Files {
		fmt.Fprintf(&b, "  - url: %s\n    sha512: %s\n    size: %d\n", quote(file.URL), quote(file.SHA512), file.Size)
	}
	if f.Path != "" {
		fmt.Fprintf(&b, "path: %s\nsha512: %s\n", quote(f.Path), quote(f.SHA512))
	}
	if f.ReleaseDate != "" {
		fmt.Fprintf(&b, "releaseDate: %s\n", "'"+f.ReleaseDate+"'")
	}
	if notes := strings.TrimRight(f.ReleaseNotes, "\n"); notes != "" {
		b.WriteString("releaseNotes: |\n")
		for _, l := range strings.Split(notes, "\n") {
			if l == "" {
				b.WriteString("\n")
			} else {
				b.WriteString("  " + l + "\n")
			}
		}
	}
	return []byte(b.String())
}

// Compare compares versions as semver: numeric dot parts, and a version
// with a prerelease (1.2.0-beta.1) before the same version without one.
// It returns -1, 0 or 1.
func Compare(a, b string) int {
	a, b = strings.TrimPrefix(a, "v"), strings.TrimPrefix(b, "v")
	a, _, _ = strings.Cut(a, "+")
	b, _, _ = strings.Cut(b, "+")
	ac, apre, _ := strings.Cut(a, "-")
	bc, bpre, _ := strings.Cut(b, "-")
	if c := compareParts(ac, bc, true); c != 0 {
		return c
	}
	switch {
	case apre == "" && bpre == "":
		return 0
	case apre == "":
		return 1
	case bpre == "":
		return -1
	}
	return compareParts(apre, bpre, false)
}

func compareParts(a, b string, numeric bool) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < max(len(as), len(bs)); i++ {
		var x, y string
		if i < len(as) {
			x = as[i]
		}
		if i < len(bs) {
			y = bs[i]
		}
		if x == y {
			continue
		}
		xn, xerr := strconv.Atoi(x)
		yn, yerr := strconv.Atoi(y)
		if numeric && x == "" {
			xn, xerr = 0, nil
		}
		if numeric && y == "" {
			yn, yerr = 0, nil
		}
		switch {
		case xerr == nil && yerr == nil:
			if xn != yn {
				if xn < yn {
					return -1
				}
				return 1
			}
		case x == "":
			return -1
		case y == "":
			return 1
		case xerr == nil:
			return -1 // numeric identifiers sort before alphanumeric ones
		case yerr == nil:
			return 1
		default:
			return strings.Compare(x, y)
		}
	}
	return 0
}

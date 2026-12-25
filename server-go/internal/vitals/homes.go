package vitals

import (
	"os"
	"runtime"
)

// G308: the two homes Node reads. os.homedir() holds the emotions
// (USERPROFILE on Windows, libuv's order) and fatigueService's STATE_PATH
// joins HOME || USERPROFILE. On Unix both are HOME. ok false defers: an
// empty home, a Windows home that is not a drive path or a UNC path (Node
// would resolve it against its cwd), one long enough for Go's \\?\ paths,
// and ALMA_NODE_WIN_MOOD=1.
func Homes(getenv func(string) string) (emo, fat string, ok bool) {
	if runtime.GOOS != "windows" {
		h := getenv("HOME")
		return h, h, h != ""
	}
	return winHomes(getenv)
}

func winHomes(getenv func(string) string) (emo, fat string, ok bool) {
	if getenv("ALMA_NODE_WIN_MOOD") == "1" {
		return "", "", false
	}
	emo, fat = getenv("USERPROFILE"), getenv("HOME")
	if fat == "" {
		fat = emo
	}
	return emo, fat, WinRooted(emo) && WinRooted(fat)
}

// WinRooted is a drive path (X:\ or X:/) or a UNC path, short enough that
// a file under ~/.config/astra-app stays below 248 bytes.
func WinRooted(d string) bool {
	if len(d) <= 2 || len(d) > 160 {
		return false
	}
	if (d[0] == '\\' || d[0] == '/') && (d[1] == '\\' || d[1] == '/') {
		return true
	}
	c := d[0] | 0x20
	return d[1] == ':' && (d[2] == '\\' || d[2] == '/') && c >= 'a' && c <= 'z'
}

func (s *Service) homes() (emo, fat string, ok bool) {
	if s.Home != nil {
		h := s.Home()
		return h, h, h != ""
	}
	return Homes(os.Getenv)
}

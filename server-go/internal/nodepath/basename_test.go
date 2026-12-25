package nodepath

import "testing"

// Goldens from Node 22.22's path.win32.basename and path.posix.basename.
func TestBasename(t *testing.T) {
	for _, c := range [][3]string{
		{"C:\\Users\\me\\AppData\\Roaming\\astra-app\\attachments\\2026-12-12\\图片-1a2b.png", "图片-1a2b.png", "C:\\Users\\me\\AppData\\Roaming\\astra-app\\attachments\\2026-12-12\\图片-1a2b.png"},
		{"C:/a/b.png", "b.png", "b.png"},
		{"C:\\", "", "C:\\"},
		{"C:", "", "C:"},
		{"C:x", "x", "C:x"},
		{"c:x\\y\\", "y", "c:x\\y\\"},
		{"C:\\a\\\\", "a", "C:\\a\\\\"},
		{"\\\\srv\\share\\pic.jpg", "pic.jpg", "\\\\srv\\share\\pic.jpg"},
		{"\\\\?\\C:\\x\\y.png", "y.png", "\\\\?\\C:\\x\\y.png"},
		{"\\\\.\\pipe\\p", "p", "\\\\.\\pipe\\p"},
		{"a:b", "b", "a:b"},
		{"foo:bar.png", "foo:bar.png", "foo:bar.png"},
		{"dir\\a:b.png", "a:b.png", "dir\\a:b.png"},
		{"/home/u/a.png", "a.png", "a.png"},
		{"/a/b/", "b", "b"},
		{"///", "", ""},
		{"", "", ""},
		{"1:x", "1:x", "1:x"},
		{"\\\\", "", "\\\\"},
		{"x\\", "x", "x\\"},
		{"a/b\\c", "c", "b\\c"},
	} {
		if got := Win32Basename(c[0]); got != c[1] {
			t.Errorf("Win32Basename(%q) = %q, want %q", c[0], got, c[1])
		}
		if got := PosixBasename(c[0]); got != c[2] {
			t.Errorf("PosixBasename(%q) = %q, want %q", c[0], got, c[2])
		}
	}
}

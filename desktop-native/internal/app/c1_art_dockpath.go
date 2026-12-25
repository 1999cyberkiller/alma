package app

// Where the dock's Files tab opens a path a tool or a message gave it.
//
// The Write and Edit tools answer with file_path relative to the
// workspace (relativeToWorkspace), so a file the agent wrote outside it
// comes back as "../../../../Documents/Astra/<day>/<chat>/outputs/x.md".
// Joined to the workspace as text and never cleaned, that path still began
// with the workspace's, so it opened as a workspace file "../../…" and the
// workspace files route refused it: "alma api 403: Access denied"
// (Discord: tangcuyu). Such a path is resolved here: back to a relative
// path when it lands inside the workspace, else to the absolute path, which
// opens through files-abs with the External badge like any other file
// outside the project.

import (
	"os"
	pathpkg "path"
	"strings"
)

// c1ArtHasDotDot is whether p has a ".." segment.
func c1ArtHasDotDot(p string) bool {
	for _, seg := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return true
		}
	}
	return false
}

// c1ArtCleanAbs is an absolute path with '/' separators and its "." and
// "a/.." folded; a UNC path keeps its leading "//".
func c1ArtCleanAbs(p string) string {
	s := strings.ReplaceAll(p, `\`, "/")
	if strings.HasPrefix(s, "//") {
		return "/" + pathpkg.Clean(s[1:])
	}
	return pathpkg.Clean(s)
}

// c1ArtDockPath is raw as the dock opens it: a path inside the workspace
// ws relative to it ('/' separated), any other one absolute. A relative
// path that climbs out of ws is joined to ws; with no ws to join it to it
// is left relative, and the server refuses it rather than guessing.
func c1ArtDockPath(raw, ws string) string {
	p := strings.TrimPrefix(raw, "./")
	if p == "" {
		return ""
	}
	if c1ArtIsAbs(p) {
		if c1ArtHasDotDot(p) {
			p = c1ArtCleanAbs(p)
		}
		if rel, ok := c1ArtRelPath(p, ws); ok && rel != "" {
			return rel
		}
		return p
	}
	if !c1ArtHasDotDot(p) {
		return p
	}
	clean := pathpkg.Clean(strings.ReplaceAll(p, `\`, "/"))
	if clean != ".." && !strings.HasPrefix(clean, "../") {
		return clean // "a/../b": still inside
	}
	base := c1ArtNormSlash(ws)
	if base == "" || !c1ArtIsAbs(base) {
		return clean
	}
	abs := c1ArtCleanAbs(base + "/" + clean)
	if rel, ok := c1ArtRelPath(abs, ws); ok && rel != "" {
		return rel
	}
	return abs
}

// c1ArtShowPath is the preview's path row: a workspace path as it is, an
// absolute one under the home folder from "~".
func c1ArtShowPath(p string) string {
	if !c1ArtIsAbs(p) {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return p
	}
	return c1ArtTildePath(p, home)
}

// c1ArtTildePath is p with home written "~" when p lies under it.
func c1ArtTildePath(p, home string) string {
	if rel, ok := c1ArtRelPath(p, home); ok && rel != "" {
		return "~/" + rel
	}
	return p
}

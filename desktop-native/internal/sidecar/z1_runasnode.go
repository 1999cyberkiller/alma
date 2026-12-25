package sidecar

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Electron Alma registered helpers that run its own executable as Node:
// ELECTRON_RUN_AS_NODE=1 Alma <Resources>/cli/alma-computer-use-mcp.mjs is
// the computer-use MCP server's entry in ~/.config/astra-app/mcp.json. After the
// update the native executable sits at that path: without this, it started
// a second app (and a second server on the same data) for every such
// command. Z1RunAsNode runs the command with the bundled Node instead, the
// script moved to where the native bundle keeps Electron's resources
// (alma-server/resources).

// Z1RunAsNode runs the arguments with the bundled Node when
// ELECTRON_RUN_AS_NODE is set, returning its exit status; handled is false
// otherwise. On macOS and Linux the process becomes Node (it does not
// return).
func Z1RunAsNode(exe string, args []string) (code int, handled bool) {
	if os.Getenv("ELECTRON_RUN_AS_NODE") == "" {
		return 0, false
	}
	os.Unsetenv("ELECTRON_RUN_AS_NODE")
	bundle := BundleDir(exe)
	node := filepath.Join(bundle, "runtime", "node")
	if runtime.GOOS == "windows" {
		node += ".exe"
	}
	node = Z1BundleNode(bundle, node)
	if !isFile(node) {
		fmt.Fprintf(os.Stderr, "Alma: ELECTRON_RUN_AS_NODE: no bundled Node at %s\n", node)
		return 1, true
	}
	return z1ExecNode(node, z1NodeArgs(exe, bundle, args)), true
}

// z1NodeArgs moves arguments under Electron's resources folder
// (Contents/Resources on macOS, resources next to the executable
// elsewhere) that are gone to the same path in the bundle's resources.
func z1NodeArgs(exe, bundle string, args []string) []string {
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	old := filepath.Join(filepath.Dir(exe), "resources")
	if runtime.GOOS == "darwin" {
		old = filepath.Dir(bundle) // Contents/Resources
	}
	out := make([]string, len(args))
	for i, a := range args {
		out[i] = a
		rel, err := filepath.Rel(old, a)
		if err != nil || !filepath.IsAbs(a) || rel == "." || strings.HasPrefix(rel, "..") || exists(a) {
			continue
		}
		if moved := filepath.Join(bundle, "resources", rel); exists(moved) {
			out[i] = moved
		}
	}
	return out
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

package sidecar

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Gd1DataDir is the folder the backend keeps chat_threads.db in: DataDir,
// else the headless server's userData default (electron/headless/
// electron-shim.ts), which on macOS and Windows is the Electron app's own
// userData, so the settings row is the one Electron used.
func Gd1DataDir() string {
	if d := DataDir(); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "astra-app")
	case "windows":
		if v := os.Getenv("APPDATA"); v != "" {
			return filepath.Join(v, "astra-app")
		}
		return filepath.Join(home, "AppData", "Roaming", "astra-app")
	}
	if x := os.Getenv("XDG_DATA_HOME"); x != "" {
		return filepath.Join(x, "astra-app")
	}
	return filepath.Join(home, ".local", "share", "astra-app")
}

// Gd1Node is a Node runtime that can load the backend's better-sqlite3,
// with the script its modules resolve from (createRequire's base).
type Gd1Node struct {
	Name    string
	Require string
	Env     []string
}

// Gd1ResolveNode is the backend's own Node (Resolve): the bundled runtime
// or the development checkout's `node bin/server.mjs`. A launcher without
// a Node and a script (bin/alma-server) has none.
func Gd1ResolveNode() (*Gd1Node, error) {
	l, err := Resolve()
	if err != nil {
		return nil, err
	}
	return gd1NodeOf(l)
}

func gd1NodeOf(l *Launch) (*Gd1Node, error) {
	name, script := l.Name, ""
	if len(l.Args) > 0 {
		script = l.Args[len(l.Args)-1]
	} else {
		// The bundle's Go server runs Node as its child and is handed it in
		// ALMA_NODE_BIN / ALMA_NODE_SERVER: that Node is the one to use.
		// Reading only Args left client-only mode unreadable from 0.4.866 on
		// (alma-releases#561).
		name, script = launchEnv(l.Env, "ALMA_NODE_BIN"), launchEnv(l.Env, "ALMA_NODE_SERVER")
	}
	if name == "" || script == "" {
		return nil, errors.New("the Alma backend launcher has no Node runtime")
	}
	ext := strings.ToLower(filepath.Ext(script))
	if ext != ".mjs" && ext != ".js" && ext != ".cjs" {
		return nil, errors.New("the Alma backend launcher has no Node runtime")
	}
	if abs, err := filepath.Abs(script); err == nil {
		script = abs
	}
	return &Gd1Node{Name: name, Require: script, Env: l.Env}, nil
}

// launchEnv is the value of key in a Launch's KEY=value env list.
func launchEnv(env []string, key string) string {
	for i := len(env) - 1; i >= 0; i-- {
		if v, ok := strings.CutPrefix(env[i], key+"="); ok {
			return v
		}
	}
	return ""
}

package server

// G33a: run_script's sandbox setup (ptcPrepare: the preamble, the API's
// base URL, the `alma` CLI and the working directory) built in Go. With it
// the idle driver's turn no longer borrows Node's block, so its run_script
// runs in Go (turns/native.go) and does not wake Node; a tool the sandbox
// calls that Go does not run natively still goes to Node. While Node is
// up, each turn Node prepares compares Node's setup with Go's ([GoPTC]
// lines).
//
// Kill switch: ALMA_NODE_GEN_PTC=1 (the setup is Node's again: a Node-less
// turn's run_script runs on Node's tool shell).

import (
	"log"
	"os"
	"path/filepath"
	"strconv"
	"sync"

	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/turnprep"
	"github.com/yetone/alma/server-go/internal/turntools"
)

// ptcSetupInGo: the idle driver's turns get Go's run_script setup.
func ptcSetupInGo() bool { return os.Getenv("ALMA_NODE_GEN_PTC") != "1" }

// goPTCSetup is ptcPrepare's answer less workingDirectory (BuildNative
// adds the turn's): nil with why when Go cannot tell what Node's would be.
func (s *Server) goPTCSetup() (*nodebridge.TurnNativePTC, string) {
	// getApiBaseUrl(): ALMA_API_URL, else this.port (ALMA_PORT, the port
	// this server listens on; Node listens on ALMA_LISTEN_PORT).
	getenv := s.nodeGetenvOS()
	api := getenv("ALMA_API_URL")
	if api == "" {
		port := getenv("ALMA_PORT")
		if n, err := strconv.Atoi(port); err != nil || n <= 0 {
			return nil, "no ALMA_PORT"
		}
		api = "http://localhost:" + port
	}
	bin, why := s.almaBin()
	if why != "" {
		return nil, why
	}
	return &nodebridge.TurnNativePTC{Preamble: turntools.PTCPreamble(), APIBaseURL: api, AlmaBin: bin}, ""
}

// almaBin is ptcExecutorTool.ts resolveAlmaBin(undefined): the first of
// ALMA_BIN, <cwd>/bin/alma and the bundle's ../../bin/alma and
// ../../../bin/alma that exists, else 'astra-app'. Node's cwd is this process's.
func (s *Server) almaBin() (string, string) {
	paths, getenv, ok := s.nodePathsOS() // G296: Windows too
	if !ok {
		return "", "no Node bundle path"
	}
	var c []string
	if v := getenv("ALMA_BIN"); v != "" {
		c = append(c, v)
	}
	if wd, err := os.Getwd(); err == nil {
		c = append(c, filepath.Join(wd, "bin", "alma"))
	}
	c = append(c, filepath.Join(paths.Dirname, "..", "..", "bin", "alma"), filepath.Join(paths.Dirname, "..", "..", "..", "bin", "alma"))
	for _, p := range c {
		if fileExists(p) {
			return p, ""
		}
	}
	return "astra-app", ""
}

// defaultWorkspaceRoot is DEFAULT_WORKSPACE_ROOT: APP_ROOT, else Node's cwd.
func (s *Server) defaultWorkspaceRoot() string {
	if r := s.nodeGetenvOS()("APP_ROOT"); r != "" {
		abs, _ := filepath.Abs(r)
		return abs
	}
	wd, _ := os.Getwd()
	return wd
}

// ptcSetupNode is what comparePTCSetup reads of a prepared turn, taken
// before Go adopts its own config into it.
type ptcSetupNode struct {
	ptc          nodebridge.TurnNativePTC
	root, hostID string
}

func ptcSetupOf(p *nodebridge.TurnPrepareResponse) ptcSetupNode {
	n := ptcSetupNode{ptc: *p.NativeTools.RunScript.PTC}
	if p.WorkspacePath != nil {
		n.root = *p.WorkspacePath
	}
	if p.WorkspaceHostID != nil {
		n.hostID = *p.WorkspaceHostID
	}
	return n
}

// comparePTCSetup logs whether Node's run_script setup for a turn it
// prepared is the one Go would build.
func (s *Server) comparePTCSetup(threadID string, n ptcSetupNode) {
	node := &n.ptc
	in := turnprep.NativeInputs{Root: n.root, HostID: n.hostID, DefaultRoot: s.defaultWorkspaceRoot()}
	msg := "setup agrees with Node's"
	goP, why := s.goPTCSetup()
	if goP == nil {
		msg = "Node has a run_script setup, Go none (" + why + ")"
	} else {
		g := *goP
		g.WorkingDirectory = turnprep.PTCWorkingDirectory(in)
		switch {
		case g.Preamble != node.Preamble:
			msg = "setup mismatch: preamble"
		case g.APIBaseURL != node.APIBaseURL:
			msg = "setup mismatch: apiBaseUrl " + g.APIBaseURL + " vs Node's " + node.APIBaseURL
		case g.AlmaBin != node.AlmaBin:
			msg = "setup mismatch: almaBin " + g.AlmaBin + " vs Node's " + node.AlmaBin
		case g.WorkingDirectory != node.WorkingDirectory:
			msg = "setup mismatch: workingDirectory " + g.WorkingDirectory + " vs Node's " + node.WorkingDirectory
		}
	}
	if prev, ok := ptcCompared.Swap(threadID, msg); ok && prev == msg {
		return // said for this thread already
	}
	log.Printf("[GoPTC] thread %s: %s", threadID, msg)
}

// ptcCompared is each thread's last comparePTCSetup outcome.
var ptcCompared sync.Map

package server

// G52 (PLAN.md): hooks.json's app.ready rules are Go's. Go runs them once
// per launch, when the launch stays without Node (lazyBootWork) or when
// Node first starts (nodeMoreEnv), and Node, told so by ALMA_GO_APP_READY=1,
// fires app.ready to the plugins' handlers only. A launch with such a rule
// no longer starts Node for it. A file Go would read otherwise than
// hooksManager (hooks.PlanAppReady) leaves the event to Node, as before.
//
// Kill switch ALMA_NODE_APP_READY=1.

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"sync"

	"github.com/yetone/alma/server-go/internal/hooks"
)

type appReadyState struct {
	plan  sync.Once
	rules []hooks.Rule
	why   string // "": Go's
	fire  sync.Once
}

// appReadyPlan reads hooks.json for app.ready, once per launch.
func (s *Server) appReadyPlan() *appReadyState {
	st := &s.appReady
	st.plan.Do(func() {
		home := s.nodeHome()
		switch {
		case os.Getenv("ALMA_NODE_APP_READY") == "1":
			st.why = "kill switch"
		case home == "":
			st.why = "no HOME"
		default:
			st.rules, st.why = hooks.PlanAppReady(filepath.Join(home, ".config", "astra-app", "hooks.json"))
		}
		if st.why != "" && st.why != "kill switch" {
			log.Printf("[Hooks] app.ready left to Node: %s", st.why)
		}
	})
	return st
}

// appReadyInGo: Go runs hooks.json's app.ready rules this launch.
func (s *Server) appReadyInGo() bool { return s.appReadyPlan().why == "" }

// appReadyFire runs the rules (once; in the background).
func (s *Server) appReadyFire() {
	st := s.appReadyPlan()
	if st.why != "" {
		return
	}
	st.fire.Do(func() {
		if len(st.rules) == 0 {
			return
		}
		version := s.nodeGetenv("ALMA_VERSION")
		if version == "" {
			version = "0.0.0-headless" // the shim's app.getVersion()
		}
		env := append([]string(nil), s.nodeEnv...)
		log.Printf("[Hooks] app.ready: running %d hooks.json rule(s) from Go", len(st.rules))
		go hooks.RunAppReady(context.Background(), st.rules, hooks.AppReadyInput(version), env, log.Printf)
	})
}

// appReadyChildEnv is Node's ALMA_GO_APP_READY: set when Go runs the rules,
// which a Node start makes sure of.
func (s *Server) appReadyChildEnv() []string {
	if !s.appReadyInGo() {
		return nil
	}
	s.appReadyFire()
	return []string{hooks.AppReadyEnv + "=1"}
}

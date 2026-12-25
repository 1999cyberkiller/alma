package server

import (
	"context"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/cron"
	"github.com/yetone/alma/server-go/internal/genreg"
	"github.com/yetone/alma/server-go/internal/herdr"
	"github.com/yetone/alma/server-go/internal/selfupdate"
	"github.com/yetone/alma/server-go/internal/threads"
	"github.com/yetone/alma/server-go/internal/updatehost"
)

// g182Server is a launcher-started server whose services are Go's, on a
// Linux x64 build.
func g182Server(t *testing.T) *Server {
	t.Helper()
	old, oldArch := selfUpdateGOOS, selfUpdateGOARCH
	selfUpdateGOOS, selfUpdateGOARCH = "linux", "amd64"
	t.Cleanup(func() { selfUpdateGOOS, selfUpdateGOARCH = old, oldArch })
	th := &threads.Service{}
	th.EnableControls(&threads.Controls{Gen: &genreg.Registry{}})
	dir := t.TempDir()
	return &Server{
		nodeEnv: []string{"ALMA_VERSION=0.4.1200", "ALMA_SERVER_VERSIONS=" + dir + "/versions", "ALMA_SERVER_HOME=" + dir + "/versions/0.4.1200"},
		herdrRT: &herdr.Runtime{},
		Cron:    &cron.Service{},
		Threads: th,
	}
}

// G182: Go runs the updater for a launcher-started Linux server whose
// herdr, cron and generations are Go's; Node then gets the launcher's
// variables empty and stays asleep for it.
func TestG182SelfUpdateGates(t *testing.T) {
	s := g182Server(t)
	if v, why := s.selfUpdateGo(); v != "0.4.1200" || why != "" {
		t.Fatalf("%q %q", v, why)
	}
	if got := strings.Join(s.selfUpdateEnv(), " "); got != "ALMA_SERVER_VERSIONS= ALMA_SERVER_HOME=" {
		t.Errorf("env %q", got)
	}
	if s.selfUpdating() {
		t.Error("Node woken for the updater Go runs")
	}

	for name, set := range map[string]func(t *testing.T, s *Server){
		"no launcher":    func(_ *testing.T, s *Server) { s.nodeEnv = []string{"ALMA_VERSION=0.4.1200"} },
		"kill switch":    func(t *testing.T, _ *Server) { t.Setenv(selfUpdateNodeKey, "1") },
		"darwin":         func(*testing.T, *Server) { selfUpdateGOOS = "darwin" },
		"386":            func(*testing.T, *Server) { selfUpdateGOARCH = "386" },
		"dev version":    func(_ *testing.T, s *Server) { s.nodeEnv[0] = "ALMA_VERSION=0.0.0-headless" },
		"herdr in Node":  func(_ *testing.T, s *Server) { s.herdrRT = nil },
		"cron in Node":   func(_ *testing.T, s *Server) { s.Cron = nil },
		"no controls":    func(_ *testing.T, s *Server) { s.Threads = &threads.Service{} },
		"no threads svc": func(_ *testing.T, s *Server) { s.Threads = nil },
	} {
		t.Run(name, func(t *testing.T) {
			s := g182Server(t)
			set(t, s)
			if v, why := s.selfUpdateGo(); v != "" || why == "" {
				t.Errorf("Go runs it: %q %q", v, why)
			}
			if env := s.selfUpdateEnv(); env != nil {
				t.Errorf("env %v", env)
			}
			if name != "no launcher" && !s.selfUpdating() {
				t.Error("Node not woken for its own updater")
			}
		})
	}

	// The version a bundle was built with, when ALMA_VERSION is unset.
	s = g182Server(t)
	s.nodeEnv = s.nodeEnv[1:]
	if v, _ := s.selfUpdateGo(); v != "" {
		t.Errorf("no version known: %q", v)
	}
}

// G182: the updater's options: the launcher's dirs, the arch, the release
// URL, a relaunch that tells Run, a pause while a native host answers, and
// the busy check.
// Astra has no server releases, and Alma's would replace it with Alma: the
// updater starts only with a release URL of its own.
func TestSelfUpdateNeedsItsOwnReleases(t *testing.T) {
	s := g182Server(t)
	if s.startSelfUpdateGo(); s.su.upd.Load() != nil {
		t.Fatal("the updater started with no release URL")
	}
	s.nodeEnv = append(s.nodeEnv, "ALMA_SERVER_UPDATE_URL=http://127.0.0.1:9/latest")
	s.startSelfUpdateGo()
	u := s.su.upd.Load()
	if u == nil {
		t.Fatal("the updater did not start with a release URL")
	}
	u.Stop()
}

func TestG182SelfUpdateOptions(t *testing.T) {
	s := g182Server(t)
	s.nodeEnv = append(s.nodeEnv, "ALMA_AUTO_UPDATE=download")
	s.su.host = &updatehost.Service{}
	o := s.selfUpdateOptions("0.4.1200")
	if o.Current != "0.4.1200" || o.Arch != "x64" || o.Platform != "linux" || !strings.HasSuffix(o.VersionsDir, "/versions") || !strings.HasSuffix(o.Home, "/versions/0.4.1200") {
		t.Errorf("%+v", o)
	}
	if o.Mode() != selfupdate.ModeDownload {
		t.Errorf("mode %s", o.Mode())
	}
	if o.Paused() {
		t.Error("paused with no host")
	}
	o.Relaunch()
	o.Relaunch() // a second one does not block
	select {
	case <-s.su.relaunch:
	default:
		t.Fatal("Run not told")
	}
	b, err := o.Busy(context.Background())
	if err != nil || b != (selfupdate.Busy{}) {
		t.Errorf("busy %+v %v", b, err)
	}
	s.Threads = &threads.Service{}
	if _, err := o.Busy(context.Background()); err == nil {
		t.Error("busy answered with no registry")
	}

	// Self: none until Run starts it.
	if s.selfUpdater() != nil {
		t.Error("an updater before start")
	}
	u := selfupdate.New(selfupdate.Options{Current: "0.4.1200", Arch: "x64"})
	s.su.upd.Store(u)
	if s.selfUpdater() == nil {
		t.Error("no updater after start")
	}
	s.selfUpdateStop()
	(&Server{}).selfUpdateStop()
}

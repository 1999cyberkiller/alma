package app

// herdr on remembered computers: the native side of origin's
// herdr-remote IPC (electron/main.ts configureHerdrRemote and the
// herdr-remote-* handlers). The hosts are the handoff window's remembered
// hosts (hoStore); each is reached LAN-direct or through the relay by
// herdr.RemoteHosts.

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/egoist/mygo"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

var (
	hdmRemoteOnce sync.Once
	hdmRemoteInst *herdr.RemoteHosts
)

// hdmRemote is the app's RemoteHosts, made on first use.
func hdmRemote() *herdr.RemoteHosts {
	hdmRemoteOnce.Do(func() {
		// Its log goes beside native.log (fa6UserData), not in mygo's
		// PathUserData: on Linux that is ~/.config/Alma, a second log
		// folder next to ~/.config/astra-app (Discord: pseudoyu).
		dir := fa6UserData()
		if dir == "" {
			dir = os.TempDir()
		}
		hdmRemoteInst = herdr.NewRemoteHosts(herdr.RemoteHostsConfig{
			Hosts: func() (bool, []herdr.RemoteHost, error) {
				s := hoStoreFn()
				var out []herdr.RemoteHost
				for _, h := range s.list() {
					out = append(out, herdr.RemoteHost{ID: h.ID, Label: h.Label})
				}
				return s.canRemember(), out, nil
			},
			Link: func(id string) (string, error) { return hoStoreFn().hdmLink(id) },
			Pairing: func(link string) (string, string, bool) {
				p, ok := hoParsePairing(link)
				return p.relayOrigin, p.code, ok
			},
			DataDir: dir,
			Proxy:   herdr.RemoteProxyFunc(fxNetProxyGet), // fx_relayproxy.go
			TLS:     x3CustomTLS,                          // x3_customca.go: network.caCertPath
			Routes:  fxRoutesGet,                          // fx_remoteroutes.go
		})
		fxRemoteHot.Store(hdmRemoteInst)
		// powerMonitor 'resume' → herdrRemoteWake.
		mygo.Power.OnResume(hdmRemoteInst.Wake)
	})
	return hdmRemoteInst
}

// hdmForget is herdrRemoteForget: a forgotten host's tunnel closes.
func hdmForget(id string) { hdmRemote().Forget(id) }

// hdmAdd is herdr-remote-add: prove the link reaches an Alma with herdr
// before keeping it.
func hdmAdd(ctx context.Context, link, label string) (hoHost, error) {
	info, err := hdmRemote().Check(ctx, link)
	if err != nil {
		return hoHost{}, err
	}
	s := hoStoreFn()
	name := strings.TrimSpace(label)
	if name == "" && !s.hdmKnows(link) {
		name = info.Host // one added again keeps the name it has here
	}
	h, err := s.remember(link, name)
	if err == nil {
		_ = hdmRemote().Relink(h.ID)
	}
	return h, err
}

// hdmKnows reports whether link's computer is saved already, under this
// link or an older one with another relay.
func (s *hoStore) hdmKnows(link string) bool {
	p, ok := hoParsePairing(link)
	if !ok {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.ContainsFunc(s.load(), func(h hoHost) bool { return h.ID == hoHostID(p.code) })
}

// hdmLink is RemoteHostStore.link: a saved host's pairing link, without
// marking it opened (a tunnel redialling).
func (s *hoStore) hdmLink(id string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, h := range s.load() {
		if h.ID == id {
			return s.sealer.unseal(h.Sealed)
		}
	}
	return "", errors.New("This saved host no longer exists.")
}

// hdmRename is RemoteHostStore.rename.
func (s *hoStore) hdmRename(id, label string) error {
	clean := hoTruncate(strings.TrimSpace(label), hoMaxLabel)
	if clean == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	hosts := s.load()
	for i := range hosts {
		if hosts[i].ID == id {
			hosts[i].Label = clean
			return s.save(hosts)
		}
	}
	return errors.New("This saved host no longer exists.")
}

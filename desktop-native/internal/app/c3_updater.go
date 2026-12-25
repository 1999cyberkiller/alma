package app

import (
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/nupdate"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// auto-updater.ts pieces on the native updater (internal/nupdate):
//   - the updater's traffic follows settings.network.proxy, credentials
//     included (applyProxyToUpdaterSession + the proxy `login` handler);
//     with the proxy off it keeps the environment's proxy;
//   - differential downloads keep their base in the cache dir, and 60s
//     after start the running version's zip is pre-warmed into it;
//   - the dialog's "Incremental" chip while a differential download runs.

// c3UpdPrewarmDelay is the pre-warm's setTimeout(…, 60_000).
const c3UpdPrewarmDelay = 60 * time.Second

// c3NewUpdater is the packaged build's updater.
func c3NewUpdater(c *nupdate.Config) *nupdate.Updater {
	return &nupdate.Updater{Config: c, Client: c3UpdClient(), CacheDir: c3UpdCacheDir(), NotesBesideFeed: true, NotesURL: nupdate.ReleasesURL, NotesFeedURL: nupdate.ReleasesAtomURL, Language: i18n.Language}
}

// c3UpdCacheDir is {cache}/astra-app-native-updater (Electron: {cache}/astra-app-updater).
func c3UpdCacheDir() string {
	d, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(d, "astra-app-native-updater")
}

// c3UpdProxy is the updater's proxy for a request.
func c3UpdProxy(get func() herdr.RemoteProxySettings) func(*http.Request) (*url.URL, error) {
	setting := herdr.RemoteProxyFunc(get)
	return func(r *http.Request) (*url.URL, error) {
		if !get().Enabled {
			return http.ProxyFromEnvironment(r)
		}
		return setting(r)
	}
}

func c3UpdClient() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = c3UpdProxy(fxNetProxyGet)
	return &http.Client{Transport: tr}
}

// c3UpdPrewarmStart schedules the pre-warm once the automatic checks start.
func (a *App) c3UpdPrewarmStart() {
	u := pkgNativeUpdater()
	if u == nil || !u.Config.Enabled() {
		return
	}
	time.AfterFunc(c3UpdPrewarmDelay, func() {
		a.update(func() {
			if a.settingsTree == nil && !a.gd1IsClientOnly() && a.backendErr == "" && a.settingsLoadErr == "" {
				return
			}
			pr := a.updPrefs()
			if pr.schedule == updSchedManual || updChecksPaused(pr, time.Now()) {
				return
			}
			go func() {
				if nm1Metered() {
					return // a metered or low-data network: no download nobody asked for
				}
				if err := u.Prewarm(a.ctx); err != nil {
					log.Printf("updater: cache pre-warm failed: %v", err)
				}
			}()
		})
	})
}

// c3Incremental is status.incremental.
func (p *pkgUpdate) c3Incremental() bool {
	return p != nil && p.native != nil && p.native.Incremental()
}

// c3UpdIncrementalChip is the label's chip: inline-flex items-center
// gap-0.5 rounded-sm bg-primary/10 px-1.5 py-0.5 text-[10px] font-medium
// text-primary, a Zap h-2.5 w-2.5 before updater.incremental.
func c3UpdIncrementalChip(c *ui.Context, p *theme.Palette, u *aboutUpdate) {
	if !u.pending.c3Incremental() {
		return
	}
	ui.Row(c.Key("c3-upd-incr")).Gap(1.625).AlignItems(ui.Center).Padding(1.625, 4.875).Radius(radiusSm).Background(p.Primary.Alpha(0.1)).Children(func() {
		ui.Icon(c, c3iZap).Size(8.125, 8.125).TextColor(p.Primary)
		ui.Text(c, i18n.T("updater.incremental", "Incremental")).FontSize(10).FontWeight(500).LineHeight(lhXs).TextColor(p.Primary)
	})
}

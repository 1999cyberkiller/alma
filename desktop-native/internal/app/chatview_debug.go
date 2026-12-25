package app

// The unified debug panel (DebugPanel.tsx, DebugPanelToggle.tsx and
// Chat.tsx's DebugPanelWrapper): a Bug toggle in the thread composer's
// right group, in development builds only, opening a dark, draggable,
// resizable window-fixed panel with three tabs: Stream (the reveal's
// pace, a chart of it and the text about the cursor), Scroll (the message
// list's position and what moved it) and SSE (the raw provider lines the
// server echoes on /ws/debug-sse).
//
// Like the renderer's stores the state is global: one panel, one stream
// watched, whichever thread shows. Everything the panel shows is formatted
// when what it shows changes (the stream at 10 Hz, as the smoother
// publishes), never per frame.

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/sidecar"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// cvDbgFont is ui-monospace, "SF Mono", Monaco, monospace.
const cvDbgFont = "SF Mono, Monaco, monospace"

// cvDebugEnabled is process.env.NODE_ENV === 'development': the toggle,
// and so the panel, exist only in development builds. Tests pin it.
var cvDebugEnabled = func() bool {
	return os.Getenv("NODE_ENV") == "development" || os.Getenv("ALMA_DEV") == "1"
}

// Tabs, as useDebugPanelState's DebugTab.
const (
	cvDbgStream = iota
	cvDbgScroll
	cvDbgSSE
)

// Panel geometry (DebugPanel.tsx): width clamped to 360…900, 560 at first,
// 12 from the window's right and 500 above its bottom.
const (
	cvDbgMinW     = 360
	cvDbgMaxW     = 900
	cvDbgDefW     = 560
	cvDbgMaxH     = 460
	cvDbgChartH   = 60
	cvDbgHist     = 120 // histories kept (useSmoothStreamContent)
	cvDbgScrollN  = 80  // MAX_LOG_ENTRIES (scrollDebugLog)
	cvDbgSSERow   = 22  // ROW_HEIGHT
	cvDbgSSEScan  = 10  // OVERSCAN
	cvDbgSSEListH = 360 // LIST_HEIGHT
	cvDbgArrCap   = 512 // arrival ring: a 3 s window at up to ~170/s
)

const (
	cvDbgIdle = iota
	cvDbgDrag
	cvDbgResizeL
	cvDbgResizeR
)

var (
	cvdcText    = ui.Hex("#e5e5e5")
	cvdcGreen   = ui.Hex("#9ac3a4")
	cvdcYellow  = ui.Hex("#d6c79b")
	cvdcBlue    = ui.Hex("#89a2c3")
	cvdcGray    = ui.Hex("#6b7280")
	cvdcRed     = ui.Hex("#b17d78")
	cvdcMuted   = ui.Hex("#888888")
	cvdcDim     = ui.Hex("#555555")
	cvdcWhite   = ui.Hex("#ffffff")
	cvdcBlack   = ui.Hex("#000000")
	cvdcSky     = ui.Hex("#88b1c8")
	cvdcPre     = ui.Hex("#a3a3a3")
	cvdcLine    = ui.RGBA(255, 255, 255, 0.1)
	cvdcBufBg   = ui.RGBA(214, 199, 155, 0.1)
	cvdcInjBg   = ui.RGBA(177, 125, 120, 0.08)
	cvdcDeltaBg = ui.RGBA(136, 177, 200, 0.06)
	cvdcFaint   = ui.RGBA(255, 255, 255, 0.05)
	cvdcGrid    = ui.RGBA(255, 255, 255, 0.06)
	cvdcTabOn   = ui.RGBA(255, 255, 255, 0.15)
)

var cvDbgPhaseColor = map[string]ui.Color{
	"rendering": cvdcGreen,
	"waiting":   cvdcYellow,
	"flushing":  cvdcBlue,
	"idle":      cvdcGray,
}

// cvDbgTriggers are triggerColors, in their order (the legend's).
var cvDbgTriggers = []struct {
	name  string
	color ui.Color
}{
	{"auto-content", cvdcGreen},
	{"auto-resume", cvdcBlue},
	{"raf-follow", ui.Hex("#a098c1")},
	{"initial", cvdcYellow},
	{"user-scroll", cvdcText},
	{"scroll-end", cvdcGray},
	{"imperative", ui.Hex("#c294a9")},
	{"state-change", ui.Hex("#c9a388")},
}

var cvDbgEventColors = map[string]ui.Color{
	"response.output_item.added":             cvdcGreen,
	"response.output_item.done":              ui.Hex("#87ae8d"),
	"response.reasoning_summary_text.delta":  ui.Hex("#a098c1"),
	"response.reasoning_summary_text.done":   ui.Hex("#857daa"),
	"response.content_part.added":            cvdcBlue,
	"response.content_part.done":             ui.Hex("#728aaf"),
	"response.output_text.delta":             cvdcText,
	"response.output_text.done":              cvdcPre,
	"response.function_call_arguments.delta": ui.Hex("#d3bf95"),
	"response.function_call_arguments.done":  ui.Hex("#c8a986"),
	"response.created":                       ui.Hex("#c294a9"),
	"response.completed":                     ui.Hex("#b38094"),
	"response.done":                          ui.Hex("#b38094"),
	"response.in_progress":                   ui.Hex("#c9a388"),
	"chat.completion.chunk":                  ui.Hex("#94a3b8"),
	"[DONE]":                                 cvdcRed,
}

// cvDbgGeo is the panel's place, as localStorage's debug-panel-geometry.
type cvDbgGeo struct {
	X     float32 `json:"x"`
	Y     float32 `json:"y"`
	Width float32 `json:"width"`
}

// cvDebug is the panel: useDebugPanelState plus usePanelGeometry, and the
// three stores it reads.
type cvDebug struct {
	visible bool
	tab     int

	geo      cvDbgGeo
	geoReady bool
	mode     int
	start    cvDbgGeo
	dx, dy   float32 // pointer travel since the drag started
	moved    bool    // this frame's travel is counted (a tab and the row both see it)

	now     time.Time // the last frame's clock, for the reveal observer
	toggleR ui.Rect   // where the toggle last laid out
	tip     cvTip     // the toggle's tooltip, Radix side top

	stream cvDbgStreamState
	scroll cvDbgScrollState
	sse    cvDbgSSEState
}

var cvDbg cvDebug

func cvDbgClamp(w float32) float32 { return max(cvDbgMinW, min(cvDbgMaxW, w)) }

func cvDbgGeoPath() string {
	dir := sidecar.DataDir()
	if dir == "" {
		d, err := os.UserConfigDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(d, "astra-app")
	}
	return filepath.Join(dir, "native-debug-panel-geometry.json")
}

// cvDbgLoadGeo is loadGeometry: the saved place, else the default for a
// window ww × wh.
func cvDbgLoadGeo(ww, wh float32) cvDbgGeo {
	if p := cvDbgGeoPath(); p != "" {
		if b, err := os.ReadFile(p); err == nil {
			var raw struct {
				X, Y, Width *float32
			}
			if json.Unmarshal(b, &raw) == nil && raw.X != nil && raw.Y != nil && raw.Width != nil {
				return cvDbgGeo{X: *raw.X, Y: *raw.Y, Width: cvDbgClamp(*raw.Width)}
			}
		}
	}
	return cvDbgGeo{X: ww - cvDbgDefW - 12, Y: wh - 500, Width: cvDbgDefW}
}

func cvDbgSaveGeo(g cvDbgGeo) {
	p := cvDbgGeoPath()
	if p == "" {
		return
	}
	b, err := json.Marshal(g)
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	_ = os.WriteFile(p, b, 0o644)
}

// ---- toggle ----

// cvDebugToggle is DebugPanelToggle, the thread composer's right extra:
// a Bug Action, muted while the panel is hidden.
func (a *App) cvDebugToggle(c *ui.Context, p *theme.Palette, home bool) {
	if home || !cvDebugEnabled() {
		return
	}
	// Action: ghost, hover:bg-muted/50 hover:text-foreground.
	g := ghostIcon{w: 29.3, radius: radiusMd, icon: iconSize, fg: p.MutedForeground, hoverFg: p.Foreground, hoverBg: p.Muted.Alpha(0.5)}
	tip := i18n.T("Show debug panel", "Show debug panel")
	if cvDbg.visible {
		g.fg = p.Foreground.Alpha(0.85)
		tip = i18n.T("Hide debug panel", "Hide debug panel")
	}
	b := g.build(c, p, cvdiBug, i18n.T("Debug", "Debug"))
	cvDbg.toggleR = b.Bounds()
	if b.Clicked() {
		cvDbg.visible = !cvDbg.visible
	}
	cvDbg.tip.hover(c, b.Hovered(), cvTipDelay)
	if !cvDbg.tip.pres.shown(cvDbg.tip.open) {
		return
	}
	// TooltipContent side top, sideOffset 6, animate-in fade + zoom-95.
	ui.Overlay(c, func() {
		el := tipShadow(ui.Row(c.Key("cv-dbg-tip")).AttachTo(b, ui.AnchorTop, ui.AnchorBottom).Margin(0, 0, 6, 0).
			Padding(4.875, 9.75).Radius(radiusMd).Background(p.Popover).Border(1, p.Border).AlignItems(ui.Center), p).PassThrough()
		cvDbg.tip.pres.radix(el, cvDbg.tip.open, 0, slide, 0.5, 1)
		el.Children(func() {
			ui.Text(c, tip).FontSize(textXs).LineHeight(lhXs).TextColor(p.PopoverForeground)
		})
	})
}

// ---- panel ----

// cvDebugPanel is DebugPanel: nothing while hidden; open, the panel above
// everything at its place, with the reveal observed while it shows.
func (a *App) cvDebugPanel(c *ui.Context, p *theme.Palette, ts *threadState) {
	d := &cvDbg
	if ts.id != a.current {
		return // one panel, the focused pane's, however many show a chat
	}
	d.now = c.Now()
	on := d.visible && cvDebugEnabled()
	if a.md.Reveal != nil {
		if on && a.md.Reveal.Observe == nil {
			a.md.Reveal.Observe = d.stream.observe
		} else if !on && a.md.Reveal.Observe != nil {
			a.md.Reveal.Observe = nil
		}
	}
	d.sse.mount(a, on && d.tab == cvDbgSSE)
	if !on {
		d.scroll.thread = ""
		return
	}
	ww, wh := c.Size()
	if !d.geoReady {
		d.geo, d.geoReady = cvDbgLoadGeo(ww, wh), true
	}
	// The scroll store hears every scroll whatever the tab, as
	// VirtualizedMessageList feeds it.
	d.scroll.sample(c, a, ts)
	d.moved = false
	ui.Overlay(c, func() {
		panel := ui.Column(c.Key("cv-dbg")).Absolute().Left(d.geo.X).Top(d.geo.Y).Width(d.geo.Width).MaxHeight(cvDbgMaxH).
			Background(ui.RGBA(0, 0, 0, 0.92)).TextColor(cvdcText).Font(cvDbgFont).FontSize(11).LineHeight(1.5).
			Radius(8).Padding(8, 12).Shadow(0, 4, 24, 0, ui.RGBA(0, 0, 0, 0.5))
		panel.Children(func() {
			d.handle(c, true)
			d.handle(c, false)
			d.header(c)
			switch d.tab {
			case cvDbgStream:
				d.stream.view(c, d.geo.Width-30)
			case cvDbgScroll:
				d.scroll.view(c)
			case cvDbgSSE:
				d.sse.view(c)
			}
		})
	})
}

// handle is a 6px col-resize strip just over the panel's left or right edge.
func (d *cvDebug) handle(c *ui.Context, left bool) {
	if left {
		d.track(ui.Box(c.Key("cv-dbg-rl")).Absolute().Top(0).Bottom(0).Left(-2).Width(6).Cursor(ui.CursorResizeEW), cvDbgResizeL)
		return
	}
	d.track(ui.Box(c.Key("cv-dbg-rr")).Absolute().Top(0).Bottom(0).Right(-2).Width(6).Cursor(ui.CursorResizeEW), cvDbgResizeR)
}

// track moves or resizes the panel while el is dragged, as the window's
// mousemove does from the mousedown, and saves the place as it ends.
func (d *cvDebug) track(el ui.Element, mode int) {
	if dx, dy, ok := el.Dragged(); ok {
		if d.mode == cvDbgIdle {
			d.mode, d.start, d.dx, d.dy = mode, d.geo, 0, 0
		}
		if d.mode == mode && !d.moved {
			d.moved = true
			d.dx += dx
			d.dy += dy
			switch mode {
			case cvDbgDrag:
				d.geo.X, d.geo.Y = d.start.X+d.dx, d.start.Y+d.dy
			case cvDbgResizeR:
				d.geo.Width = cvDbgClamp(d.start.Width + d.dx)
			case cvDbgResizeL:
				w := cvDbgClamp(d.start.Width - d.dx)
				d.geo.X, d.geo.Width = d.start.X+(d.start.Width-w), w
			}
		}
	}
	if d.mode == mode && !el.Pressed() {
		d.mode = cvDbgIdle
		cvDbgSaveGeo(d.geo)
	}
}

var cvDbgTabLabels = [...]string{"Stream", "Scroll", "SSE"}

// header is the drag handle: "⠿ Debug", the tabs, and Clear on the
// scroll and SSE tabs. Pressing anywhere in it, the tabs too, drags.
func (d *cvDebug) header(c *ui.Context) {
	row := ui.Row(c.Key("cv-dbg-head")).Justify(ui.SpaceBetween).AlignItems(ui.Center).Margin(0, 0, 6, 0).Cursor(ui.CursorGrab)
	row.Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, "⠿ Debug").FontWeight(700).FontSize(12).NoWrap()
			ui.Row(c).Gap(2).Children(func() {
				for i, label := range cvDbgTabLabels {
					on := d.tab == i
					b := ui.ButtonBase(c.Key(label)).Radius(4).Padding(1, 10).Cursor(ui.CursorPointer).FocusRing(false)
					fg, w := cvdcMuted, 400
					if on {
						b.Background(cvdcTabOn)
						fg, w = cvdcWhite, 600
					}
					b.Children(func() {
						ui.Text(c, label).FontSize(11).FontWeight(w).TextColor(fg).NoWrap()
					})
					d.track(b, cvDbgDrag)
					if b.Clicked() {
						d.tab = i
					}
				}
			})
		})
		if d.tab == cvDbgScroll || d.tab == cvDbgSSE {
			b := ui.ButtonBase(c.Key("cv-dbg-clear")).Radius(4).Padding(1, 8).Background(cvdcLine).Cursor(ui.CursorPointer).FocusRing(false)
			b.Children(func() {
				ui.Text(c, "Clear").FontSize(10).TextColor(cvdcText).NoWrap()
			})
			d.track(b, cvDbgDrag)
			if b.Clicked() {
				if d.tab == cvDbgScroll {
					d.scroll.clear()
				} else {
					d.sse.clear()
				}
			}
		}
	})
	d.track(row, cvDbgDrag)
}

// ---- stream ----

// cvDbgStreamState is StreamDebugInfo, measured from the reveal: what came
// (the source), what shows, and the pace of both.
type cvDbgStreamState struct {
	// What the observer tracks.
	src        string
	total      int // runes in src
	shownBytes int
	shown      int // runes showing
	last       time.Time
	idle       bool
	arr        [cvDbgArrCap]cvDbgArrival
	arrHead    int
	arrN       int
	lastIn     time.Time
	emptySince time.Time
	counted    bool
	rendering  bool
	sampled    time.Time
	sampledAt  int

	// StreamDebugInfo.
	streaming    bool
	phase        string
	cps, arrCps  int
	renderStalls int
	apiStalls    int
	hist         [3][]float32 // API TPS, render CPS, buffer

	// What the view shows, formatted as it changes.
	ready  bool
	stats  [7][]ui.Span
	legend [3][]ui.Span
	window []ui.Span
	maxStr string
	pts    [3][][2]float32
	draw   func(*ui.Painter, ui.Rect)
}

type cvDbgArrival struct {
	t time.Time
	n int
}

// observe hears the reveal: each frame of a view streaming or revealing
// text and the frame after. Calls for another view's text, while one is
// being watched, are left out, as the last smoother publishing wins in the
// renderer only between turns.
func (s *cvDbgStreamState) observe(src string, shown int, streaming bool) {
	now := cvDbg.now
	cont := len(src) >= len(s.src) && src[:len(s.src)] == s.src
	if !cont {
		if !s.idle && now.Sub(s.last) < 200*time.Millisecond && s.src != "" {
			return
		}
		s.reset()
	}
	if s.idle && streaming {
		// A new turn: the smoother starts over.
		s.reset()
	}
	s.last = now
	if add := utf8.RuneCountInString(src[len(s.src):]); add > 0 {
		s.total += add
		if streaming {
			if !s.lastIn.IsZero() && now.Sub(s.lastIn) > 300*time.Millisecond {
				s.apiStalls++
			}
			s.lastIn = now
			s.arr[(s.arrHead+s.arrN)%cvDbgArrCap] = cvDbgArrival{now, add}
			if s.arrN < cvDbgArrCap {
				s.arrN++
			} else {
				s.arrHead = (s.arrHead + 1) % cvDbgArrCap
			}
		}
	}
	s.src = src
	shown = min(max(shown, 0), len(src))
	if shown >= s.shownBytes {
		s.shown += utf8.RuneCountInString(src[s.shownBytes:shown])
	} else {
		s.shown = utf8.RuneCountInString(src[:shown])
	}
	s.shownBytes = shown
	backlog := s.total - s.shown
	s.streaming = streaming
	switch {
	case streaming && backlog > 0:
		s.phase = "rendering"
		s.emptySince, s.counted, s.rendering = time.Time{}, false, true
	case streaming:
		s.phase = "waiting"
		if s.rendering && s.emptySince.IsZero() && !s.counted {
			s.emptySince = now
		} else if !s.emptySince.IsZero() && now.Sub(s.emptySince) > 100*time.Millisecond {
			s.renderStalls++
			s.emptySince, s.counted = time.Time{}, true
		}
		s.rendering = false
	case backlog > 0:
		s.phase = "flushing"
	default:
		s.phase = "idle"
	}
	done := !streaming && backlog <= 0
	if done || now.Sub(s.sampled) >= 100*time.Millisecond {
		s.sample(now, backlog, done)
	}
	s.idle = done
}

func (s *cvDbgStreamState) reset() {
	*s = cvDbgStreamState{hist: [3][]float32{s.hist[0][:0], s.hist[1][:0], s.hist[2][:0]},
		pts: s.pts, window: s.window[:0], stats: s.stats, legend: s.legend, draw: s.draw}
	s.phase = "idle"
}

// sample is the smoother's ~10 Hz publish: the pace over the last
// sample, arrivals over ~3 s, the histories, and the view's text.
func (s *cvDbgStreamState) sample(now time.Time, backlog int, done bool) {
	if !s.sampled.IsZero() && !done {
		if dt := now.Sub(s.sampled).Seconds(); dt > 0 {
			s.cps = int(math.Round(float64(s.shown-s.sampledAt) / dt))
		}
	}
	if done || s.phase == "waiting" {
		s.cps = 0
	}
	for s.arrN > 0 && now.Sub(s.arr[s.arrHead].t) > 3*time.Second {
		s.arrHead = (s.arrHead + 1) % cvDbgArrCap
		s.arrN--
	}
	s.arrCps = 0
	if s.arrN >= 2 {
		first := s.arr[s.arrHead]
		n := 0
		for i := 1; i < s.arrN; i++ {
			n += s.arr[(s.arrHead+i)%cvDbgArrCap].n
		}
		if ms := now.Sub(first.t).Milliseconds(); ms > 100 {
			s.arrCps = int(math.Round(float64(n) * 1000 / float64(ms)))
		}
	}
	if !done {
		for i, v := range [3]int{s.arrCps, s.cps, backlog} {
			if s.hist[i] == nil {
				s.hist[i] = make([]float32, 0, cvDbgHist)
			}
			if len(s.hist[i]) == cvDbgHist {
				copy(s.hist[i], s.hist[i][1:])
				s.hist[i] = s.hist[i][:cvDbgHist-1]
			}
			s.hist[i] = append(s.hist[i], float32(v))
		}
	}
	s.sampled, s.sampledAt = now, s.shown
	s.format(backlog)
}

var cvDbgSeries = [3]struct {
	label string
	color ui.Color
}{{"API TPS", cvdcBlue}, {"Render CPS", cvdcGreen}, {"Buffer", cvdcYellow}}

// format writes what the view shows from the state.
func (s *cvDbgStreamState) format(backlog int) {
	s.ready = true
	itoa := strconv.Itoa
	b := func(t string, c ui.Color) ui.Span { return ui.Span{Text: t, Weight: 700, Color: c} }
	phase := s.phase
	if phase == "" {
		phase = "idle"
	}
	pc, ok := cvDbgPhaseColor[phase]
	if !ok {
		pc = cvdcWhite
	}
	bufc := cvdcYellow
	if backlog > 20 {
		bufc = cvdcGreen
	}
	stallc := cvdcRed
	switch {
	case s.renderStalls == 0:
		stallc = cvdcGreen
	case s.renderStalls <= 2:
		stallc = cvdcYellow
	}
	live := "⚪ Ended"
	if s.streaming {
		live = "🔴 Streaming"
	}
	put := func(i int, spans ...ui.Span) { s.stats[i] = append(s.stats[i][:0], spans...) }
	put(0, ui.Span{Text: "Phase: ", Color: cvdcText}, b(phase, pc))
	put(1, ui.Span{Text: "CPS: ", Color: cvdcText}, b(itoa(s.cps), cvdcText), ui.Span{Text: " (arrival: " + itoa(s.arrCps) + ")", Color: cvdcText})
	put(2, ui.Span{Text: "Displayed: ", Color: cvdcText}, b(itoa(s.shown), cvdcText), ui.Span{Text: " / Total: ", Color: cvdcText}, b(itoa(s.total), cvdcText))
	put(3, ui.Span{Text: "Buffer: ", Color: cvdcText}, b(itoa(max(backlog, 0)), bufc))
	put(4, ui.Span{Text: live, Color: cvdcText})
	put(5, ui.Span{Text: "Render stalls: ", Color: cvdcText}, b(itoa(s.renderStalls), stallc))
	put(6, ui.Span{Text: "API stalls: " + itoa(s.apiStalls), Color: cvdcMuted})

	gmax := float32(1)
	for i := range s.hist {
		for _, v := range s.hist[i] {
			gmax = max(gmax, v)
		}
		last := float32(0)
		if n := len(s.hist[i]); n > 0 {
			last = s.hist[i][n-1]
		}
		s.legend[i] = append(s.legend[i][:0], ui.Span{Text: "● " + cvDbgSeries[i].label + ": ", Color: cvDbgSeries[i].color},
			ui.Span{Text: strconv.FormatFloat(float64(last), 'f', -1, 32), Weight: 700, Color: cvDbgSeries[i].color})
	}
	s.maxStr = strconv.FormatFloat(float64(gmax), 'f', -1, 32)
	s.formatWindow()
}

// formatWindow is the text window: 150 characters from 30 before the
// cursor, shown grey, the cursor green, what waits yellow. Breaks go
// between any two characters (word-break: break-all).
func (s *cvDbgStreamState) formatWindow() {
	src, at := s.src, s.shownBytes
	start := at
	for i := 0; i < 30 && start > 0; i++ {
		_, n := utf8.DecodeLastRuneInString(src[:start])
		start -= n
	}
	end := start
	for i := 0; i < 150 && end < len(src); i++ {
		_, n := utf8.DecodeRuneInString(src[end:])
		end += n
	}
	s.window = s.window[:0]
	if start > 0 {
		s.window = append(s.window, ui.Span{Text: "…", Color: cvdcDim})
	}
	if at > start {
		s.window = append(s.window, ui.Span{Text: cvDbgBreakAll(src[start:at]), Color: cvdcGray})
	}
	if at < end {
		_, n := utf8.DecodeRuneInString(src[at:])
		s.window = append(s.window, ui.Span{Text: cvDbgBreakAll(src[at : at+n]), Color: cvdcBlack, Background: cvdcGreen})
		if at+n < end {
			s.window = append(s.window, ui.Span{Text: cvDbgBreakAll(src[at+n : end]), Color: cvdcYellow, Background: cvdcBufBg})
		}
	}
	if end < len(src) {
		s.window = append(s.window, ui.Span{Text: "…", Color: cvdcDim})
	}
}

// cvDbgBreakAll lets lines break between any two characters, with a zero
// width space after each, and shows a newline as "↵" before it.
func cvDbgBreakAll(t string) string {
	var sb strings.Builder
	sb.Grow(len(t) * 4)
	for _, r := range t {
		if r == '\n' {
			sb.WriteString("↵\n")
			continue
		}
		sb.WriteRune(r)
		sb.WriteRune('​')
	}
	return sb.String()
}

// view is StreamDebugTab.
func (s *cvDbgStreamState) view(c *ui.Context, chartW float32) {
	if !s.ready {
		s.phase = "idle"
		s.format(0)
	}
	ui.Row(c.Key("cv-dbg-stats")).Wrap().Gap(14).Margin(0, 0, 6, 0).Children(func() {
		for i := range s.stats {
			ui.RichText(c, s.stats[i]...).NoWrap()
		}
	})
	if n := max(len(s.hist[0]), len(s.hist[1]), len(s.hist[2])); n >= 2 {
		if s.draw == nil {
			s.draw = s.drawChart
		}
		ui.Column(c.Key("cv-dbg-chart")).Gap(2).Children(func() {
			ui.Box(c).Size(chartW, cvDbgChartH).Background(cvdcFaint).Radius(4).Draw(s.draw)
			ui.Row(c).Gap(10).FontSize(9).Children(func() {
				for i := range s.legend {
					ui.RichText(c, s.legend[i]...).NoWrap()
				}
			})
		})
	}
	ui.Box(c.Key("cv-dbg-win")).MaxHeight(110).Clip().Children(func() {
		if len(s.window) > 0 {
			ui.RichText(c, s.window...).LineHeight(1.6)
		}
	})
	ui.Row(c.Key("cv-dbg-key")).Gap(12).Margin(4, 0, 0, 0).FontSize(10).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "█").TextColor(cvdcBlack).Background(cvdcGreen).Padding(0, 3).Radius(2).NoWrap()
			ui.Text(c, " cursor").TextColor(cvdcMuted).NoWrap()
		})
		ui.RichText(c, cvDbgKey[1]...).NoWrap()
		ui.RichText(c, cvDbgKey[2]...).NoWrap()
	})
}

var cvDbgKey = [3][]ui.Span{
	nil, // the cursor key is a padded box (view)
	{{Text: "■ buffered", Color: cvdcYellow}},
	{{Text: "■ displayed", Color: cvdcGray}},
}

// drawChart is CombinedChart's SVG: dashed quarter lines, the maximum,
// and the three series over the same scale.
func (s *cvDbgStreamState) drawChart(pt *ui.Painter, r ui.Rect) {
	w, h := r.W, r.H
	for _, q := range [3]float32{0.25, 0.5, 0.75} {
		y := r.Y + h*q
		for x := float32(0); x < w; x += 5 {
			pt.Line(r.X+x, y, r.X+min(x+2, w), y, 1, cvdcGrid)
		}
	}
	pt.RichText(r.X+2, r.Y+10-8*0.95, w, ui.Span{Text: s.maxStr, Size: 8, Color: cvdcDim, Font: cvDbgFont})
	n := max(len(s.hist[0]), len(s.hist[1]), len(s.hist[2]))
	gmax := float32(1)
	for i := range s.hist {
		for _, v := range s.hist[i] {
			gmax = max(gmax, v)
		}
	}
	for i := range s.hist {
		d := s.hist[i]
		if len(d) < 2 {
			continue
		}
		pts := s.pts[i][:0]
		for j, v := range d {
			pts = append(pts, [2]float32{r.X + float32(j)/float32(n-1)*w, r.Y + h - v/gmax*(h-2) - 1})
		}
		s.pts[i] = pts
		pt.StrokePolyline(pts, 1.5, cvDbgSeries[i].color.Alpha(0.9))
	}
}

// ---- scroll ----

// cvDbgScrollState is scrollDebugLog's store, read off the message list
// each frame the panel shows: the metrics, and a log of what moved it.
type cvDbgScrollState struct {
	thread     string
	off, size  float64
	vp         float64
	atEnd      bool
	scrolling  bool
	generating bool
	movedAt    time.Time
	wasSize    float64

	log  []cvDbgScrollEntry
	base time.Time

	// Formatted as the metrics change.
	stats   [4][]ui.Span
	metrics [3]string
	shown   [7]float64
	ready   bool
}

type cvDbgScrollEntry struct {
	trigger  string
	color    ui.Color
	elapsed  string
	action   string
	bottomPx string
}

func (s *cvDbgScrollState) clear() { s.log, s.base = s.log[:0], time.Time{} }

func (s *cvDbgScrollState) add(now time.Time, trigger, action string) {
	if len(s.log) == 0 {
		s.base = now
	}
	color := cvdcText
	for _, t := range cvDbgTriggers {
		if t.name == trigger {
			color = t.color
		}
	}
	if len(s.log) == cvDbgScrollN {
		copy(s.log, s.log[1:])
		s.log = s.log[:cvDbgScrollN-1]
	}
	s.log = append(s.log, cvDbgScrollEntry{
		trigger:  trigger,
		color:    color,
		elapsed:  strconv.FormatFloat(now.Sub(s.base).Seconds(), 'f', 2, 64) + "s",
		action:   action,
		bottomPx: "↕" + strconv.Itoa(int(math.Round(s.size-s.off-s.vp))) + "px",
	})
}

// sample reads the list, and logs what changed: entering a thread
// (initial), the content growing under a followed end (auto-content), the
// user scrolling and stopping (user-scroll, scroll-end), coming back to the
// end (auto-resume) and the turn starting or ending (state-change).
func (s *cvDbgScrollState) sample(c *ui.Context, a *App, ts *threadState) {
	now := c.Now()
	off, size, vp := ts.list.Metrics()
	atEnd := ts.list.AtEnd()
	gen := a.generating[ts.id]
	if s.thread != ts.id {
		s.thread, s.off, s.size, s.vp, s.atEnd, s.generating = ts.id, off, size, vp, atEnd, gen
		s.wasSize, s.scrolling = size, false
		s.add(now, "initial", "thread "+ts.id)
	}
	if gen != s.generating {
		s.generating = gen
		if gen {
			s.add(now, "state-change", "generating → YES")
		} else {
			s.add(now, "state-change", "generating → no")
		}
	}
	if off != s.off || size != s.size || vp != s.vp {
		grew := size != s.wasSize
		s.off, s.size, s.vp = off, size, vp
		switch {
		case grew && atEnd:
			s.add(now, "auto-content", "follow +"+strconv.Itoa(int(math.Round(size-s.wasSize)))+"px")
		case !grew && !s.scrolling:
			s.scrolling = true
			s.add(now, "user-scroll", "scroll start")
		}
		s.wasSize = size
		s.movedAt = now
		c.After(150 * time.Millisecond)
	}
	if s.scrolling && now.Sub(s.movedAt) >= 150*time.Millisecond {
		s.scrolling = false
		s.add(now, "scroll-end", "settled at "+strconv.Itoa(int(math.Round(off))))
	}
	if atEnd != s.atEnd {
		s.atEnd = atEnd
		if atEnd {
			s.add(now, "auto-resume", "at bottom")
		}
	}
	// The list lays out after this reads it: look again next frame
	// while it moves.
	if s.scrolling {
		c.AnimationFrame()
	}
	s.format()
}

func (s *cvDbgScrollState) format() {
	key := [7]float64{s.off, s.size, s.vp, cvDbgB2f(s.atEnd), cvDbgB2f(s.scrolling), cvDbgB2f(s.generating), 1}
	if s.ready && key == s.shown {
		return
	}
	s.ready, s.shown = true, key
	yn := func(on bool, yes, no string, cy, cn ui.Color) ui.Span {
		if on {
			return ui.Span{Text: yes, Weight: 700, Color: cy}
		}
		return ui.Span{Text: no, Weight: 700, Color: cn}
	}
	dist := int(math.Round(s.size - s.off - s.vp))
	dc := cvdcRed
	switch {
	case dist <= 100:
		dc = cvdcGreen
	case dist <= 300:
		dc = cvdcYellow
	}
	s.stats[0] = append(s.stats[0][:0], ui.Span{Text: "atBottom: ", Color: cvdcText}, yn(s.atEnd, "YES", "NO", cvdcGreen, cvdcRed))
	s.stats[1] = append(s.stats[1][:0], ui.Span{Text: "scrolling: ", Color: cvdcText}, yn(s.scrolling, "YES", "no", cvdcYellow, cvdcGray))
	s.stats[2] = append(s.stats[2][:0], ui.Span{Text: "generating: ", Color: cvdcText}, yn(s.generating, "YES", "no", cvdcBlue, cvdcGray))
	s.stats[3] = append(s.stats[3][:0], ui.Span{Text: "↕bottom: ", Color: cvdcText}, ui.Span{Text: strconv.Itoa(dist) + "px", Weight: 700, Color: dc})
	s.metrics[0] = "offset: " + strconv.Itoa(int(math.Round(s.off)))
	s.metrics[1] = "size: " + strconv.Itoa(int(math.Round(s.size)))
	s.metrics[2] = "viewport: " + strconv.Itoa(int(math.Round(s.vp)))
}

func cvDbgB2f(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

var cvDbgLogScroll ui.ScrollState

// view is ScrollDebugTab.
func (s *cvDbgScrollState) view(c *ui.Context) {
	if !s.ready {
		s.format()
	}
	ui.Row(c.Key("cv-dbg-sstats")).Wrap().Gap(14).Margin(0, 0, 6, 0).Children(func() {
		for i := range s.stats {
			ui.RichText(c, s.stats[i]...).NoWrap()
		}
	})
	ui.Row(c.Key("cv-dbg-smetrics")).Gap(14).Margin(0, 0, 4, 0).TextColor(cvdcMuted).FontSize(10).Children(func() {
		for _, m := range s.metrics {
			ui.Text(c, m).NoWrap()
		}
	})
	if s.size > 0 {
		ratio := min(s.vp/s.size, 1)
		top := 0.0
		if s.size > s.vp {
			top = s.off / (s.size - s.vp) * (1 - ratio)
		}
		bar := ui.Box(c.Key("cv-dbg-sbar")).Height(8).Background(cvdcLine).Radius(4).Clip().Margin(0, 0, 6, 0)
		bar.Children(func() {
			ui.Box(c).Absolute().LeftPercent(float32(top * 100)).WidthPercent(float32(ratio * 100)).MinWidth(4).Top(0).Bottom(0).
				Background(cvdcGreen).Radius(4)
		})
	}
	ui.Row(c.Key("cv-dbg-slegend")).Wrap().Gap(8).Margin(0, 0, 4, 0).FontSize(10).Children(func() {
		for _, t := range cvDbgTriggers {
			ui.Row(c.Key(t.name)).AlignItems(ui.Center).Gap(2).Children(func() {
				ui.Box(c).Size(8, 8).Radius(2).Background(t.color)
				ui.Text(c, t.name).TextColor(cvdcMuted).NoWrap()
			})
		}
	})
	n := len(s.log)
	if n > 0 {
		cvDbgLogScroll.Y = math.MaxFloat32
	}
	ui.Scroll(c.Key("cv-dbg-slog")).TrackScroll(&cvDbgLogScroll).MaxHeight(200).Grow(1).Shrink(1).
		BorderWidth(1, 0, 0, 0).BorderColor(cvdcLine).Padding(4, 0, 0, 0).Children(func() {
		if n == 0 {
			ui.Text(c, "No scroll events yet").TextColor(cvdcGray).TextAlign(ui.Center).Padding(8, 0).FillWidth()
			return
		}
		for i := range s.log {
			e := &s.log[i]
			ui.Row(c.Key(i)).Gap(6).LineHeight(1.6).Children(func() {
				ui.Text(c, e.elapsed).TextColor(cvdcGray).MinWidth(52).TextAlign(ui.End).NoWrap().Shrink(0)
				ui.Text(c, e.trigger).TextColor(cvdcBlack).Background(e.color).Radius(3).Padding(0, 4).FontWeight(600).
					MinWidth(90).TextAlign(ui.Center).FontSize(10).NoWrap().Shrink(0)
				ui.Text(c, e.action).TextColor(cvdcText).Grow(1).Shrink(1).MaxLines(1).NoWrap()
				ui.Text(c, e.bottomPx).TextColor(cvdcGray).MinWidth(60).TextAlign(ui.End).NoWrap().Shrink(0)
			})
		}
	})
}

// ---- SSE ----

// cvDbgSSEState is sseDebugStore: the /ws/debug-sse socket, open while
// the tab shows, and the lines it brought.
type cvDbgSSEState struct {
	mounted   bool
	cancel    context.CancelFunc
	connected bool
	entries   []cvDbgSSEEntry
	base      time.Time
	count     string
	countN    int

	scroll   ui.ScrollState
	auto     bool
	autoInit bool
	away     bool
	expanded int // index+1; 0 = none
	lastN    int
}

type cvDbgSSEEntry struct {
	t       time.Time
	line    string
	source  string
	typ     string
	summary string
	elapsed string
	color   ui.Color
	pretty  string
}

func (s *cvDbgSSEState) clear() {
	s.entries, s.base, s.expanded = s.entries[:0], time.Time{}, 0
}

// mount connects as the tab mounts and closes as it goes, as the tab's
// effect does; a socket that drops stays down until the tab mounts again.
func (s *cvDbgSSEState) mount(a *App, on bool) {
	if on == s.mounted {
		return
	}
	s.mounted = on
	if !on {
		if s.cancel != nil {
			s.cancel()
			s.cancel = nil
		}
		s.connected = false
		return
	}
	if !s.autoInit {
		s.auto, s.autoInit = true, true
	}
	if a.client == nil {
		return
	}
	ctx, cancel := context.WithCancel(a.ctx)
	s.cancel = cancel
	client := a.client
	go client.CVDebugSSE(ctx,
		func() { a.update(func() { s.connected = true }) },
		func(f api.CVDebugSSEFrame) {
			e := cvDbgParseSSE(f.Line, f.Source)
			e.t = time.Now()
			a.update(func() { s.add(e) })
		},
		func() {
			a.update(func() {
				s.connected = false
				if s.cancel != nil && ctx.Err() == nil {
					s.cancel = nil
				}
			})
		})
}

func (s *cvDbgSSEState) add(e cvDbgSSEEntry) {
	if len(s.entries) == 0 {
		s.base = e.t
	}
	e.elapsed = strconv.FormatFloat(e.t.Sub(s.base).Seconds(), 'f', 2, 64) + "s"
	s.entries = append(s.entries, e)
}

// cvDbgParseSSE is parseSSELine: the event's type and a one-line summary.
func cvDbgParseSSE(line, source string) cvDbgSSEEntry {
	e := cvDbgSSEEntry{line: line, source: source}
	data := strings.TrimSpace(strings.TrimPrefix(line, "data: "))
	if !strings.HasPrefix(line, "data: ") {
		data = line
	}
	defer func() {
		switch {
		case source == "injected":
			e.color = cvdcRed
		case source == "delta":
			e.color = cvdcSky
		default:
			if c, ok := cvDbgEventColors[e.typ]; ok {
				e.color = c
			} else {
				e.color = cvdcMuted
			}
		}
	}()
	if data == "[DONE]" {
		e.typ, e.summary = "[DONE]", "Stream ended"
		return e
	}
	var v map[string]any
	if json.Unmarshal([]byte(data), &v) != nil || v == nil {
		e.typ, e.summary = "raw", cvDbgSlice(line, 80)
		return e
	}
	str := func(m map[string]any, k string) string {
		s, _ := m[k].(string)
		return s
	}
	if source == "delta" {
		e.typ = str(v, "type")
		if e.typ == "" {
			e.typ = "?"
		}
		sum := "[?]"
		if pi, ok := v["partIndex"]; ok && pi != nil {
			sum = "[" + cvDbgJSString(pi) + "]"
		}
		if t := str(v, "partType"); t != "" {
			sum += " " + t
		}
		if t := str(v, "state"); t != "" {
			sum += " state=" + t
		}
		if t, ok := v["text"]; ok && cvDbgTruthy(t) {
			sum += ` "` + cvDbgSlice(cvDbgJSString(t), 40) + `"`
		}
		if t := str(v, "inputKey"); t != "" {
			sum += " key=" + t
		}
		e.summary = sum
		return e
	}
	e.typ = str(v, "type")
	if e.typ == "" {
		e.typ = str(v, "object")
	}
	if e.typ == "" {
		e.typ = "?"
	}
	var sum string
	if id := str(v, "item_id"); id != "" {
		sum += "[…" + cvDbgTail(id, 8) + "]"
	}
	if item, ok := v["item"].(map[string]any); ok {
		if t := str(item, "type"); t != "" {
			sum += " item.type=" + t
		}
		if id := str(item, "id"); id != "" {
			sum += " item.id=…" + cvDbgTail(id, 8)
		}
	}
	if str(v, "object") == "chat.completion.chunk" {
		if ch, ok := v["choices"].([]any); ok && len(ch) > 0 {
			if c0, ok := ch[0].(map[string]any); ok {
				if delta, ok := c0["delta"].(map[string]any); ok {
					if keys := cvDbgKeys(data); keys != "" {
						sum += " delta={" + keys + "}"
					}
					if t := str(delta, "content"); t != "" {
						sum += ` "` + cvDbgSlice(t, 30) + `"`
					}
					if t := str(delta, "reasoning_content"); t != "" {
						sum += ` reasoning="` + cvDbgSlice(t, 30) + `"`
					}
				}
			}
		}
	}
	if d, ok := v["delta"]; ok && cvDbgTruthy(d) {
		sum += ` "` + cvDbgSlice(cvDbgJSString(d), 40) + `"`
	}
	e.summary = strings.TrimSpace(sum)
	return e
}

// cvDbgKeys is Object.keys(choices[0].delta).join(","), in the source's
// order, which a map loses.
func cvDbgKeys(data string) string {
	var v struct {
		Choices []struct {
			Delta json.RawMessage `json:"delta"`
		} `json:"choices"`
	}
	if json.Unmarshal([]byte(data), &v) != nil || len(v.Choices) == 0 {
		return ""
	}
	dec := json.NewDecoder(strings.NewReader(string(v.Choices[0].Delta)))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return ""
	}
	var keys []string
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			break
		}
		if k, ok := t.(string); ok {
			keys = append(keys, k)
		}
		var skip json.RawMessage
		if dec.Decode(&skip) != nil {
			break
		}
	}
	return strings.Join(keys, ",")
}

func cvDbgTruthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case string:
		return x != ""
	case float64:
		return x != 0
	case bool:
		return x
	}
	return true
}

// cvDbgJSString is String(v) as JavaScript writes it.
func cvDbgJSString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	case nil:
		return "null"
	case []any:
		parts := make([]string, len(x))
		for i, p := range x {
			parts[i] = cvDbgJSString(p)
		}
		return strings.Join(parts, ",")
	}
	return "[object Object]"
}

// cvDbgSlice is s.slice(0, n), in UTF-16 units as JavaScript counts.
func cvDbgSlice(s string, n int) string {
	units := 0
	for i, r := range s {
		w := 1
		if r > 0xffff {
			w = 2
		}
		if units+w > n {
			return s[:i]
		}
		units += w
	}
	return s
}

// cvDbgTail is s.slice(-n) for the ASCII ids it reads.
func cvDbgTail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

func cvDbgPretty(line string) string {
	d := strings.TrimPrefix(line, "data: ")
	var v any
	if json.Unmarshal([]byte(d), &v) != nil {
		return line
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, []byte(strings.TrimSpace(d)), "", "  "); err != nil {
		return line
	}
	return buf.String()
}

// view is SSEDebugTab: the status, the count, Auto-scroll, and the
// virtualized rows.
func (s *cvDbgSSEState) view(c *ui.Context) {
	n := len(s.entries)
	if n != s.countN || s.count == "" {
		s.countN, s.count = n, strconv.Itoa(n)+" events"
	}
	ui.Row(c.Key("cv-dbg-ssehead")).Gap(10).Margin(0, 0, 6, 0).AlignItems(ui.Center).Children(func() {
		if s.connected {
			ui.RichText(c, cvDbgConn[0]...).NoWrap()
		} else {
			ui.RichText(c, cvDbgConn[1]...).NoWrap()
		}
		ui.Text(c, s.count).TextColor(cvdcMuted).NoWrap()
		was := s.auto
		cb := ui.CheckboxBase(c.Key("cv-dbg-auto"), &s.auto).Gap(4).AlignItems(ui.Center).Cursor(ui.CursorPointer).FocusRing(false)
		cb.Children(func() {
			cvDbgCheck(c, s.auto)
			ui.Text(c, "Auto-scroll").TextColor(cvdcMuted).NoWrap()
		})
		if s.auto != was {
			s.away = !s.auto
		}
	})

	// Following the end, and leaving it as the user scrolls away from it.
	if s.scroll.MaxY > 0 || s.scroll.Y > 0 {
		atBottom := s.scroll.MaxY-s.scroll.Y < 30
		if !atBottom && !s.away && s.lastN == n {
			s.away, s.auto = true, false
		} else if atBottom && s.away {
			s.away, s.auto = false, true
		}
	}
	if s.auto && (n != s.lastN || s.scroll.Y != s.scroll.MaxY) {
		s.scroll.Y = math.MaxFloat32
	}
	s.lastN = n

	list := ui.Scroll(c.Key("cv-dbg-sselist")).TrackScroll(&s.scroll).MaxHeight(cvDbgSSEListH).Grow(1).Shrink(1).
		BorderWidth(1, 0, 0, 0).BorderColor(cvdcLine)
	list.Children(func() {
		if n == 0 {
			ui.Text(c, "Waiting for SSE events… Send a message to start streaming.").TextColor(cvdcGray).
				TextAlign(ui.Center).Padding(16, 0).FillWidth()
			return
		}
		top := s.scroll.Y
		if top > s.scroll.MaxY {
			top = s.scroll.MaxY
		}
		first := max(0, int(top/cvDbgSSERow)-cvDbgSSEScan)
		last := min(n, int(math.Ceil(float64(top+cvDbgSSEListH)/cvDbgSSERow))+cvDbgSSEScan)
		if s.auto {
			last = n
			first = max(0, n-(cvDbgSSEListH/cvDbgSSERow)-cvDbgSSEScan)
		}
		if first > 0 {
			ui.Box(c.Key("pre")).Height(float32(first * cvDbgSSERow)).Shrink(0)
		}
		for i := first; i < last; i++ {
			s.row(c, i)
		}
		if last < n {
			ui.Box(c.Key("post")).Height(float32((n - last) * cvDbgSSERow)).Shrink(0)
		}
	})
}

var cvDbgConn = [2][]ui.Span{
	{{Text: "Status: ", Color: cvdcText}, {Text: "Connected", Weight: 700, Color: cvdcGreen}},
	{{Text: "Status: ", Color: cvdcText}, {Text: "Disconnected", Weight: 700, Color: cvdcRed}},
}

// cvDbgCheck is the 13px check box Chromium draws with accent-color
// #4ade80.
func cvDbgCheck(c *ui.Context, on bool) {
	b := ui.Box(c).Size(13, 13).Radius(2).Shrink(0).AlignItems(ui.Center).Justify(ui.Center)
	if on {
		b.Background(cvdcGreen).Children(func() {
			ui.Icon(c, cvdiCheck).Size(11, 11).TextColor(cvdcBlack)
		})
		return
	}
	b.Border(1, ui.Hex("#767676")).Background(cvdcWhite)
}

func (s *cvDbgSSEState) row(c *ui.Context, i int) {
	e := &s.entries[i]
	open := s.expanded == i+1
	box := ui.Column(c.Key(i)).Shrink(0)
	switch e.source {
	case "injected":
		box.Background(cvdcInjBg)
	case "delta":
		box.Background(cvdcDeltaBg)
	}
	box.Children(func() {
		r := ui.ButtonBase(c.Key("r")).Height(cvDbgSSERow).Gap(6).AlignItems(ui.Center).Justify(ui.Start).Cursor(ui.CursorPointer).FocusRing(false)
		r.Children(func() {
			ui.Text(c, e.elapsed).TextColor(cvdcGray).MinWidth(48).TextAlign(ui.End).NoWrap().Shrink(0)
			switch e.source {
			case "injected":
				ui.Text(c, "INJ").TextColor(cvdcRed).FontSize(9).FontWeight(700).NoWrap().Shrink(0)
			case "delta":
				ui.Text(c, "Δ").TextColor(cvdcSky).FontSize(9).FontWeight(700).NoWrap().Shrink(0)
			}
			ui.Text(c, e.typ).TextColor(e.color).FontWeight(600).MaxWidth(260).MaxLines(1).NoWrap().Shrink(0)
			ui.Text(c, e.summary).TextColor(cvdcGray).Grow(1).Shrink(1).MaxLines(1).NoWrap().TextAlign(ui.Start)
		})
		if r.Clicked() {
			if open {
				s.expanded = 0
			} else {
				s.expanded = i + 1
				if e.pretty == "" {
					e.pretty = cvDbgPretty(e.line)
				}
			}
		}
		if open {
			ui.Scroll(c.Key("pre")).MaxHeight(200).Margin(0, 0, 4, 54).Padding(6).Background(cvdcFaint).Radius(4).Children(func() {
				ui.RichText(c, ui.Span{Text: cvDbgBreakAll(e.pretty), Size: 10, Color: cvdcPre})
			})
		}
	})
}

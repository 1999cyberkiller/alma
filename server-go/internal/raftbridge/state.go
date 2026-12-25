package raftbridge

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// The SDK's state session (RaftStateSession + SeenFrontier) as the bridge
// uses it, saved where raft-bridge.ts's file store keeps it:
// ~/.config/astra-app/raft-state-<sha256(credential)[:12]>.json, so Node and Go
// read and write the same file.

const stateSchema = "raft-sdk-state.v1"

// StatePath is raft-bridge.ts's stateFile.
func StatePath(home, cred string) string {
	sum := sha256.Sum256([]byte(cred))
	return filepath.Join(home, ".config", "astra-app", "raft-state-"+hex.EncodeToString(sum[:])[:12]+".json")
}

// targetSeen is one target's frontier record ("" context: null).
type targetSeen struct {
	upTo     float64 // 0: none
	upToCtx  string
	exact    map[float64]bool
	exactCtx string
}

// session is the cursor, the frontier and the held sends.
type session struct {
	path string

	mu            sync.Mutex
	loaded        bool
	version       *float64
	cursor        *float64
	pending       *float64
	targets       map[string]*targetSeen
	order         []string // targets in insertion order
	aliases       *jsonx.Object
	context       string
	observations  any
	reads         any
	continuations []any
	dirty         bool
}

func newSession(path string) *session {
	return &session{path: path, targets: map[string]*targetSeen{}, aliases: jsonx.NewObject()}
}

func positiveInt(v any) (float64, bool) {
	n, ok := v.(float64)
	return n, ok && n > 0 && n == math.Trunc(n) && !math.IsInf(n, 0)
}

func ctxOf(v any) string {
	s, _ := v.(string)
	return s
}

func nonNegInt(v any) bool {
	n, ok := v.(float64)
	return ok && n >= 0 && n == math.Trunc(n) && !math.IsInf(n, 0)
}

// ensureLoaded is ensureLoaded + parseRaftState: an unreadable or foreign
// file starts from an empty state.
func (s *session) ensureLoaded() {
	if s.loaded {
		return
	}
	s.loaded = true
	data, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	v, err := jsonx.Parse(data)
	if err != nil {
		return
	}
	o, _ := jsonx.AsObject(v)
	if o == nil || o.Val("schema") != stateSchema || !nonNegInt(o.Val("version")) {
		return
	}
	for _, k := range []string{"cursor", "pendingCursor"} {
		if c := o.Val(k); c != nil && !nonNegInt(c) {
			return
		}
	}
	ver := o.Val("version").(float64)
	s.version = &ver
	if c, ok := o.Val("cursor").(float64); ok {
		s.cursor = &c
	}
	if c, ok := o.Val("pendingCursor").(float64); ok {
		s.pending = &c
	}
	if f, _ := jsonx.AsObject(o.Val("frontier")); f != nil && f.Val("version") == float64(1) {
		s.absorb(f)
	}
	if cs, ok := o.Val("continuations").([]any); ok {
		for _, c := range cs {
			co, _ := jsonx.AsObject(c)
			if co != nil && isStr(co, "target") && isStr(co, "idempotencyKey") && isStr(co, "contentHash") && isStr(co, "heldAt") {
				s.continuations = append(s.continuations, co)
			}
		}
	}
}

// absorb is SeenFrontier.absorb into an empty frontier; observations and
// reads (which Alma never books) are kept as they were.
func (s *session) absorb(f *jsonx.Object) {
	if al, _ := jsonx.AsObject(f.Val("aliases")); al != nil {
		for _, k := range al.Keys() {
			if c, ok := al.Val(k).(string); ok && k != "" && c != "" && c != k {
				s.aliases.Set(k, c)
			}
		}
	}
	if ts, _ := jsonx.AsObject(f.Val("targets")); ts != nil {
		for _, k := range ts.Keys() {
			st, _ := jsonx.AsObject(ts.Val(k))
			if st == nil {
				continue
			}
			if n, ok := positiveInt(st.Val("upTo")); ok {
				s.bookUpTo(k, n, ctxOf(st.Val("upToContextId")))
			}
			if ex, ok := st.Val("exact").([]any); ok {
				var seqs []float64
				for _, e := range ex {
					if n, ok := e.(float64); ok {
						seqs = append(seqs, n)
					}
				}
				s.bookExact(k, seqs, ctxOf(st.Val("exactContextId")))
			}
		}
	}
	if obs, ok := f.Val("observations").([]any); ok && len(obs) > 0 {
		s.observations = obs
	}
	if rs, ok := f.Val("reads").([]any); ok && len(rs) > 0 {
		s.reads = rs
	}
	s.context = ctxOf(f.Val("contextId"))
}

func (s *session) canonical(target string) string {
	if c, ok := s.aliases.Val(target).(string); ok {
		return c
	}
	return target
}

func (s *session) state(target string) *targetSeen {
	t := s.targets[target]
	if t == nil {
		t = &targetSeen{exact: map[float64]bool{}}
		s.targets[target] = t
		s.order = append(s.order, target)
	}
	return t
}

// bookUpTo is SeenFrontier.bookUpTo.
func (s *session) bookUpTo(target string, seq float64, ctx string) {
	if _, ok := positiveInt(seq); !ok {
		return
	}
	t := s.state(s.canonical(target))
	if len(t.exact) > 0 && t.exactCtx != ctx {
		clear(t.exact)
	}
	if t.upTo == 0 || t.upToCtx != ctx || seq > t.upTo {
		t.upTo = seq
	}
	t.upToCtx, t.exactCtx = ctx, ctx
	for e := range t.exact {
		if e <= t.upTo {
			delete(t.exact, e)
		}
	}
}

// bookExact is SeenFrontier.bookExact.
func (s *session) bookExact(target string, seqs []float64, ctx string) {
	t := s.state(s.canonical(target))
	if t.exactCtx != ctx {
		clear(t.exact)
		t.exactCtx = ctx
	}
	floor := 0.0
	if t.upToCtx == ctx {
		floor = t.upTo
	}
	for _, q := range seqs {
		if _, ok := positiveInt(q); !ok || (floor > 0 && q <= floor) {
			continue
		}
		t.exact[q] = true
	}
	if len(t.exact) > 2500 {
		keep := sortedSeqs(t.exact)
		keep = keep[len(keep)-2500:]
		clear(t.exact)
		for _, q := range keep {
			t.exact[q] = true
		}
	}
}

func sortedSeqs(m map[float64]bool) []float64 {
	out := make([]float64, 0, len(m))
	for q := range m {
		out = append(out, q)
	}
	sort.Float64s(out)
	return out
}

// recordExactSeen books a checked batch's seqs, per target.
func (s *session) recordExactSeen(ms []*message) {
	by := map[string][]float64{}
	var order []string
	for _, m := range ms {
		if math.IsNaN(m.seq) {
			continue
		}
		if _, ok := by[m.target]; !ok {
			order = append(order, m.target)
		}
		by[m.target] = append(by[m.target], m.seq)
	}
	for _, t := range order {
		s.bookExact(t, by[t], s.context)
	}
}

// recordHeld is SeenFrontier.recordHeld for a held send's context, which
// the bridge hands to the model as the next turn.
func (s *session) recordHeld(target string, h *held) bool {
	if h.withheld || !h.contextComplete || h.seenUpToSeq == nil {
		return false
	}
	s.bookUpTo(target, *h.seenUpToSeq, s.context)
	return true
}

// attest sets a send's seenUpToSeq / seenExactSeqs (attestation).
func (s *session) attest(body *jsonx.Object, target string) {
	t := s.targets[s.canonical(target)]
	if t == nil {
		return
	}
	var upTo float64
	if (s.context == "" || t.upToCtx == s.context) && t.upTo > 0 {
		upTo = t.upTo
		body.Set("seenUpToSeq", upTo)
	}
	if s.context != "" && t.exactCtx != s.context {
		return
	}
	var exact []any
	for _, q := range sortedSeqs(t.exact) {
		if upTo == 0 || q > upTo {
			exact = append(exact, q)
		}
	}
	if len(exact) > 2500 {
		exact = exact[:2500]
	}
	if len(exact) > 0 {
		body.Set("seenExactSeqs", exact)
	}
}

// setPending is setPending.
func (s *session) setPending(c *float64) {
	if c == nil || (s.pending != nil && *s.pending == *c) {
		return
	}
	v := *c
	s.pending = &v
	s.dirty = true
}

// commit is commit(cursor): nil commits the pending cursor.
func (s *session) commit(c *float64) *float64 {
	next := c
	if next == nil {
		next = s.pending
	}
	if next == nil {
		return nil
	}
	if s.cursor == nil || *next > *s.cursor {
		v := *next
		s.cursor = &v
	}
	if s.pending != nil && *s.pending <= *s.cursor {
		s.pending = nil
	}
	s.dirty = true
	return s.cursor
}

// contentHash is hashRaftSendContent for a text send.
func contentHash(target, content string) string {
	sum := sha256.Sum256([]byte(target + "\n\n" + content))
	return hex.EncodeToString(sum[:])
}

func (s *session) rememberContinuation(target, key, hash string, now time.Time) {
	var kept []any
	for _, c := range s.continuations {
		co, _ := jsonx.AsObject(c)
		if !(co.Val("target") == target && co.Val("contentHash") == hash) {
			kept = append(kept, c)
		}
	}
	e := jsonx.NewObject()
	e.Set("target", target)
	e.Set("idempotencyKey", key)
	e.Set("contentHash", hash)
	e.Set("heldAt", now.UTC().Format("2006-01-02T15:04:05.000Z"))
	kept = append(kept, e)
	var idx []int
	for i, c := range kept {
		co, _ := jsonx.AsObject(c)
		if co.Val("target") == target {
			idx = append(idx, i)
		}
	}
	if drop := len(idx) - 3; drop > 0 {
		gone := map[int]bool{}
		for _, i := range idx[:drop] {
			gone[i] = true
		}
		var next []any
		for i, c := range kept {
			if !gone[i] {
				next = append(next, c)
			}
		}
		kept = next
	}
	if len(kept) > 20 {
		kept = kept[len(kept)-20:]
	}
	s.continuations = kept
	s.dirty = true
}

func (s *session) forgetContinuation(target, hash string) {
	var kept []any
	for _, c := range s.continuations {
		co, _ := jsonx.AsObject(c)
		if !(co.Val("target") == target && co.Val("contentHash") == hash) {
			kept = append(kept, c)
		}
	}
	if len(kept) != len(s.continuations) {
		s.dirty = true
	}
	s.continuations = kept
}

func numOrNull(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}

// snapshot is RaftStateSession.snapshot.
func (s *session) snapshot(version float64) *jsonx.Object {
	targets := jsonx.NewObject()
	for _, k := range s.order {
		t := s.targets[k]
		o := jsonx.NewObject()
		if t.upTo > 0 {
			o.Set("upTo", t.upTo)
		}
		if len(t.exact) > 0 {
			var ex []any
			for _, q := range sortedSeqs(t.exact) {
				ex = append(ex, q)
			}
			o.Set("exact", ex)
		}
		if t.upTo > 0 && t.upToCtx != "" {
			o.Set("upToContextId", t.upToCtx)
		}
		if len(t.exact) > 0 && t.exactCtx != "" {
			o.Set("exactContextId", t.exactCtx)
		}
		targets.Set(k, o)
	}
	f := jsonx.NewObject()
	f.Set("version", float64(1))
	f.Set("targets", targets)
	f.Set("aliases", s.aliases)
	if s.context != "" {
		f.Set("contextId", s.context)
	}
	if s.observations != nil {
		f.Set("observations", s.observations)
	}
	if s.reads != nil {
		f.Set("reads", s.reads)
	}
	o := jsonx.NewObject()
	o.Set("schema", stateSchema)
	o.Set("version", version)
	o.Set("cursor", numOrNull(s.cursor))
	o.Set("pendingCursor", numOrNull(s.pending))
	o.Set("frontier", f)
	cs := s.continuations
	if cs == nil {
		cs = []any{}
	}
	o.Set("continuations", cs)
	return o
}

// save is save(): one attempt when dirty, written as the Node store writes
// it (a 0600 temp file renamed into place).
func (s *session) save() error {
	if !s.dirty {
		return nil
	}
	next := 1.0
	if s.version != nil {
		next = *s.version + 1
	}
	data := jsonx.Marshal(s.snapshot(next))
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return err
	}
	s.version = &next
	s.dirty = false
	return nil
}

// trimmed reports whether a credential has text (the bridge's own check).
func trimmed(s string) string { return strings.TrimSpace(s) }

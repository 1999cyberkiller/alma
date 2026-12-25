package turnprep

// G7 step 4.2h: the pre-send compaction's wire (presendInGo: the decision's
// inputs, the summary model, the archive, the model), compared with Node's
// and adopted when they agree. Go builds the thread, the active path's rows,
// the system prompt (the composed head: prepare reads it right after the
// references), the fixed overhead (estimateTokensFromText of that prompt
// plus the tool definitions' estimate), the window, the threshold and the
// kept messages (4.2d's), the archive and the model string. 4.3 step 3
// (wirestate.go) builds what was borrowed: toolDefinitionTokens, wireRatio,
// thrash and the summary model block.

import (
	"bytes"
	"encoding/json"
	"log"
	"path/filepath"

	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

// PresendInputs is what Go reads for the wire when turn_prompt comes in.
type PresendInputs struct {
	Rows           []any
	Model          string
	ArchiveRoot    string
	ArchiveEnabled bool
	// G7 4.3 step 3 (wirestate.go): the row's metadata.wireTokenRatio
	// (StoredWireRatio) and the summary block (PresendSummary), or why not.
	StoredWireRatio         any
	WireWhy                 string
	Summary                 *jsonx.Object
	SummaryWhy              string
	CrossModelFamily        bool
	ExcludedImageTokenDelta int
}

// presendBorrow is one wire field Go took from Node's, and why.
type presendBorrow struct{ field, why string }

// ArchiveRoot is compactionArchiveRoot() under home.
func ArchiveRoot(home string) string {
	return filepath.Join(home, ".config", "astra-app", "compaction-archive")
}

// orNumber is `v || d` for a settings number.
func orNumber(v any, d float64) any {
	if jsonx.Truthy(v) {
		return v
	}
	return d
}

// buildPresend is Go's wire over Node's (the fields Go cannot build
// borrowed, see wirestate.go), or why Go has none. p is the turn_run (its
// tools and initialActiveTools price the tool definitions).
func buildPresend(q *Request, p *nodebridge.TurnPrepareResponse, node *jsonx.Object) (*jsonx.Object, []presendBorrow, string) {
	switch {
	case q.Presend == nil:
		if q.PresendWhy != "" {
			return nil, nil, q.PresendWhy
		}
		return nil, nil, "no history section"
	case q.HeadWhy != "" || q.Head == nil:
		return nil, nil, "head not composed"
	case q.Compact == nil || q.Compact.Settings == nil || q.Compact.Window == nil:
		return nil, nil, "auto compact settings or window not built"
	}
	nd, ok := jsonx.AsObject(node.Val("decide"))
	if !ok {
		return nil, nil, "no decide block"
	}
	var borrows []presendBorrow
	tdt, why := goToolDefinitionTokens(q, p)
	if why != "" {
		if tdt, ok = nd.Val("toolDefinitionTokens").(float64); !ok {
			return nil, nil, "tool definition tokens not a number"
		}
		borrows = append(borrows, presendBorrow{"decide.toolDefinitionTokens", why})
	}
	sys := q.Head.SystemPrompt
	d := jsonx.NewObject()
	d.Set("threadId", q.ThreadID)
	d.Set("rows", q.Presend.Rows)
	d.Set("systemPrompt", sys)
	d.Set("toolDefinitionTokens", tdt)
	d.Set("fixedOverheadTokens", float64(acpsession.EstimateTokens(sys))+tdt)
	d.Set("contextWindow", *q.Compact.Window)
	d.Set("threshold", orNumber(q.Compact.Settings.Val("threshold"), 80))
	d.Set("configuredKeepRecentMessages", orNumber(q.Compact.Settings.Val("keepRecentMessages"), 4))
	borrow := func(k, why string) {
		if v, has := nd.Get(k); has {
			d.Set(k, v)
		}
		borrows = append(borrows, presendBorrow{"decide." + k, why})
	}
	// A Go-only restart left Go's copy empty while Node kept its own:
	// the first compare of a thread seeds Go's from Node's (logged). Node's
	// decide always has its wireRatio; the compose shadow's (an empty
	// decide) has none and must not leave an empty entry behind.
	if !genKilled("ALMA_NODE_GEN_WIRE_RATIO") && q.Presend.WireWhy == "" && !genKilled("ALMA_NODE_GEN_PRESEND_LEFTOVERS") && nd.Has("wireRatio") &&
		seedWireState(q.ThreadID, q.Presend.StoredWireRatio, nd.Val("wireRatio"), nd.Val("thrash"), nd.Val("thrashSuspendedAtTokens")) {
		log.Printf("[GoPrepare] thread %s: wire ratio and thrash seeded from Node (Go's copy had no entry: a Go-only restart)", q.ThreadID)
	}
	switch {
	case genKilled("ALMA_NODE_GEN_WIRE_RATIO"):
		borrow("wireRatio", "ALMA_NODE_GEN_WIRE_RATIO")
	case q.Presend.WireWhy != "":
		borrow("wireRatio", q.Presend.WireWhy)
	default:
		d.Set("wireRatio", WireRatioFor(q.ThreadID, q.Presend.StoredWireRatio))
	}
	leftovers := genKilled("ALMA_NODE_GEN_PRESEND_LEFTOVERS")
	if leftovers {
		borrow("thrash", "ALMA_NODE_GEN_PRESEND_LEFTOVERS")
		if nd.Has("thrashSuspendedAtTokens") {
			borrow("thrashSuspendedAtTokens", "ALMA_NODE_GEN_PRESEND_LEFTOVERS")
		}
	} else {
		d.Set("thrash", ThrashFor(q.ThreadID))
		if at := ThrashSuspendedAtFor(q.ThreadID); at > 0 {
			d.Set("thrashSuspendedAtTokens", at)
		}
	}
	if q.Presend.CrossModelFamily {
		d.Set("crossModelFamily", true)
	}
	if q.Presend.ExcludedImageTokenDelta != 0 {
		d.Set("excludedImageTokenDelta", float64(q.Presend.ExcludedImageTokenDelta))
	}
	w := jsonx.NewObject()
	w.Set("decide", d)
	switch {
	case !leftovers && q.Presend.Summary != nil:
		w.Set("summary", q.Presend.Summary)
	default:
		why := q.Presend.SummaryWhy
		if leftovers {
			why = "ALMA_NODE_GEN_PRESEND_LEFTOVERS"
		}
		if v, has := node.Get("summary"); has {
			w.Set("summary", v)
		}
		borrows = append(borrows, presendBorrow{"summary", why})
	}
	a := jsonx.NewObject()
	a.Set("root", q.Presend.ArchiveRoot)
	a.Set("enabled", q.Presend.ArchiveEnabled)
	w.Set("archive", a)
	w.Set("model", q.Presend.Model)
	return w, borrows, ""
}

// goToolDefinitionTokens is the turn's toolDefinitionTokens priced in Go,
// or why it stays Node's: the turn_tools answer's names must be the
// turn_run's tools (checkTools agreed and adopted them).
func goToolDefinitionTokens(q *Request, p *nodebridge.TurnPrepareResponse) (float64, string) {
	if genKilled("ALMA_NODE_GEN_TOOL_TOKENS") {
		return 0, "ALMA_NODE_GEN_TOOL_TOKENS"
	}
	if q.Tools == nil || len(q.Tools) != len(p.Tools) {
		return 0, "tools not Go's"
	}
	for i, t := range p.Tools {
		if t.Name != q.Tools[i] {
			return 0, "tools not Go's"
		}
	}
	if goACPNoTools(p) {
		return 0, ""
	}
	return ToolDefinitionTokens(mcpKnown(q, p.Tools), p.InitialActiveTools)
}

// goACPNoTools (G419): an ACP turn the Go server runs, with no MCP tool
// among its keys (or noTools). Node holds no session for the agent, so
// prepare's selectedTools (acpSession?.provider.tools) is undefined: its
// toolDefinitionTokens is 0 and compactOverheadForWire's tools null. Go
// gave such a go-started send back to Node ("compactOverhead (no tools)").
func goACPNoTools(p *nodebridge.TurnPrepareResponse) bool {
	return p.ACP != nil && len(p.Tools) == 0
}

// mcpKnown marks the MCP tools Node sent without their mcp entry (Node
// calls them itself this turn) that Go's catalog has as written (q.MCPDefs):
// getMCPToolSet's tool object is the same either way, so Go prices them.
// The resource tools stay as Node sent them.
func mcpKnown(q *Request, tools []nodebridge.TurnTool) []nodebridge.TurnTool {
	var out []nodebridge.TurnTool
	for i, t := range tools {
		def, ok := q.MCPDefs[t.Name]
		if t.MCP != nil || t.Builtin != "" || !ok || def.MCP == nil || def.MCP.Tool == "" || def.Type != t.Type || def.Description != t.Description ||
			!bytes.Equal(def.InputSchema, t.InputSchema) {
			continue
		}
		if out == nil {
			out = append([]nodebridge.TurnTool{}, tools...)
		}
		out[i].MCP = def.MCP
	}
	if out == nil {
		return tools
	}
	return out
}

func checkPresend(q *Request, p *nodebridge.TurnPrepareResponse) Outcome {
	o := Outcome{Part: "presend"}
	v, err := jsonx.Parse(p.PresendInGo)
	node, ok := jsonx.AsObject(v)
	if err != nil || !ok {
		o.Why = "bad presendInGo"
		return o
	}
	w, borrows, why := buildPresend(q, p, node)
	if w == nil {
		o.Why = why
		return o
	}
	for _, b := range borrows {
		log.Printf("[GoPrepare] thread %s: presend borrows %s (%s)", q.ThreadID, b.field, b.why)
	}
	a, b := jsonx.Marshal(w), jsonx.Marshal(node)
	if !bytes.Equal(a, b) {
		o.Diff = firstDiff(a, b)
		return o
	}
	o.Agrees = true
	p.PresendInGo = json.RawMessage(a) // adopted
	return o
}

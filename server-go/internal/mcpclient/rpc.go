// Package mcpclient owns Alma's MCP client connections when the Go server
// runs: it reads ~/.config/astra-app/mcp.json, connects to every configured
// server (stdio, Streamable HTTP, legacy SSE), keeps their tools and
// resources, and answers the /api/mcp-client routes. It is a port of
// electron/mcp-client.ts (MCPClientManager) on top of the official
// TypeScript SDK's client behavior (@modelcontextprotocol/sdk 1.24): same
// handshake, timeouts and error messages. Messages are kept as jsonx values
// so tool schemas and results keep the key order servers send.
package mcpclient

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// transport carries JSON-RPC messages (Transport in the SDK).
type transport interface {
	// start connects; received messages go to the handlers given at
	// construction.
	start(ctx context.Context) error
	send(ctx context.Context, msg *jsonx.Object) error
	setProtocolVersion(v string)
	close()
}

// handlers are a transport's callbacks.
type handlers struct {
	onMessage func(msg *jsonx.Object)
	onClose   func()
}

// McpError is the SDK's McpError: "MCP error <code>: <message>".
type McpError struct {
	Code    float64
	Message string
	Data    any
}

func (e *McpError) Error() string {
	return "MCP error " + jsonx.FormatNumber(e.Code) + ": " + e.Message
}

var (
	errConnectionClosed = &McpError{Code: -32000, Message: "Connection closed"}
	errRequestTimeout   = &McpError{Code: -32001, Message: "Request timed out"}
)

// defaultRequestTimeout is DEFAULT_REQUEST_TIMEOUT_MSEC.
const defaultRequestTimeout = 60 * time.Second

// rpc is the SDK's Protocol: request/response correlation over a transport.
type rpc struct {
	t transport

	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan rpcResult
	closed  bool
	done    chan struct{}

	// onNotification runs for every server notification, on its own
	// goroutine (a handler may itself send requests).
	onNotification func(method string, params *jsonx.Object)
}

type rpcResult struct {
	result any
	err    error
}

func newRPC() *rpc {
	return &rpc{pending: map[int64]chan rpcResult{}, done: make(chan struct{})}
}

func (r *rpc) setNotificationHandler(h func(method string, params *jsonx.Object)) {
	r.mu.Lock()
	r.onNotification = h
	r.mu.Unlock()
}

func (r *rpc) handlers() handlers {
	return handlers{onMessage: r.handle, onClose: r.onClosed}
}

func (r *rpc) onClosed() {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	pending := r.pending
	r.pending = map[int64]chan rpcResult{}
	close(r.done)
	r.mu.Unlock()
	for _, ch := range pending {
		ch <- rpcResult{err: errConnectionClosed}
	}
}

func messageID(v any) (int64, bool) {
	f, ok := v.(float64)
	if !ok || f != math.Trunc(f) {
		return 0, false
	}
	return int64(f), true
}

func (r *rpc) handle(msg *jsonx.Object) {
	method, isReq := msg.Val("method").(string)
	idv, hasID := msg.Get("id")
	switch {
	case isReq && hasID && idv != nil:
		// A request from the server: the SDK answers ping; with no client
		// capabilities everything else is "Method not found".
		resp := jsonx.NewObject()
		resp.Set("jsonrpc", "2.0")
		resp.Set("id", idv)
		if method == "ping" {
			resp.Set("result", jsonx.NewObject())
		} else {
			e := jsonx.NewObject()
			e.Set("code", -32601)
			e.Set("message", "Method not found")
			resp.Set("error", e)
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			_ = r.t.send(ctx, resp)
		}()
	case isReq:
		params, _ := jsonx.AsObject(msg.Val("params"))
		r.mu.Lock()
		h := r.onNotification
		r.mu.Unlock()
		if h != nil {
			go h(method, params)
		}
	case hasID && (msg.Has("result") || msg.Has("error")):
		id, ok := messageID(idv)
		if !ok {
			return
		}
		r.mu.Lock()
		ch := r.pending[id]
		delete(r.pending, id)
		r.mu.Unlock()
		if ch == nil {
			return
		}
		if eo, ok := jsonx.AsObject(msg.Val("error")); ok {
			code, _ := eo.Val("code").(float64)
			m, _ := eo.Val("message").(string)
			ch <- rpcResult{err: &McpError{Code: code, Message: m, Data: eo.Val("data")}}
			return
		}
		ch <- rpcResult{result: msg.Val("result")}
	}
}

// request sends method(params) and waits for the result (params nil: no
// params key). timeout 0 is the SDK default (60s).
func (r *rpc) request(ctx context.Context, method string, params *jsonx.Object, timeout time.Duration) (any, error) {
	if timeout == 0 {
		timeout = defaultRequestTimeout
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, errors.New("Not connected")
	}
	id := r.nextID
	r.nextID++
	ch := make(chan rpcResult, 1)
	r.pending[id] = ch
	r.mu.Unlock()

	msg := jsonx.NewObject()
	msg.Set("method", method)
	if params != nil {
		msg.Set("params", params)
	}
	msg.Set("jsonrpc", "2.0")
	msg.Set("id", id)

	cancelPending := func() {
		r.mu.Lock()
		delete(r.pending, id)
		r.mu.Unlock()
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	sendErr := make(chan error, 1)
	go func() { sendErr <- r.t.send(ctx, msg) }()
	for {
		select {
		case err := <-sendErr:
			if err != nil {
				cancelPending()
				return nil, err
			}
			sendErr = nil
		case res := <-ch:
			return res.result, res.err
		case <-timer.C:
			cancelPending()
			r.cancelled(id, errRequestTimeout)
			return nil, errRequestTimeout
		case <-ctx.Done():
			cancelPending()
			r.cancelled(id, ctx.Err())
			return nil, ctx.Err()
		}
	}
}

// cancelled tells the server a request was given up (notifications/cancelled).
func (r *rpc) cancelled(id int64, reason error) {
	p := jsonx.NewObject()
	p.Set("requestId", id)
	p.Set("reason", "McpError: "+reason.Error())
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.notify(ctx, "notifications/cancelled", p)
	}()
}

func (r *rpc) notify(ctx context.Context, method string, params *jsonx.Object) error {
	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	if closed {
		return errors.New("Not connected")
	}
	msg := jsonx.NewObject()
	msg.Set("method", method)
	if params != nil {
		msg.Set("params", params)
	}
	msg.Set("jsonrpc", "2.0")
	return r.t.send(ctx, msg)
}

// close ends the transport; pending requests fail with "Connection closed".
func (r *rpc) close() {
	r.t.close()
	r.onClosed()
}

// --- client handshake (Client.connect) ---

// latestProtocolVersion and supportedProtocolVersions are the SDK's.
const latestProtocolVersion = "2025-11-25"

var supportedProtocolVersions = []string{latestProtocolVersion, "2025-06-18", "2025-03-26", "2024-11-05", "2024-10-07"}

// initialize runs the handshake; it returns the server capabilities.
//
// Servers that speak another revision of the spec still connect: a server
// answering with a dated version we do not list (a newer or older spec) is
// taken at its word, and a server that refuses ours ("Unsupported protocol
// version", usually with data.supported) is asked again with a version it
// lists, or else with each older one we know.
//
// timeout caps each initialize request (0: the SDK default, 60s).
func (r *rpc) initialize(ctx context.Context, timeout time.Duration) (*jsonx.Object, error) {
	ask := latestProtocolVersion
	tried := map[string]bool{}
	for {
		tried[ask] = true
		v, err := r.request(ctx, "initialize", initializeParams(ask), timeout)
		if err != nil {
			next := nextProtocolVersion(err, tried)
			if next == "" {
				return nil, err
			}
			ask = next
			continue
		}
		res, ok := jsonx.AsObject(v)
		if !ok {
			return nil, fmt.Errorf("Server sent invalid initialize result: %s", jsonx.MarshalString(v))
		}
		ver, _ := res.Val("protocolVersion").(string)
		caps, capsOK := jsonx.AsObject(res.Val("capabilities"))
		_, infoOK := jsonx.AsObject(res.Val("serverInfo"))
		if !res.Has("protocolVersion") || !capsOK || !infoOK {
			return nil, fmt.Errorf("Server sent invalid initialize result: %s", jsonx.MarshalString(v))
		}
		if !knownProtocolVersion(ver) && !datedProtocolVersion(ver) {
			return nil, fmt.Errorf("Server's protocol version is not supported: %s", jsonx.ToString(res.Val("protocolVersion")))
		}
		r.t.setProtocolVersion(ver)
		if err := r.notify(ctx, "notifications/initialized", nil); err != nil {
			return nil, err
		}
		return caps, nil
	}
}

func initializeParams(version string) *jsonx.Object {
	info := jsonx.NewObject()
	info.Set("name", "alma")
	info.Set("version", "1.0.0")
	p := jsonx.NewObject()
	p.Set("protocolVersion", version)
	p.Set("capabilities", jsonx.NewObject())
	p.Set("clientInfo", info)
	return p
}

func knownProtocolVersion(v string) bool {
	for _, s := range supportedProtocolVersions {
		if s == v {
			return true
		}
	}
	return false
}

// datedProtocolVersion: MCP revisions are named by date (YYYY-MM-DD).
func datedProtocolVersion(v string) bool {
	if len(v) != 10 || v[4] != '-' || v[7] != '-' {
		return false
	}
	for i, c := range v {
		if i != 4 && i != 7 && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

// nextProtocolVersion is the version to retry initialize with after err, or
// "" when err is not a refusal of the protocol version or nothing is left
// to try. A version the server lists in data.supported comes first (ours
// before others), then our older ones, newest first.
func nextProtocolVersion(err error, tried map[string]bool) string {
	if !strings.Contains(strings.ToLower(err.Error()), "protocol version") {
		var me *McpError
		if !errors.As(err, &me) || !strings.Contains(strings.ToLower(jsonx.MarshalString(me.Data)), "protocolversion") {
			return ""
		}
	}
	var listed []string
	var me *McpError
	if errors.As(err, &me) {
		if d, ok := jsonx.AsObject(me.Data); ok {
			if arr, ok := d.Val("supported").([]any); ok {
				for _, x := range arr {
					if s, ok := x.(string); ok && datedProtocolVersion(s) {
						listed = append(listed, s)
					}
				}
			}
		}
	}
	for _, s := range listed {
		if knownProtocolVersion(s) && !tried[s] {
			return s
		}
	}
	for _, s := range listed {
		if !tried[s] {
			return s
		}
	}
	if len(listed) > 0 {
		return ""
	}
	for _, s := range supportedProtocolVersions {
		if !tried[s] {
			return s
		}
	}
	return ""
}

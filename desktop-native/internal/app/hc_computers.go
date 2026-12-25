package app

// `astra-app herdr --computer`: coding work handed from a conversation to herdr
// on another remembered computer. The CLI talks to the server; the
// remembered computers and their tunnels are this app's (hdm_remote.go),
// so the server asks for them over the in-app browser host socket it
// already has (/ws/iab-host), with two more ops:
//
//	herdr-computers  {}                               → {computers:[{id,label,state}]}
//	herdr-remote     {host, method, path, body?}      → {status, body}
//
// path is one of herdr's own (/api/herdr/...); the request goes through
// the app's herdr-remote proxy, which allows only those.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// hcRemoteTimeout bounds one forwarded call (a new chat waits for its agent).
const hcRemoteTimeout = 55 * time.Second

// hcRemoteHosts is the part of herdr.RemoteHosts the ops use.
type hcRemoteHosts interface {
	Info() (string, bool, []herdr.RemoteHost, error)
	Status(id string) (herdr.TunnelStatus, error)
	Base() string
}

// hcHosts is hdmRemote; tests replace it.
var hcHosts = func() hcRemoteHosts { return hdmRemote() }

// hcHandle answers the herdr ops; ok is false for any other op.
func hcHandle(op string, body map[string]any) (status int, out any, ok bool) {
	switch op {
	case "herdr-computers":
		_, _, hosts, err := hcHosts().Info()
		if err != nil {
			return 500, map[string]any{"error": err.Error()}, true
		}
		list := make([]map[string]any, 0, len(hosts))
		for _, h := range hosts {
			st, _ := hcHosts().Status(h.ID)
			list = append(list, map[string]any{"id": h.ID, "label": h.Label, "state": st.State})
		}
		return 200, map[string]any{"computers": list}, true
	case "herdr-remote":
		s, b := hcForward(brIabStr(body, "host"), brIabStr(body, "method"), brIabStr(body, "path"), body["body"])
		return s, b, true
	}
	return 0, nil, false
}

// hcForward runs one of herdr's own calls on a remembered computer.
func hcForward(host, method, path string, body any) (int, any) {
	method = strings.ToUpper(method)
	if method == "" {
		method = "GET"
	}
	if host == "" || !strings.HasPrefix(path, "/api/herdr/") {
		return 400, map[string]any{"error": map[string]any{"code": "bad_request", "message": "expected {host, method, path: /api/herdr/...}"}}
	}
	m := hcHosts()
	token, _, _, err := m.Info()
	if err != nil {
		return 500, map[string]any{"error": map[string]any{"code": "unavailable", "message": err.Error()}}
	}
	var rd io.Reader
	if body != nil && method != "GET" && method != "HEAD" {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(context.Background(), hcRemoteTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, m.Base()+herdr.RemotePrefix+token+"/"+host+path, rd)
	if err != nil {
		return 400, map[string]any{"error": map[string]any{"code": "bad_request", "message": err.Error()}}
	}
	if rd != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 502, map[string]any{"error": map[string]any{"code": "host_unreachable", "message": err.Error()}}
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	var v any
	if json.Unmarshal(raw, &v) != nil {
		v = map[string]any{"error": map[string]any{"code": "bad_response", "message": strings.TrimSpace(string(raw))}}
	}
	return res.StatusCode, v
}

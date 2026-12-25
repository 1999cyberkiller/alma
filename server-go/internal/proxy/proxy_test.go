package proxy

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func newPair(t *testing.T, backend http.Handler) (*httptest.Server, *httptest.Server) {
	t.Helper()
	b := httptest.NewServer(backend)
	t.Cleanup(b.Close)
	addr := strings.TrimPrefix(b.URL, "http://")
	f := httptest.NewServer(New(func() string { return addr }, nil))
	t.Cleanup(f.Close)
	return b, f
}

// A streamed response reaches the client chunk by chunk, before the
// backend has finished it.
func TestStreamingFlushesEachWrite(t *testing.T) {
	release := make(chan struct{})
	_, f := newPair(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		for i := 0; i < 2; i++ {
			io.WriteString(w, "data: one\n\n")
			w.(http.Flusher).Flush()
			if i == 0 {
				<-release
			}
		}
	}))
	defer close(release)
	resp, err := http.Get(f.URL + "/sse")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(resp.Body).ReadString('\n')
		got <- line
	}()
	select {
	case line := <-got:
		if line != "data: one\n" {
			t.Fatalf("got %q", line)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the first event was held back until the stream ended")
	}
}

func TestRequestRewrite(t *testing.T) {
	seen := make(chan *http.Request, 1)
	_, f := newPair(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Clone(context.Background())
		w.WriteHeader(204)
	}))
	req, _ := http.NewRequest("GET", f.URL+"/api/x?q=1", nil)
	req.Host = "alma.example:24001"
	req.Header.Set("X-Alma-Go-Secret", "client-forged")
	req.Header.Set(LiveMessageHeader, "forged-msg")
	req.Header.Set("X-Forwarded-For", "10.0.0.9")
	req.Header.Set("Accept-Encoding", "gzip")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	r := <-seen
	if r.Host != "alma.example:24001" {
		t.Errorf("Host = %q", r.Host)
	}
	if r.Header.Get("X-Alma-Go-Secret") != "" {
		t.Error("a client's bridge secret reached Node")
	}
	if r.Header.Get(LiveMessageHeader) != "" {
		t.Error("a client's live message header reached Node")
	}
	if r.Header.Get("X-Forwarded-For") != "10.0.0.9" {
		t.Errorf("X-Forwarded-For = %q", r.Header.Get("X-Forwarded-For"))
	}
	if r.URL.RequestURI() != "/api/x?q=1" || r.Header.Get("Accept-Encoding") != "gzip" {
		t.Errorf("uri=%q ae=%q", r.URL.RequestURI(), r.Header.Get("Accept-Encoding"))
	}
}

// A WebSocket is relayed both ways, with the backend's close code.
func TestWebSocketDuplex(t *testing.T) {
	_, f := newPair(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		c.SetReadLimit(-1)
		ctx := context.Background()
		_ = c.Write(ctx, websocket.MessageText, []byte("hello"))
		for {
			typ, msg, err := c.Read(ctx)
			if err != nil {
				return
			}
			if string(msg) == "bye" {
				c.Close(4403, "device_revoked")
				return
			}
			_ = c.Write(ctx, typ, append([]byte("echo:"), msg...))
		}
	}))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(f.URL, "http")+"/ws/x", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	c.SetReadLimit(-1)
	read := func() string {
		_, m, err := c.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return string(m)
	}
	if m := read(); m != "hello" {
		t.Fatalf("server push: %q", m)
	}
	for _, s := range []string{"a", strings.Repeat("b", 1<<20)} {
		if err := c.Write(ctx, websocket.MessageText, []byte(s)); err != nil {
			t.Fatal(err)
		}
		if m := read(); m != "echo:"+s {
			t.Fatalf("echo of %d bytes: %d bytes", len(s), len(m))
		}
	}
	_ = c.Write(ctx, websocket.MessageBinary, []byte{0, 1})
	if typ, m, err := c.Read(ctx); err != nil || typ != websocket.MessageBinary || string(m) != "echo:\x00\x01" {
		t.Fatalf("binary: %v %q %v", typ, m, err)
	}
	_ = c.Write(ctx, websocket.MessageText, []byte("bye"))
	_, _, err = c.Read(ctx)
	var ce websocket.CloseError
	if !errors.As(err, &ce) || ce.Code != 4403 || ce.Reason != "device_revoked" {
		t.Fatalf("close: %v", err)
	}
}

func TestDownBackendIs502AndNotReadyIs503(t *testing.T) {
	p := New(func() string { return "127.0.0.1:1" }, nil)
	w := httptest.NewRecorder()
	p.ServeHTTP(w, httptest.NewRequest("GET", "/api/x", nil))
	if w.Code != 502 || !strings.Contains(w.Body.String(), "Alma server unavailable") {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	p = New(func() string { return "" }, func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() })
	p.ReadyTimeout = 50 * time.Millisecond
	w = httptest.NewRecorder()
	p.ServeHTTP(w, httptest.NewRequest("GET", "/api/x", nil))
	if w.Code != 503 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
}

func TestExtraHeadersReplacesForgedInternalHeaders(t *testing.T) {
	seen := make(chan http.Header, 1)
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Header.Clone()
		w.WriteHeader(204)
	}))
	defer b.Close()
	p := New(func() string { return strings.TrimPrefix(b.URL, "http://") }, nil)
	p.ExtraHeaders = func(r *http.Request) http.Header {
		return http.Header{
			"X-Alma-Go-Secret": {`real-secret`},
			LiveMessageHeader:  {`th--live`},
		}
	}
	f := httptest.NewServer(p)
	defer f.Close()
	req, _ := http.NewRequest("POST", f.URL+"/api/threads/th/send-voice", nil)
	req.Header.Set("X-Alma-Go-Secret", "forged")
	req.Header.Set(LiveMessageHeader, "forged-msg")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	h := <-seen
	if h.Get("X-Alma-Go-Secret") != "real-secret" || h.Get(LiveMessageHeader) != "th--live" {
		t.Fatalf("got headers secret=%q live=%q", h.Get("X-Alma-Go-Secret"), h.Get(LiveMessageHeader))
	}
}

// BenchmarkOverhead compares a small GET straight to the backend with the
// same GET through the proxy (both over loopback keep-alive connections).
func BenchmarkOverhead(b *testing.B) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"status":"ok"}`)
	}))
	defer backend.Close()
	front := httptest.NewServer(New(func() string { return strings.TrimPrefix(backend.URL, "http://") }, nil))
	defer front.Close()
	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 64}}
	get := func(b *testing.B, u string) {
		for i := 0; i < b.N; i++ {
			resp, err := client.Get(u)
			if err != nil {
				b.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
	}
	b.Run("direct", func(b *testing.B) { get(b, backend.URL+"/api/x") })
	b.Run("proxied", func(b *testing.B) { get(b, front.URL+"/api/x") })
}

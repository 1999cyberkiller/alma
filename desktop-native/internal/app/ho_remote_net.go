package app

// Browsing through a remote computer (Discord: _hyvex_a): a page opened
// from a remembered host's chat goes out from there, not from here (at a
// café, the home LAN's pages never answer). A proxy on 127.0.0.1 carries
// every connection over the host's encrypted tunnel to its /ws/net-tunnel
// (server-go nettunnel), which dials it from there: the host's LAN,
// intranet and internet. rc_net.go opens the windows that use it.
//
// Loopback hosts are the exception: the web engines reach them directly,
// whatever the proxy, so http://localhost in such a window is this
// computer's.

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// hoNetTunnelPath is server-go's nettunnel.Path.
const hoNetTunnelPath = "/ws/net-tunnel"

// ---- The tunnel's connections ----

// hoNetSocket is the part of herdr.RemoteSocket a connection uses.
type hoNetSocket interface {
	Send(text bool, data []byte) error
	Close(code int, reason string)
}

// hoNetOpen opens a socket on the host (RemoteClient.OpenWebSocket).
type hoNetOpen func(path string, h herdr.RemoteSocketHandlers) hoNetSocket

// hoNetDial connects to addr from the host: the socket's first message,
// "open", says the host reached it; a close before it says why not.
func hoNetDial(ctx context.Context, open hoNetOpen, addr string) (net.Conn, error) {
	c := &hoNetConn{addr: addr, opened: make(chan struct{})}
	c.cond = sync.NewCond(&c.mu)
	c.sock = open(hoNetTunnelPath+"?to="+url.QueryEscape(addr), herdr.RemoteSocketHandlers{
		OnMessage: c.message,
		OnClose:   c.closed,
	})
	select {
	case <-c.opened:
	case <-ctx.Done():
		c.Close()
		return nil, ctx.Err()
	}
	c.mu.Lock()
	err := c.err
	ok := c.isOpen
	c.mu.Unlock()
	if !ok {
		c.Close()
		if err == nil {
			err = errors.New("the remote computer closed the connection")
		}
		return nil, err
	}
	return c, nil
}

// hoNetConn is one TCP connection the host made, as a net.Conn.
type hoNetConn struct {
	addr string
	sock hoNetSocket

	opened   chan struct{}
	openOnce sync.Once

	mu       sync.Mutex
	cond     *sync.Cond
	buf      []byte
	isOpen   bool
	eof      bool
	err      error
	closed_  bool
	deadline time.Time
	timer    *time.Timer
}

func (c *hoNetConn) message(text bool, data []byte) {
	c.mu.Lock()
	if text {
		if string(data) == "open" {
			c.isOpen = true
		}
		c.mu.Unlock()
		c.openOnce.Do(func() { close(c.opened) })
		return
	}
	c.buf = append(c.buf, data...)
	c.cond.Broadcast()
	c.mu.Unlock()
}

func (c *hoNetConn) closed(code int, reason string) {
	c.mu.Lock()
	c.eof = true
	if !c.isOpen {
		if reason == "" {
			reason = "the remote computer could not open the connection (" + strconv.Itoa(code) + ")"
		}
		c.err = errors.New(reason)
	}
	c.cond.Broadcast()
	c.mu.Unlock()
	c.openOnce.Do(func() { close(c.opened) })
}

func (c *hoNetConn) Read(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for len(c.buf) == 0 && !c.eof && !c.closed_ && !c.timedOut() {
		c.cond.Wait()
	}
	if len(c.buf) > 0 {
		n := copy(p, c.buf)
		c.buf = c.buf[n:]
		if len(c.buf) == 0 {
			c.buf = nil
		}
		return n, nil
	}
	if c.closed_ {
		return 0, net.ErrClosed
	}
	if c.timedOut() {
		return 0, hoNetTimeout{}
	}
	return 0, io.EOF
}

func (c *hoNetConn) timedOut() bool {
	return !c.deadline.IsZero() && !time.Now().Before(c.deadline)
}

func (c *hoNetConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	dead := c.closed_ || c.eof
	c.mu.Unlock()
	if dead {
		return 0, net.ErrClosed
	}
	const chunk = 32 << 10
	for off := 0; off < len(p); off += chunk {
		end := min(off+chunk, len(p))
		if err := c.sock.Send(false, p[off:end]); err != nil {
			return off, err
		}
	}
	return len(p), nil
}

func (c *hoNetConn) Close() error {
	c.mu.Lock()
	if c.closed_ {
		c.mu.Unlock()
		return nil
	}
	c.closed_ = true
	if c.timer != nil {
		c.timer.Stop()
	}
	c.cond.Broadcast()
	c.mu.Unlock()
	c.sock.Close(1000, "")
	return nil
}

func (c *hoNetConn) LocalAddr() net.Addr  { return hoNetAddr("astra-app-remote") }
func (c *hoNetConn) RemoteAddr() net.Addr { return hoNetAddr(c.addr) }

func (c *hoNetConn) SetDeadline(t time.Time) error { return c.SetReadDeadline(t) }

func (c *hoNetConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deadline = t
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	if !t.IsZero() {
		c.timer = time.AfterFunc(time.Until(t), func() {
			c.mu.Lock()
			c.cond.Broadcast()
			c.mu.Unlock()
		})
	}
	c.cond.Broadcast()
	return nil
}

// Writes are queued on the tunnel and never block for long.
func (c *hoNetConn) SetWriteDeadline(time.Time) error { return nil }

type hoNetAddr string

func (a hoNetAddr) Network() string { return "tcp" }
func (a hoNetAddr) String() string  { return string(a) }

type hoNetTimeout struct{}

func (hoNetTimeout) Error() string   { return "i/o timeout" }
func (hoNetTimeout) Timeout() bool   { return true }
func (hoNetTimeout) Temporary() bool { return true }

// ---- The proxy ----

// hoNetProxy is the HTTP proxy on 127.0.0.1 a remote window's session
// uses: CONNECT and plain requests both go out from the host.
type hoNetProxy struct {
	ln   net.Listener
	dial func(ctx context.Context, addr string) (net.Conn, error)
	rp   *httputil.ReverseProxy
}

func hoStartNetProxy(dial func(ctx context.Context, addr string) (net.Conn, error)) (*hoNetProxy, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	p := &hoNetProxy{ln: ln, dial: dial}
	tr := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			return dial(ctx, addr)
		},
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       60 * time.Second,
		ResponseHeaderTimeout: 2 * time.Minute,
		DisableCompression:    true,
		ForceAttemptHTTP2:     false,
	}
	p.rp = &httputil.ReverseProxy{
		// The request already names its URL; nothing is added to it.
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL = pr.In.URL
			pr.Out.Host = pr.In.Host
			pr.Out.Header.Del("Proxy-Authorization")
		},
		Transport:     tr,
		FlushInterval: -1,
		ErrorLog:      log.New(io.Discard, "", 0),
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			http.Error(w, "The remote computer could not reach "+r.Host+": "+err.Error(), http.StatusBadGateway)
		},
	}
	srv := &http.Server{Handler: p, ReadHeaderTimeout: 30 * time.Second, ErrorLog: log.New(io.Discard, "", 0)}
	go srv.Serve(ln)
	return p, nil
}

// Port is the port the proxy listens on.
func (p *hoNetProxy) Port() int { return p.ln.Addr().(*net.TCPAddr).Port }

// Close stops listening (tests).
func (p *hoNetProxy) Close() { p.ln.Close() }

func (p *hoNetProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		p.tunnel(w, r)
		return
	}
	// Only proxy requests: a page that rebinds a name to 127.0.0.1 sends a
	// plain path, and gets nothing.
	if r.URL == nil || !r.URL.IsAbs() || (r.URL.Scheme != "http" && r.URL.Scheme != "ws") {
		http.Error(w, "not a proxy request", http.StatusBadRequest)
		return
	}
	p.rp.ServeHTTP(w, r)
}

func (p *hoNetProxy) tunnel(w http.ResponseWriter, r *http.Request) {
	addr := r.Host
	if _, _, err := net.SplitHostPort(addr); err != nil {
		addr = net.JoinHostPort(addr, "443")
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	conn, err := p.dial(ctx, addr)
	cancel()
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		conn.Close()
		http.Error(w, "no hijack", http.StatusInternalServerError)
		return
	}
	client, buf, err := hj.Hijack()
	if err != nil {
		conn.Close()
		return
	}
	client.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n"))
	var in io.Reader = client
	if buf != nil && buf.Reader.Buffered() > 0 {
		in = io.MultiReader(io.LimitReader(buf.Reader, int64(buf.Reader.Buffered())), client)
	}
	z4Splice(client, in, conn)
}

// ---- One proxy per host, for the app's run ----

// The proxy of a pairing lives for the app's run: WebView2 starts a
// browser per distinct proxy, so the same host keeps the same port.
var hoNetProxies = struct {
	sync.Mutex
	m map[string]*hoNetProxy
}{m: map[string]*hoNetProxy{}}

//go:build windows

package secdesk

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

// The service: owns the pipe, keeps an agent running in the console
// session, forwards to it, and sends Ctrl+Alt+Del itself.

// pipeSDDL: SYSTEM, and interactive users with just read/write data (not
// FILE_CREATE_PIPE_INSTANCE, so nobody can add a rogue instance). Each
// connection is then checked to come from the console session.
const pipeSDDL = "D:P(A;;GA;;;SY)(A;;0x00100083;;;IU)"

// RunService runs as the Windows service (svc.Run), or, when started by
// hand (debugging), in the foreground.
func RunService() error {
	logTo()
	is, err := svc.IsWindowsService()
	if err != nil {
		return err
	}
	b := newBroker()
	if !is {
		return b.serve(make(chan struct{}))
	}
	return svc.Run(ServiceName, &handler{b: b})
}

// logTo sends log output to %ProgramData%\Alma Screen\service.log.
func logTo() {
	dir := filepath.Join(os.Getenv("ProgramData"), "Duruo Screen")
	if os.MkdirAll(dir, 0o755) != nil {
		return
	}
	p := filepath.Join(dir, "service.log")
	if fi, err := os.Stat(p); err == nil && fi.Size() > 1<<20 {
		_ = os.Rename(p, p+".1")
	}
	if f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		log.SetOutput(f)
	}
}

type handler struct{ b *broker }

func (h *handler) Execute(_ []string, r <-chan svc.ChangeRequest, s chan<- svc.Status) (bool, uint32) {
	s <- svc.Status{State: svc.StartPending}
	stop := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- h.b.serve(stop) }()
	s <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for {
		select {
		case c := <-r:
			switch c.Cmd {
			case svc.Interrogate:
				s <- c.CurrentStatus
			case svc.Stop, svc.Shutdown:
				s <- svc.Status{State: svc.StopPending}
				close(stop)
				h.b.stopAgent()
				return false, 0
			}
		case err := <-done:
			log.Printf("service: %v", err)
			h.b.stopAgent()
			return false, 1
		}
	}
}

type broker struct {
	mu      sync.Mutex // one request at a time to the agent
	agent   *agentProc
	lastErr time.Time
}

type agentProc struct {
	session uint32
	proc    windows.Handle
	in      *os.File
	out     *bufio.Reader
}

func newBroker() *broker { return &broker{} }

// serve accepts pipe clients until stop closes.
func (b *broker) serve(stop chan struct{}) error {
	sd, err := windows.SecurityDescriptorFromString(pipeSDDL)
	if err != nil {
		return err
	}
	sa := &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	name, _ := windows.UTF16PtrFromString(PipeName)
	first := true
	log.Printf("service: serving %s (pid %d)", PipeName, os.Getpid())
	for {
		select {
		case <-stop:
			return nil
		default:
		}
		const pipeAccessDuplex, firstInstance = 0x3, 0x00080000
		const pipeRejectRemote = 0x8
		flags := uint32(pipeAccessDuplex)
		if first {
			// Fail rather than share a name somebody else made first.
			flags |= firstInstance
		}
		h, err := windows.CreateNamedPipe(name, flags,
			windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE|windows.PIPE_WAIT|pipeRejectRemote,
			windows.PIPE_UNLIMITED_INSTANCES, 1<<20, 64<<10, 0, sa)
		if err != nil {
			if first {
				return fmt.Errorf("create pipe: %w", err)
			}
			log.Printf("service: create pipe: %v", err)
			time.Sleep(time.Second)
			continue
		}
		first = false
		if err := windows.ConnectNamedPipe(h, nil); err != nil && err != windows.ERROR_PIPE_CONNECTED {
			windows.CloseHandle(h)
			continue
		}
		go b.client(h)
	}
}

// client serves one connection.
func (b *broker) client(h windows.Handle) {
	f := os.NewFile(uintptr(h), PipeName)
	defer func() {
		_ = windows.FlushFileBuffers(h)
		_ = windows.DisconnectNamedPipe(h)
		f.Close()
	}()
	var pid, session uint32
	if windows.GetNamedPipeClientProcessId(h, &pid) != nil || windows.ProcessIdToSessionId(pid, &session) != nil {
		return
	}
	// Only the console session: another signed-in user's session (fast
	// user switching) may not see or drive this one.
	if session != windows.WTSGetActiveConsoleSessionId() {
		log.Printf("service: refused pid %d from session %d", pid, session)
		_ = WriteReply(f, nil, errors.New("not the console session"))
		return
	}
	r := bufio.NewReaderSize(f, 64<<10)
	w := bufio.NewWriterSize(f, 1<<20)
	for {
		op, body, err := ReadRequest(r)
		if err != nil {
			return
		}
		if windows.WTSGetActiveConsoleSessionId() != session {
			_ = WriteReply(w, nil, errors.New("the console session changed"))
			_ = w.Flush()
			return
		}
		var reply []byte
		if op == OpSAS {
			err = sendSAS()
		} else {
			reply, err = b.forward(op, body)
		}
		if WriteReply(w, reply, err) != nil || w.Flush() != nil {
			return
		}
	}
}

var pSendSAS = windows.NewLazySystemDLL("sas.dll").NewProc("SendSAS")

// sendSAS: Ctrl+Alt+Del, as only a service can send it. It needs the
// SoftwareSASGeneration policy the installer sets.
func sendSAS() error {
	if err := pSendSAS.Find(); err != nil {
		return err
	}
	pSendSAS.Call(0)
	return nil
}

// forward sends a request to the agent of the console session, starting
// (or restarting) it as needed, once more if the agent was gone.
func (b *broker) forward(op byte, body []byte) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for try := 0; ; try++ {
		a, err := b.agentLocked()
		if err != nil {
			return nil, err
		}
		reply, err := a.call(op, body)
		var remote *ErrRemote
		if err == nil || errors.As(err, &remote) {
			return reply, err
		}
		// The line to it broke: it died. Start another.
		log.Printf("service: agent (session %d): %v", a.session, err)
		b.killLocked()
		if try > 0 {
			return nil, err
		}
	}
}

func (a *agentProc) call(op byte, body []byte) ([]byte, error) {
	if err := WriteRequest(a.in, op, body); err != nil {
		return nil, err
	}
	return ReadReply(a.out)
}

func (b *broker) stopAgent() {
	b.mu.Lock()
	b.killLocked()
	b.mu.Unlock()
}

func (b *broker) killLocked() {
	if b.agent == nil {
		return
	}
	a := b.agent
	b.agent = nil
	a.in.Close()
	if ev, _ := windows.WaitForSingleObject(a.proc, 500); ev != windows.WAIT_OBJECT_0 {
		_ = windows.TerminateProcess(a.proc, 1)
	}
	windows.CloseHandle(a.proc)
}

// agentLocked returns the agent of the console session, starting it.
func (b *broker) agentLocked() (*agentProc, error) {
	session := windows.WTSGetActiveConsoleSessionId()
	if session == 0xFFFFFFFF {
		return nil, errors.New("no console session")
	}
	if a := b.agent; a != nil {
		if a.session == session {
			if ev, _ := windows.WaitForSingleObject(a.proc, 0); ev == uint32(windows.WAIT_TIMEOUT) {
				return a, nil
			}
		}
		b.killLocked()
	}
	// A crash loop must not spin.
	if wait := time.Until(b.lastErr.Add(time.Second)); wait > 0 {
		time.Sleep(wait)
	}
	a, err := startAgent(session)
	if err != nil {
		b.lastErr = time.Now()
		return nil, fmt.Errorf("start agent in session %d: %w", session, err)
	}
	// It answers Hello once it is up.
	reply, err := a.call(OpHello, nil)
	if err != nil || len(reply) < 8 || binary.LittleEndian.Uint32(reply) != Version {
		b.agent = a
		b.killLocked()
		b.lastErr = time.Now()
		if err == nil {
			err = errors.New("agent speaks another version")
		}
		return nil, fmt.Errorf("agent in session %d: %w", session, err)
	}
	log.Printf("service: agent up in session %d", session)
	b.agent = a
	return a, nil
}

// startAgent runs this executable's agent in session with the service's
// own (SYSTEM) token, on the interactive window station.
func startAgent(session uint32) (*agentProc, error) {
	var self windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ALL_ACCESS, &self); err != nil {
		return nil, err
	}
	defer self.Close()
	var tok windows.Token
	if err := windows.DuplicateTokenEx(self, windows.MAXIMUM_ALLOWED, nil, windows.SecurityImpersonation, windows.TokenPrimary, &tok); err != nil {
		return nil, err
	}
	defer tok.Close()
	if err := windows.SetTokenInformation(tok, windows.TokenSessionId, (*byte)(unsafe.Pointer(&session)), 4); err != nil {
		return nil, err
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	inherit := &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), InheritHandle: 1}
	var inR, inW, outR, outW windows.Handle
	if err := windows.CreatePipe(&inR, &inW, inherit, 64<<10); err != nil {
		return nil, err
	}
	if err := windows.CreatePipe(&outR, &outW, inherit, 1<<20); err != nil {
		windows.CloseHandle(inR)
		windows.CloseHandle(inW)
		return nil, err
	}
	// Our ends stay ours.
	_ = windows.SetHandleInformation(inW, windows.HANDLE_FLAG_INHERIT, 0)
	_ = windows.SetHandleInformation(outR, windows.HANDLE_FLAG_INHERIT, 0)
	nul, _ := windows.CreateFile(windows.StringToUTF16Ptr("NUL"), windows.GENERIC_WRITE, windows.FILE_SHARE_WRITE, inherit, windows.OPEN_EXISTING, 0, 0)

	si := &windows.StartupInfo{
		Cb:        uint32(unsafe.Sizeof(windows.StartupInfo{})),
		Desktop:   windows.StringToUTF16Ptr(`winsta0\default`),
		Flags:     windows.STARTF_USESTDHANDLES,
		StdInput:  inR,
		StdOutput: outW,
		StdErr:    nul,
	}
	cmd := windows.StringToUTF16Ptr(syscall.EscapeArg(exe) + " agent")
	var pi windows.ProcessInformation
	const createNoWindow = 0x08000000
	err = windows.CreateProcessAsUser(tok, nil, cmd, nil, nil, true, createNoWindow|windows.CREATE_UNICODE_ENVIRONMENT, nil, nil, si, &pi)
	windows.CloseHandle(inR)
	windows.CloseHandle(outW)
	if nul != 0 {
		windows.CloseHandle(nul)
	}
	if err != nil {
		windows.CloseHandle(inW)
		windows.CloseHandle(outR)
		return nil, err
	}
	windows.CloseHandle(pi.Thread)
	return &agentProc{
		session: session,
		proc:    pi.Process,
		in:      os.NewFile(uintptr(inW), "agent-in"),
		out:     bufio.NewReaderSize(os.NewFile(uintptr(outR), "agent-out"), 1<<20),
	}, nil
}

var _ io.Reader = (*bufio.Reader)(nil)

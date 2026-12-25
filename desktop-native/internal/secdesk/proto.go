// Package secdesk lets the phone see and drive Windows when the screen
// is not the signed-in user's own desktop: the lock screen, the sign-in
// box behind it, and the secure desktop of a UAC prompt. Those are drawn
// on Winlogon's desktop, which no app running as the user can capture or
// send input to — which is why the phone used to be told "unlock it at the
// computer" (X: @recih).
//
// Remote-desktop tools all solve it the same way, and so does this:
//
//   - a Windows service (alma-screen.exe service, LocalSystem) follows the
//     console session and starts
//   - an agent in that session (alma-screen.exe agent) with the service's
//     SYSTEM token. Before every grab and every input it attaches its thread
//     to whatever the input desktop is right now (OpenInputDesktop +
//     SetThreadDesktop), so it sees and types into the lock screen, the
//     sign-in box and UAC prompts.
//   - The app (in the user's session) reaches it through a named pipe
//     \\.\pipe\DuruoScreen that only SYSTEM and the console session's user
//     can open, and only from this computer. The service forwards grabs and
//     input to the agent over the agent's stdin/stdout, and answers Ctrl+Alt+Del
//     (SendSAS) itself: only a service may.
//
// The app keeps grabbing and typing on its own while the screen is its own
// desktop; it goes through the agent only while it is not
// (desktop-native/internal/app/sl_winscreen_windows.go).
//
// The service is installed once, with administrator approval (Settings →
// Remote Access → "Unlock from phone"): alma-screen.exe install copies
// itself to %ProgramFiles%\Alma Screen, where only administrators can
// write, and registers the service there.
package secdesk

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// Version is the protocol's; a client asks for Hello and refuses an agent
// older than what it needs (the app then offers to update the service).
const Version = 1

// PipeName is the service's pipe.
const PipeName = `\\.\pipe\DuruoScreen`

// ServiceName is the Windows service.
const ServiceName = "DuruoScreen"

// Ops.
const (
	OpHello byte = 1 // -> u32 version, u32 console session
	OpState byte = 2 // -> u8 locked, u8 secure (input desktop isn't Default), string desktop
	OpGrab  byte = 3 // i32 l,t,r,b, u32 w,h, u8 cursor -> u8 same, [w*h*4 BGRA top-down]
	OpInput byte = 4 // u32 n, u32 size, n*size bytes of INPUT -> -
	OpSAS   byte = 5 // Ctrl+Alt+Del -> -
	// OpInputSecure is OpInput refused unless the input desktop is a secure
	// one (Winlogon's): what unlocking types must never reach an app on the
	// user's desktop if the session unlocked (or the box closed) meanwhile.
	OpInputSecure byte = 6
)

// Reply statuses.
const (
	statusOK  byte = 0
	statusErr byte = 1
)

// maxFrame bounds one message: an 8K display's grab with room to spare.
const maxFrame = 7680 * 4320 * 4 * 2

// ErrNotSecure: OpInputSecure found the user's own desktop in front.
var ErrNotSecure = errors.New("the sign-in screen is not in front")

// ErrRemote is an error the other side answered with.
type ErrRemote struct{ Msg string }

func (e *ErrRemote) Error() string { return e.Msg }

// writeFrame writes [u32 len][tag][body].
func writeFrame(w io.Writer, tag byte, body []byte) error {
	hdr := make([]byte, 5, 5+len(body))
	binary.LittleEndian.PutUint32(hdr, uint32(1+len(body)))
	hdr[4] = tag
	// One write: a pipe in message mode would split two.
	_, err := w.Write(append(hdr, body...))
	return err
}

// readFrame reads one frame: its tag and body.
func readFrame(r io.Reader) (byte, []byte, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	n := binary.LittleEndian.Uint32(hdr[:])
	if n == 0 || n > maxFrame {
		return 0, nil, fmt.Errorf("secdesk: bad frame length %d", n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return 0, nil, err
	}
	return buf[0], buf[1:], nil
}

// WriteRequest and ReadRequest frame a request (tag: the op).
func WriteRequest(w io.Writer, op byte, body []byte) error { return writeFrame(w, op, body) }
func ReadRequest(r io.Reader) (byte, []byte, error)        { return readFrame(r) }

// WriteReply writes a reply: body, or err's message.
func WriteReply(w io.Writer, body []byte, err error) error {
	if err != nil {
		return writeFrame(w, statusErr, []byte(err.Error()))
	}
	return writeFrame(w, statusOK, body)
}

// ReadReply reads a reply: its body, or the error it carries (*ErrRemote).
func ReadReply(r io.Reader) ([]byte, error) {
	tag, body, err := readFrame(r)
	if err != nil {
		return nil, err
	}
	switch tag {
	case statusOK:
		return body, nil
	case statusErr:
		return nil, &ErrRemote{Msg: string(body)}
	}
	return nil, fmt.Errorf("secdesk: bad reply status %d", tag)
}

// Rect is a monitor's rect in physical pixels (virtual-screen coordinates).
type Rect struct{ Left, Top, Right, Bottom int32 }

// GrabRequest asks for rect scaled to w×h.
type GrabRequest struct {
	Rect   Rect
	W, H   int
	Cursor bool
}

func (g GrabRequest) Encode() []byte {
	b := make([]byte, 25)
	binary.LittleEndian.PutUint32(b[0:], uint32(g.Rect.Left))
	binary.LittleEndian.PutUint32(b[4:], uint32(g.Rect.Top))
	binary.LittleEndian.PutUint32(b[8:], uint32(g.Rect.Right))
	binary.LittleEndian.PutUint32(b[12:], uint32(g.Rect.Bottom))
	binary.LittleEndian.PutUint32(b[16:], uint32(g.W))
	binary.LittleEndian.PutUint32(b[20:], uint32(g.H))
	if g.Cursor {
		b[24] = 1
	}
	return b
}

func DecodeGrab(b []byte) (GrabRequest, error) {
	if len(b) != 25 {
		return GrabRequest{}, errors.New("secdesk: bad grab request")
	}
	u := func(i int) uint32 { return binary.LittleEndian.Uint32(b[i:]) }
	g := GrabRequest{
		Rect: Rect{int32(u(0)), int32(u(4)), int32(u(8)), int32(u(12))},
		W:    int(u(16)), H: int(u(20)), Cursor: b[24] == 1,
	}
	if g.W <= 0 || g.H <= 0 || g.W*g.H*4 > maxFrame/2 || g.Rect.Right <= g.Rect.Left || g.Rect.Bottom <= g.Rect.Top {
		return GrabRequest{}, errors.New("secdesk: bad grab size")
	}
	return g, nil
}

// State is what the agent sees.
type State struct {
	// Locked: the session is behind its lock screen.
	Locked bool
	// Secure: the input desktop is not the user's Default one (Winlogon's:
	// the lock screen's sign-in, a UAC prompt).
	Secure bool
	// Desktop: the input desktop's name.
	Desktop string
}

func (s State) Encode() []byte {
	b := []byte{0, 0}
	if s.Locked {
		b[0] = 1
	}
	if s.Secure {
		b[1] = 1
	}
	return append(b, s.Desktop...)
}

func DecodeState(b []byte) (State, error) {
	if len(b) < 2 {
		return State{}, errors.New("secdesk: bad state")
	}
	return State{Locked: b[0] == 1, Secure: b[1] == 1, Desktop: string(b[2:])}, nil
}

// InputSize is sizeof(INPUT) on 64-bit Windows.
const InputSize = 40

// EncodeInput frames n INPUT structs (raw, as SendInput takes them).
func EncodeInput(raw []byte, n int) []byte {
	b := make([]byte, 8, 8+len(raw))
	binary.LittleEndian.PutUint32(b[0:], uint32(n))
	binary.LittleEndian.PutUint32(b[4:], InputSize)
	return append(b, raw...)
}

func DecodeInput(b []byte) ([]byte, int, error) {
	if len(b) < 8 {
		return nil, 0, errors.New("secdesk: bad input")
	}
	n := int(binary.LittleEndian.Uint32(b[0:]))
	size := int(binary.LittleEndian.Uint32(b[4:]))
	if size != InputSize || n <= 0 || n > 4096 || len(b)-8 != n*size {
		return nil, 0, errors.New("secdesk: bad input")
	}
	return b[8:], n, nil
}

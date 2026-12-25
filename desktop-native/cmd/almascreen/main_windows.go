//go:build windows

// alma-screen.exe: the Windows service that lets Alma's phone app see and
// unlock the lock screen and answer UAC prompts (see internal/secdesk).
//
//	alma-screen service    run as the AstraScreen service (the SCM starts it)
//	alma-screen agent      the service's helper in the console session
//	alma-screen install    (administrator) install or update the service
//	alma-screen uninstall  (administrator) remove it
//	alma-screen probe ...  check it from the console session: state, shot FILE.png, sas, key VK, unlock, lock
package main

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/yetone/alma/desktop-native/internal/secdesk"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: alma-screen service|agent|install|uninstall|probe")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "service":
		err = secdesk.RunService()
	case "agent":
		err = secdesk.RunAgent()
	case "install", "uninstall":
		_ = os.Remove(secdesk.ResultFile())
		if os.Args[1] == "install" {
			err = secdesk.Install()
		} else {
			err = secdesk.Uninstall()
		}
		if err != nil {
			// The app that asked can't see this process's output.
			_ = os.MkdirAll(filepath.Dir(secdesk.ResultFile()), 0o755)
			_ = os.WriteFile(secdesk.ResultFile(), []byte(err.Error()), 0o644)
		}
	case "probe":
		err = probe(os.Args[2:])
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "alma-screen:", err)
		os.Exit(1)
	}
}

func probe(args []string) error {
	var c secdesk.Client
	defer c.Close()
	if len(args) == 0 || args[0] == "state" {
		st, err := c.State()
		if err != nil {
			return err
		}
		fmt.Printf("locked=%v secure=%v desktop=%q\n", st.Locked, st.Secure, st.Desktop)
		return nil
	}
	if args[0] == "shot" && len(args) == 2 {
		r := secdesk.PrimaryRect()
		w, h := int(r.Right-r.Left), int(r.Bottom-r.Top)
		for w > 1920 {
			w, h = w/2, h/2
		}
		px, _, err := c.Grab(secdesk.GrabRequest{Rect: r, W: w, H: h, Cursor: true})
		if err != nil {
			return err
		}
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		for i := 0; i < w*h; i++ {
			img.Pix[i*4], img.Pix[i*4+1], img.Pix[i*4+2], img.Pix[i*4+3] = px[i*4+2], px[i*4+1], px[i*4], 255
		}
		f, err := os.Create(args[1])
		if err != nil {
			return err
		}
		defer f.Close()
		return png.Encode(f, img)
	}
	if args[0] == "sas" {
		return c.SAS()
	}
	if args[0] == "key" && len(args) == 2 {
		// A virtual-key code tapped: probe key 27 is Esc.
		vk, err := strconv.Atoi(args[1])
		if err != nil {
			return err
		}
		raw := make([]byte, 2*secdesk.InputSize)
		for i := 0; i < 2; i++ {
			e := raw[i*secdesk.InputSize:]
			binary.LittleEndian.PutUint32(e[0:], 1) // INPUT_KEYBOARD
			binary.LittleEndian.PutUint16(e[8:], uint16(vk))
			if i == 1 {
				binary.LittleEndian.PutUint32(e[12:], 2) // KEYEVENTF_KEYUP
			}
		}
		return c.Input(raw, 2)
	}
	if args[0] == "unlock" {
		// The password on stdin, never in the command line.
		pw, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && pw == "" {
			return err
		}
		outcome, err := c.Unlock(strings.TrimRight(pw, "\r\n"))
		if err != nil {
			return err
		}
		fmt.Println(outcome)
		return nil
	}
	if args[0] == "lock" {
		return secdesk.Lock()
	}
	return fmt.Errorf("probe: state | shot FILE.png | sas | key VK | unlock (password on stdin) | lock")
}

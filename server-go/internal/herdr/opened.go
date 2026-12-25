package herdr

// The workspaces `astra-app herdr new` opened itself (it found none for the
// folder), so `astra-app herdr close` (Node's POST /api/herdr/close) may close
// the workspace along with its last chat, and never one the user had open
// already: a bare array of workspace ids in
// <DataDir>/herdr/opened-workspaces.json, as electron/herdr/opened.ts keeps it.

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strconv"
)

// openedMax is how many ids are kept: the oldest go first.
const openedMax = 200

func (s *Service) openedFile() string { return filepath.Join(s.dir(), "opened-workspaces.json") }

// readOpened is the list; anything but an array of strings is none.
func (s *Service) readOpened() []string {
	ids := []string{}
	var raw []any
	if b, err := os.ReadFile(s.openedFile()); err == nil {
		_ = json.Unmarshal(b, &raw)
	}
	for _, x := range raw {
		if v, ok := x.(string); ok && v != "" {
			ids = append(ids, v)
		}
	}
	return ids
}

// markOpened adds id to the list; a failure is only logged, as in Node.
func (s *Service) markOpened(id string) {
	if id == "" || s.DataDir == "" {
		return
	}
	ids := []string{}
	for _, v := range s.readOpened() {
		if v != id {
			ids = append(ids, v)
		}
	}
	ids = append(ids, id)
	if len(ids) > openedMax {
		ids = ids[len(ids)-openedMax:]
	}
	b, _ := json.Marshal(ids)
	file := s.openedFile()
	tmp := file + "." + strconv.Itoa(os.Getpid()) + ".tmp"
	err := os.MkdirAll(filepath.Dir(file), 0o755)
	if err == nil {
		err = os.WriteFile(tmp, b, 0o644)
	}
	if err == nil {
		err = os.Rename(tmp, file)
	}
	if err != nil {
		log.Printf("[herdr] remember opened workspace: %v", err)
	}
}

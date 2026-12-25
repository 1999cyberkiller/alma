package herdr

// The chats `astra-app herdr new` opened for a task: their agents quit soon after
// the task is over, where a chat the user opened waits the usual idle time
// (electron/herdr/sleep.ts sleepLimit; Node's sleep sweep reads the list and
// forgets chats whose tab closed). A bare array of pane ids in
// <DataDir>/herdr/spawned-chats.json, the shape opened-workspaces.json has
// (electron/herdr/opened.ts SPAWNED_FILE).

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strconv"
)

// spawnedMax is how many pane ids are kept: the oldest go first.
const spawnedMax = 500

func (s *Service) spawnedFile() string { return filepath.Join(s.dir(), "spawned-chats.json") }

// readSpawned is the list; anything but an array of strings is none.
func (s *Service) readSpawned() []string {
	ids := []string{}
	var raw []any
	if b, err := os.ReadFile(s.spawnedFile()); err == nil {
		_ = json.Unmarshal(b, &raw)
	}
	for _, x := range raw {
		if v, ok := x.(string); ok && v != "" {
			ids = append(ids, v)
		}
	}
	return ids
}

// markSpawned adds a pane to the list; a failure is only logged, as in Node.
func (s *Service) markSpawned(pane string) {
	if pane == "" || s.DataDir == "" {
		return
	}
	ids := []string{}
	for _, v := range s.readSpawned() {
		if v != pane {
			ids = append(ids, v)
		}
	}
	ids = append(ids, pane)
	if len(ids) > spawnedMax {
		ids = ids[len(ids)-spawnedMax:]
	}
	b, _ := json.Marshal(ids)
	file := s.spawnedFile()
	tmp := file + "." + strconv.Itoa(os.Getpid()) + ".tmp"
	err := os.MkdirAll(filepath.Dir(file), 0o755)
	if err == nil {
		err = os.WriteFile(tmp, b, 0o644)
	}
	if err == nil {
		err = os.Rename(tmp, file)
	}
	if err != nil {
		log.Printf("[herdr] remember spawned chat: %v", err)
	}
}

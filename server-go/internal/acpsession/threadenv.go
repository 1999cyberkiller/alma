package acpsession

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
)

// acp-thread-env.ts: which conversation (and turn) a command run by an ACP
// agent belongs to. The thread id goes into the spawn env; the in-flight
// message id into a small file the manager rewrites at each prompt, named by
// ALMA_TURN_FILE (bin/alma reads it into ALMA_MESSAGE_ID).

const TurnFileEnv = "ALMA_TURN_FILE"

// TurnState is AcpTurnState.
type TurnState struct {
	ThreadID  string `json:"threadId"`
	MessageID string `json:"messageId,omitempty"`
}

// DefaultTurnDir is defaultAcpTurnDir.
func DefaultTurnDir() string { return filepath.Join(os.TempDir(), "astra-app-acp-turns") }

// TurnFilePath is acpTurnFilePath: one file per session, its key hashed.
func TurnFilePath(sessionKey, dir string) string {
	if dir == "" {
		dir = DefaultTurnDir()
	}
	h := sha256.Sum256([]byte(sessionKey))
	return filepath.Join(dir, hex.EncodeToString(h[:])[:32]+".json")
}

// ThreadEnv is acpThreadEnv; apiPort is API_SERVER_PORT.
func ThreadEnv(threadID, turnFile, apiPort string) map[string]string {
	env := map[string]string{"ALMA_THREAD_ID": threadID, TurnFileEnv: turnFile}
	if apiPort != "" {
		env["ALMA_API_URL"] = "http://localhost:" + apiPort
	}
	return env
}

// WriteTurnState is writeAcpTurnState: write + rename, best-effort.
func WriteTurnState(file string, st TurnState) bool {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return false
	}
	b, _ := json.Marshal(st)
	tmp := file + "." + strconv.Itoa(os.Getpid()) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return false
	}
	return os.Rename(tmp, file) == nil
}

// RemoveTurnFile is removeAcpTurnFile.
func RemoveTurnFile(file string) {
	if file != "" {
		_ = os.Remove(file)
	}
}

// TurnStateFor is turnStateFor: the turn a prompt belongs to, from the turn's
// thread and message; a context for another thread is not this session's.
func TurnStateFor(sessionThreadID, ctxThreadID, ctxMessageID string) TurnState {
	if ctxMessageID != "" && (ctxThreadID == "" || ctxThreadID == sessionThreadID) {
		return TurnState{ThreadID: sessionThreadID, MessageID: ctxMessageID}
	}
	return TurnState{ThreadID: sessionThreadID}
}

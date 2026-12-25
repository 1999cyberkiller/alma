package server

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/tasks"
)

// tasksChildEnv tells the Node child to push taskManager's records to Go
// (tasks.MirrorPath). ALMA_NODE_TASKS=1 keeps Go asking Node for them.
func tasksChildEnv(env []string, port int) []string {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, tasks.Env+"=") && !strings.HasPrefix(kv, tasks.StoreEnv+"=") {
			out = append(out, kv)
		}
	}
	if os.Getenv("ALMA_NODE_TASKS") != "1" {
		out = append(out, tasks.Env+"=http://127.0.0.1:"+strconv.Itoa(port))
		if tasksStoreDir() != "" {
			out = append(out, tasks.StoreEnv+"=1")
		}
	}
	return out
}

// tasksStoreDir is where Go writes taskManager's records
// (~/.config/astra-app/tasks); empty under ALMA_NODE_TASK_STORE=1.
func tasksStoreDir() string {
	if os.Getenv("ALMA_NODE_TASK_STORE") == "1" {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "astra-app", "tasks")
}

// agentTasks is listTasks() without messages: Go's copy once Node's
// snapshot is in, go-bridge(b35) before that.
func (s *Server) agentTasks(ctx context.Context) (string, error) {
	if s.taskMirror.Ready() {
		return s.taskMirror.List(), nil
	}
	text, why := s.idleAgentTasksWhy() // G22
	if why == "" {
		return text, nil
	}
	return s.Bridge.AgentTasks(httpx.WithDeferWhy(ctx, why)) // G418
}

// agentTask is getTask(id), the same way.
func (s *Server) agentTask(ctx context.Context, id string) (string, bool, error) {
	if s.taskMirror.Ready() {
		text, found := s.taskMirror.Get(id)
		return text, found, nil
	}
	if text, found, ok := s.idleAgentTask(id); ok { // G22
		return text, found, nil
	}
	return s.Bridge.AgentTask(ctx, id)
}

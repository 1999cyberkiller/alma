package turnprompt

// go-bridge(turnchannel): the channel prompts prepareTurnRequest adds for a
// Telegram, Discord or WeChat turn (electron/turn-channel.ts). Node POSTs
// {source} to ChannelPath and gets {"result": {"system", "dynamic"}}, or
// {"fallback": reason} where Go does not read the groups directory the way
// Node would (no home, a file name that is not UTF-8).

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

const (
	ChannelPath = "/__alma_go/turn/channel"
	ChannelEnv  = "ALMA_GO_TURN_CHANNEL_URL"
)

// ChannelChildEnv points the Node child at ChannelPath;
// ALMA_NODE_TURN_CHANNEL=1 keeps it in Node.
func ChannelChildEnv(env []string, url string) []string {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, ChannelEnv+"=") {
			out = append(out, kv)
		}
	}
	if os.Getenv("ALMA_NODE_TURN_CHANNEL") != "1" {
		out = append(out, ChannelEnv+"="+url)
	}
	return out
}

// ChannelParts is turn-channel.ts TurnChannelParts.
type ChannelParts struct {
	System  string `json:"system"`
	Dynamic string `json:"dynamic"`
}

var errChannelNode = errors.New("turnchannel: node")

var channelHome = os.UserHomeDir

// discordChannels is the ACTIVE DISCORD CHANNELS part; "" for the catch.
func discordChannels(dir string) (string, error) {
	if !exists(dir) {
		return "", nil
	}
	ents, err := os.ReadDir(dir) // sorted by name, as libuv's scandir
	if err != nil {
		return "", nil
	}
	var ids []string
	seen := map[string]bool{}
	for _, e := range ents {
		name := e.Name()
		if !strings.HasPrefix(name, "discord_") || !strings.HasSuffix(name, ".log") {
			continue
		}
		if !utf8.ValidString(name) {
			return "", errChannelNode
		}
		id, _, _ := strings.Cut(strings.TrimPrefix(name, "discord_"), "_")
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return "", nil
	}
	lines := make([]string, len(ids))
	for i, id := range ids {
		lines[i] = "- Channel ID: " + id + " (use `alma discord send " + id + " \"message\"` to send, `alma discord messages " + id + "` to read)"
	}
	return "\n\nACTIVE DISCORD CHANNELS — You are connected to these Discord channels:\n" + strings.Join(lines, "\n") +
		"\nIMPORTANT: When the owner asks you to send/reply in a channel, use `alma discord send <channelId> \"message\"` via Bash. Your text reply here does NOT reach other channels. Use `alma discord list` for full channel details with names.", nil
}

// Channel is turnChannel.
func Channel(source string) (ChannelParts, error) {
	switch source {
	case "telegram":
		return ChannelParts{System: telegramBase + telegramPrivate, Dynamic: telegramGroupList}, nil
	case "telegram-group":
		return ChannelParts{System: telegramBase + telegramGroupOnly, Dynamic: telegramGroupList}, nil
	case "weixin":
		return ChannelParts{System: weixinText}, nil
	case "discord":
	default:
		return ChannelParts{}, nil
	}
	home, err := channelHome()
	if err != nil || home == "" {
		return ChannelParts{}, errChannelNode
	}
	dir := filepath.Join(home, ".config", "astra-app", "groups")
	dynamic, err := discordChannels(dir)
	if err != nil {
		return ChannelParts{}, err
	}
	readme := filepath.Join(dir, "README.md")
	if exists(readme) {
		if b, err := os.ReadFile(readme); err == nil {
			dynamic += "\n\nTELEGRAM GROUPS DIRECTORY:\n" + jsonx.DecodeUTF8(b)
		}
	}
	return ChannelParts{Dynamic: dynamic}, nil
}

// ServeChannel is the bridge.
func ServeChannel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Source string `json:"source"`
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err == nil {
		err = json.Unmarshal(raw, &req)
	}
	if err != nil {
		http.Error(w, `{"error":"bad turn channel request"}`, http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	p, err := Channel(req.Source)
	if err != nil {
		_ = json.NewEncoder(w).Encode(map[string]string{"fallback": err.Error()})
		return
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(map[string]any{"result": p})
}

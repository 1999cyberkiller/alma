package telegrambridge

import (
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// G13f: buildTurnInput's group parts (message-bridge.ts), for a bot whose
// group metadata is Go's (groupmeta.go): the group's name and rules hint,
// the speaker's people profile, the recent history and the group's rules
// file. The templates are turninput_group_text.go's.

func joinParts(parts []string, vals ...string) string {
	var b strings.Builder
	for i, p := range parts {
		b.WriteString(p)
		if i < len(vals) {
			b.WriteString(vals[i])
		}
	}
	return b.String()
}

// groupPeopleContext is peopleContext: ok is false when Node is to build it.
func groupPeopleContext(home, username string) (string, bool) {
	dir := filepath.Join(home, ".config", "astra-app", "people")
	ents, err := os.ReadDir(dir)
	if err != nil {
		return "", true // not there (or not a directory: the catch)
	}
	var files []string
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".md") {
			files = append(files, e.Name())
		}
	}
	lu := strings.ToLower(username)
	speaker := ""
	for _, f := range files {
		name := strings.Replace(f, ".md", "", 1)
		if strings.ToLower(name) != lu {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			return "", true // readFileSync throws: the catch leaves it empty
		}
		if content := jsonx.TrimJS(jsonx.DecodeUTF8(b)); content != "" {
			cut, ok := cut16(content, 500)
			if !ok {
				return "", false
			}
			speaker = joinParts(speakerProfileParts, name, cut)
		}
		break
	}
	return joinParts(peopleContextParts, strconv.Itoa(len(files)), speaker), true
}

// localHM is toLocaleTimeString('en-US', {hour12: false, hour: '2-digit',
// minute: '2-digit'}): "HH:MM" in local time.
func localHM(ms float64) string {
	t := time.UnixMilli(int64(math.Floor(ms))).Local()
	h := t.Hour()
	if h == 0 && midnightIs24 {
		h = 24
	}
	return twoDigits(h) + ":" + twoDigits(t.Minute())
}

func twoDigits(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}

// recent is getRecentGroupMessages(chatId, n): the last n of the chat's
// history (copied).
func (l *ledger) recent(chatID int64, n int) []*jsonx.Object {
	l.mu.Lock()
	defer l.mu.Unlock()
	h := l.history[chatID]
	if len(h) > n {
		h = h[len(h)-n:]
	}
	return append([]*jsonx.Object(nil), h...)
}

// groupHistoryContext is groupChatContext; ok is false when Node is to
// build it (a value Go would read otherwise than JS does).
func groupHistoryContext(l *ledger, chatID int64) (string, bool) {
	msgs := l.recent(chatID, 30)
	if len(msgs) == 0 {
		return "", true
	}
	lines := make([]string, 0, len(msgs))
	for _, m := range msgs {
		var ts float64
		switch x := m.Val("timestamp").(type) {
		case float64:
			ts = x
		case int64:
			ts = float64(x)
		default:
			return "", false
		}
		if math.IsNaN(ts) || math.IsInf(ts, 0) || math.Abs(ts) > 8.64e15 {
			return "", false
		}
		from, ok1 := m.Val("from").(string)
		text, ok2 := m.Val("text").(string)
		if !ok1 || !ok2 {
			return "", false
		}
		who := "[" + from + "]"
		if from == "Alma" {
			who = "[Alma (YOU)]"
		} else if jsonx.Truthy(m.Val("isBot")) {
			who = "[" + from + " (BOT)]"
		}
		cut, ok := cut16(text, 300)
		if !ok {
			return "", false
		}
		lines = append(lines, "["+localHM(ts)+"] "+who+": "+cut)
	}
	return joinParts(groupHistoryParts, strings.Join(lines, "\n")), true
}

// groupRulesContext is groupRulesContext: groups/<chatId>.rules.md.
func groupRulesContext(home string, chatID int64) string {
	b, err := os.ReadFile(filepath.Join(home, ".config", "astra-app", "groups", jsonx.FormatNumber(float64(chatID))+".rules.md"))
	if err != nil {
		return ""
	}
	rules := jsonx.TrimJS(jsonx.DecodeUTF8(b))
	if rules == "" {
		return ""
	}
	return joinParts(groupRulesParts, rules)
}

// midnightIs24: whether midnight prints "24" (ICU's h24). Node 22 prints
// "00:05" (checked on mac1, 2026-11-23).
var midnightIs24 = false

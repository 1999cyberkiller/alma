//go:build e2e

package app

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

const msgToolsSvg = "PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHdpZHRoPSIzMjAiIGhlaWdodD0iMTgwIiB2aWV3Qm94PSIwIDAgMzIwIDE4MCI+PGRlZnM+PGxpbmVhckdyYWRpZW50IGlkPSJnIiB4MT0iMCIgeTE9IjAiIHgyPSIxIiB5Mj0iMSI+PHN0b3Agb2Zmc2V0PSIwIiBzdG9wLWNvbG9yPSIjNjFhZmVmIi8+PHN0b3Agb2Zmc2V0PSIxIiBzdG9wLWNvbG9yPSIjYzY3OGRkIi8+PC9saW5lYXJHcmFkaWVudD48L2RlZnM+PHJlY3Qgd2lkdGg9IjMyMCIgaGVpZ2h0PSIxODAiIGZpbGw9InVybCgjZykiLz48Y2lyY2xlIGN4PSI5MCIgY3k9IjkwIiByPSI0MCIgZmlsbD0iI2ZmZmZmZiIgZmlsbC1vcGFjaXR5PSIuNyIvPjwvc3ZnPg=="

// msgToolsThread builds one seeded thread: a user turn, then a reply.
func msgToolsThread(id, user string, reply []map[string]any) map[string]any {
	return map[string]any{
		"id": id, "title": id, "model": "fake:fake-1",
		"metadata":  map[string]any{"activePath": []string{id + "-u", id + "-a"}},
		"createdAt": "2026-10-30T11:00:00.000Z", "updatedAt": "2026-10-30T11:00:20.000Z",
		"messages": []any{
			map[string]any{"id": id + "-u", "role": "user", "parts": []any{map[string]any{"type": "text", "text": user}},
				"_parentId": nil, "_depth": 0, "_createdAt": "2026-10-30T11:00:00.000Z"},
			map[string]any{"id": id + "-a", "role": "assistant", "parts": append([]map[string]any{{"type": "step-start"}}, reply...),
				"_parentId": id + "-u", "_depth": 1, "_metadata": map[string]any{"model": "fake:fake-1"}, "_createdAt": "2026-10-30T11:00:02.000Z"},
		},
	}
}

func msgToolsSeed() string {
	var threads []any
	for _, s := range []string{"light", "dark"} {
		remind := "Please fix the header.\n<system-reminder>\nThe user's workspace is /tmp/demo.\nThe preview server runs on :5173.\n</system-reminder>\n" +
			"<system-reminder>alma-picked-elements:" + `{"els":[{"l":"h1","src":"src/App.tsx:19","b":"102×28","n":"Make it bolder","sh":"data:image/svg+xml;base64,` + msgToolsSvg + `"},{"l":"button.primary","src":"src/Nav.tsx:4","n":"Round the corners"}]}` + "\n</system-reminder>"
		threads = append(threads, msgToolsThread("mt-task-"+s, remind, []map[string]any{
			{"type": "tool-Task", "toolCallId": "call-task-" + s, "state": "output-available",
				"input":  map[string]any{"description": "Audit the header styles", "agent_id": "explorer", "prompt": "look"},
				"output": map[string]any{"result": "The header uses **font-medium**; switch it to `font-semibold`.", "taskId": "t1-" + s, "durationMs": 4200}},
			{"type": "text", "state": "done", "text": "Done.\n[Tool: Read]\n\n\n\nHere is a preview:\n\n```html\n<!doctype html><title>Header Demo</title><h1>Hi</h1>\n```\n\nThat is it."},
		}))
		edit := "edit this image\n<system-reminder>alma-image-edit:" + `{"r":[{"i":1,"c":"#ef4444","l":"Remove the logo"},{"i":2,"c":"#fde047","l":"Brighten the sky"}],"n":"Keep the rest unchanged."}` + "\n</system-reminder>"
		threads = append(threads, msgToolsThread("mt-script-"+s, edit, []map[string]any{
			{"type": "tool-run_script", "toolCallId": "call-rs-" + s, "state": "output-available",
				"input": map[string]any{"code": "const r = await tools.Read({path:'a.ts'})\nconsole.log(JSON.stringify({ok:true, files:3}))"},
				"output": map[string]any{"success": true, "stdout": `{"ok":true,"files":3}`, "exitCode": 0, "savedTokens": 2400,
					"toolCalls": []any{
						map[string]any{"id": "k1", "name": "Read", "ok": true, "durationMs": 12, "args": `{"path":"a.ts"}`, "resultPreview": "export const a = 1", "resultTokens": 120},
						map[string]any{"id": "k2", "name": "Grep", "ok": false, "durationMs": 1530, "error": "pattern not found"},
					}}},
			{"type": "text", "state": "done", "text": "The script finished."},
		}))
		threads = append(threads, msgToolsThread("mt-image-"+s, "<quote><file_path>src/main.ts</file_path><start_line>4</start_line><end_line>6</end_line><content>export function main() {\n  console.log(\"hi\")\n}</content></quote>Make an image, then wrap up.", []map[string]any{
			{"type": "tool-generate_image", "toolCallId": "call-img-" + s, "state": "output-available",
				"input":  map[string]any{"prompt": "a gradient"},
				"output": map[string]any{"image_base64": msgToolsSvg, "mime_type": "image/svg+xml", "content": "A soft blue-violet gradient."}},
			{"type": "tool-AttemptCompletion", "toolCallId": "call-done-" + s, "state": "output-available",
				"input": map[string]any{"result": "All **three** fixes are applied:\n\n1. Header weight\n2. Rounded buttons\n3. Brighter sky"}},
		}))
		threads = append(threads, msgToolsThread("mt-live-"+s, "Run the live script.", []map[string]any{
			{"type": "tool-run_script", "toolCallId": "call-live-" + s, "state": "input-available",
				"input": map[string]any{"code": "for (const f of files) await tools.Read({path:f})"}},
		}))
	}
	b, _ := json.Marshal(map[string]any{"threads": threads})
	return string(b)
}

func msgToolsEvent(a *App, typ string, data any) {
	b, _ := json.Marshal(data)
	a.msgToolOnEvent(api.Event{Type: typ, Data: b})
}

// TestE2EMsgTools shoots the Task card with its subagent run, the reminder
// notes and cards, the inline artifact, run_script's result and live calls,
// a tool image, the completion card and the skill extraction card.
func TestE2EMsgTools(t *testing.T) {
	a, p, tt, _ := msgE2EStart(t, msgToolsSeed())
	defer a.Close()
	for _, scheme := range []string{"light", "dark"} {
		a.themeSetting = scheme
		tt.SetDark(scheme == "dark")
		sh := func(name string) { shot(t, tt, scheme+"-"+name) }
		rest := func() {
			tt.Move(640, 20)
			tt.Advance(700 * time.Millisecond)
		}
		open := func(id string) {
			a.msgUI = msgUIState{}
			a.openThread(id)
			p.until(t, id, 10*time.Second, tt, func() bool {
				ts := a.states[id]
				return ts != nil && ts.data != nil && len(ts.data.Messages) == 2
			})
		}
		s := a.msgTools()

		// Task + subagent run + reminders + artifact + background agents + skill.
		id := "mt-task-" + scheme
		open(id)
		ctx := map[string]any{"taskId": "t1-" + scheme, "threadId": id, "parentMessageId": id + "-a",
			"parentToolCallId": "call-task-" + scheme, "subagentMessageId": "subagent-t1-" + scheme + "-1730000000"}
		msgToolsEvent(a, "subagent_message_added", map[string]any{"context": ctx, "message": map[string]any{
			"id": "subagent-t1-" + scheme + "-1730000000", "role": "assistant", "parts": []any{
				map[string]any{"type": "text", "text": "Looking at the header component first.", "state": "done"},
				map[string]any{"type": "tool-Read", "toolCallId": "sub-read-" + scheme, "state": "output-available",
					"input": map[string]any{"file_path": "src/App.tsx"}, "output": "export function Header() {}"},
				map[string]any{"type": "dynamic-tool", "toolName": "Terminal", "toolCallId": "sub-term-" + scheme, "state": "input-available",
					"input": map[string]any{"command": "rg font-medium src"}},
				map[string]any{"type": "text", "text": "The header uses **font-medium**; switch it to `font-semibold`.", "state": "done"},
			}}})
		msgToolsEvent(a, "subagent_message_completed", map[string]any{"context": ctx})
		bg := map[string]any{"taskId": "t2-" + scheme, "threadId": id, "parentMessageId": id + "-a",
			"parentToolCallId": "call-bg-" + scheme, "subagentMessageId": "subagent-t2-" + scheme + "-1730000100"}
		msgToolsEvent(a, "subagent_message_added", map[string]any{"context": bg, "message": map[string]any{
			"id": "subagent-t2-" + scheme + "-1730000100", "role": "assistant", "parts": []any{}}})
		msgToolsEvent(a, "skill_extraction_progress", map[string]any{"threadId": id, "messageId": id + "-a", "stage": "done",
			"message": "", "extractedSkill": map[string]any{"id": "sk1", "name": "header-typography", "description": "Audit and fix heading font weights across a React app.", "path": "~/.astra-app/skills/header-typography", "action": "created"}})
		rest()
		tt.Advance(time.Second)
		if r := s.subs["subagent-t1-"+scheme+"-1730000000"]; r == nil || r.streaming || len(r.acc.Msg.Message.Parts) != 4 {
			t.Errorf("%s: subagent run not folded: %+v", scheme, r)
		}
		sh("tools-task")
		s.open["rem:"+id+"-u:1"] = true
		for k := range s.open {
			if strings.HasPrefix(k, "art:") {
				delete(s.open, k)
			}
		}
		rest()
		// The picked card's thumbnail decodes off the frame: shoot it loaded.
		p.until(t, "picked thumb", 10*time.Second, tt, func() bool {
			pic := a.msgState().media.pics["data:image/svg+xml;base64,"+msgToolsSvg]
			return pic != nil && (pic.src != nil || pic.failed)
		})
		rest()
		sh("tools-reminder-open")
		for k := range s.open {
			delete(s.open, k)
		}
		// A suggestion (skillExtraction.autoSave off): Create / Preview /
		// Dismiss in place of the saved card, then back to it.
		sug := map[string]any{"suggested": true, "name": "header-typography", "description": "Audit and fix heading font weights across a React app.",
			"content": "---\nname: header-typography\n---\n\n# Steps\n\n1. rg font-medium src", "existingPath": "", "action": "created"}
		msgToolsEvent(a, "skill_extraction_progress", map[string]any{"threadId": id, "messageId": id + "-a", "stage": "suggested", "message": "", "extractedSkill": sug})
		rest()
		sh("tools-skill-suggest")
		s.skill[id+"-a"].preview = true
		rest()
		sh("tools-skill-suggest-preview")
		// No tool model to analyze with: a hint and the way to set one.
		msgToolsEvent(a, "skill_extraction_progress", map[string]any{"threadId": id, "messageId": id + "-a", "stage": "no_tool_model", "message": ""})
		rest()
		sh("tools-skill-no-tool-model")
		msgToolsEvent(a, "skill_extraction_progress", map[string]any{"threadId": id, "messageId": id + "-a", "stage": "done",
			"message": "", "extractedSkill": map[string]any{"id": "sk1", "name": "header-typography", "description": "Audit and fix heading font weights across a React app.", "path": "~/.astra-app/skills/header-typography", "action": "created"}})
		rest()
		a.msgTools().taskSet["call-task-"+scheme] = true // collapse
		var artKey string
		if arts, _ := msgParseArtifacts("```html\n<!doctype html><title>Header Demo</title><h1>Hi</h1>\n```", id+"-a-2"); len(arts) == 1 {
			artKey = "art:" + arts[0].id
		}
		s.open[artKey] = true
		rest()
		sh("tools-artifact")
		delete(s.open, artKey)

		// Image edit card + run_script result with its calls open.
		id = "mt-script-" + scheme
		open(id)
		seg := id + "-a-activity-1"
		a.msgState().segs[seg] = &msgSegState{selected: 0, hoverPhase: -1}
		a.msgState().rows[seg+"-row-1"] = true
		s.open["calls:call-rs-"+scheme] = true
		s.open["calls:call-rs-"+scheme+":k1"] = true
		rest()
		sh("tools-script")

		// Tool image + completion card + skill extraction in progress.
		id = "mt-image-" + scheme
		open(id)
		seg = id + "-a-activity-1"
		a.msgState().segs[seg] = &msgSegState{selected: 0, hoverPhase: -1}
		a.msgState().rows[seg+"-row-1"] = true
		msgToolsEvent(a, "skill_extraction_progress", map[string]any{"threadId": id, "messageId": id + "-a", "stage": "extracting",
			"message": "Crafting a new skill..."})
		p.until(t, "pics", 10*time.Second, tt, func() bool {
			for _, pic := range a.msgState().media.pics {
				if pic.src == nil && !pic.failed {
					return false
				}
			}
			return len(a.msgState().media.pics) > 0
		})
		rest()
		if _, ok := tt.Find("Quote"); !ok {
			t.Error("the user bubble shows no quote card")
		}
		if _, ok := tt.Find("src/main.ts"); !ok {
			t.Error("the quote card shows no path")
		}
		sh("tools-image")
		if ts := a.states[id]; ts != nil {
			ts.list.ScrollTo(0, ui.Start)
			rest()
			sh("tools-quote")
		}

		// Live PTC calls.
		id = "mt-live-" + scheme
		open(id)
		seg = id + "-a-activity-1"
		a.msgState().segs[seg] = &msgSegState{selected: 0, hoverPhase: -1}
		a.msgState().rows[seg+"-row-1"] = true
		for _, call := range []map[string]any{
			{"id": "p1", "name": "Read", "ok": true, "durationMs": 8, "args": `{"path":"a.ts"}`, "resultPreview": "export const a = 1", "resultTokens": 42},
			{"id": "p2", "name": "Grep", "ok": false, "durationMs": 2310, "error": "no match for /font-bold/"},
			{"id": "p3", "name": "Read", "status": "running"},
		} {
			msgToolsEvent(a, "ptc_inner_call", map[string]any{"parentToolCallId": "call-live-" + scheme, "call": call})
		}
		s.open["live:call-live-"+scheme+":p1"] = true
		rest()
		if n := len(s.ptc["call-live-"+scheme]); n != 3 {
			t.Errorf("%s: live calls = %d, want 3", scheme, n)
		}
		sh("tools-ptc-live")
	}
}

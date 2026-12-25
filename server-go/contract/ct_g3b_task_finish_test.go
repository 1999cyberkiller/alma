//go:build contract

package contract

import (
	"database/sql"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/mockllm"
)

// TestCtG3bTaskFinish: the end of a Task subagent run — its op in
// agent_op_traces (surface subagent) and the op's step rows, its
// aux_usage_records row (purpose subagent), the record's result and the
// failure's log line — for a run with a tool call, a failed request, a
// stream that breaks with an in-stream error and a background run. The
// golden is recorded in node mode; in go mode the trace, the usage row and
// the failure's stack are Go's (go-bridge(task-finish), G3b;
// ALMA_NODE_GEN_TASK_RUNTIME=1 leaves them to Node). A stack's frames are
// the runtime's own, so they are folded.
//
//	CT_UPDATE_GOLDEN=1 CT_RUN=TestCtG3bTaskFinish sh scripts/contract.sh node
//	CT_RUN=TestCtG3bTaskFinish sh scripts/contract.sh go
func TestCtG3bTaskFinish(t *testing.T) {
	c := newClient(t)
	home := ctSandboxHome(t, c)
	dir := filepath.Join(home, ".config", "astra-app", "tasks")
	llm := ctLLM(t)
	model := b5Provider(t, c, llm, "openai", nil, nil)
	providerID, _, _ := strings.Cut(model, ":")
	db := ctDB(t)

	var lines []string
	line := func(s string) { lines = append(lines, s) }
	names := map[string]string{}
	norm := func(s string) string {
		for id, name := range names {
			s = strings.ReplaceAll(s, id, name)
		}
		s = strings.ReplaceAll(s, model, "<model>")
		s = strings.ReplaceAll(s, providerID, "<provider>")
		s = g3bFrames.ReplaceAllString(s, "\n    at <frames>")
		return strings.ReplaceAll(s, home, "<home>")
	}
	ns := func(v sql.NullString) string {
		if !v.Valid {
			return "null"
		}
		return norm(v.String)
	}
	nf := func(v sql.NullFloat64) string {
		if !v.Valid {
			return "null"
		}
		return itoa(int(v.Float64))
	}

	// report is the run's trace op, its steps, its usage rows, the record's
	// result and its log.
	report := func(name, taskID, tid string, rec *jsjson.Object) {
		names[taskID] = "<task " + name + ">"
		names[tid] = "<thread " + name + ">"
		opID := "op_sub_" + taskID
		eventually(t, 15*time.Second, "op "+opID+" final", func() bool {
			var st string
			return db.QueryRow(`SELECT status FROM agent_op_traces WHERE id = ?`, opID).Scan(&st) == nil && st != "running"
		})
		var mid, otid, surface, status, reason, source, started, created, updated string
		var mdl, prov, rnorm, ended, errName, errMsg, resp sql.NullString
		var steps, in, out, cached, cw, reasoning, total, cx, dur sql.NullFloat64
		if err := db.QueryRow(`SELECT message_id, thread_id, surface, model, provider_id, status, turn_end_reason, turn_end_reason_normalized,
			turn_end_reason_source, step_count, input_tokens, output_tokens, cached_input_tokens, cache_write_input_tokens, reasoning_tokens,
			total_tokens, context_tokens, duration_ms, error_name, error_message, provider_response_id, started_at, ended_at, created_at, updated_at
			FROM agent_op_traces WHERE id = ?`, opID).Scan(&mid, &otid, &surface, &mdl, &prov, &status, &reason, &rnorm, &source, &steps, &in, &out,
			&cached, &cw, &reasoning, &total, &cx, &dur, &errName, &errMsg, &resp, &started, &ended, &created, &updated); err != nil {
			t.Fatalf("%s: trace op %s: %v", name, opID, err)
		}
		line(name + " op message=" + norm(mid) + " thread=" + norm(otid) + " surface=" + surface + " model=" + ns(mdl) + " provider=" + ns(prov))
		line(name + " op status=" + status + " reason=" + reason + " normalized=" + ns(rnorm) + " source=" + source +
			" error=" + ns(errName) + " message=" + ns(errMsg))
		line(name + " op steps=" + nf(steps) + " in=" + nf(in) + " out=" + nf(out) + " cached=" + nf(cached) + " cacheWrite=" + nf(cw) +
			" reasoning=" + nf(reasoning) + " total=" + nf(total) + " context=" + nf(cx) + " responseId=" + boolStr(resp.Valid && resp.String != ""))
		line(name + " op times ISO: " + boolStr(turnUsageISO.MatchString(started) && turnUsageISO.MatchString(created) && turnUsageISO.MatchString(updated)) +
			", ended: " + boolStr(ended.Valid && turnUsageISO.MatchString(ended.String)) + ", ended after start: " + boolStr(ended.String >= started) +
			", duration>=0: " + boolStr(dur.Valid && dur.Float64 >= 0))
		rows, err := db.Query(`SELECT id, op_id, message_id, thread_id, seq, step_number, step_type, raw_finish_reason, finish_reason,
			input_tokens, output_tokens, cached_input_tokens, cache_write_input_tokens, reasoning_tokens, total_tokens, tool_call_count,
			tool_names, text_preview, warnings, provider_response_id, duration_ms, created_at FROM agent_op_trace_steps WHERE op_id = ? ORDER BY seq`, opID)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var sid, sop, smid, stid, typ, screated string
			var seq, num, sin, sout, scached, scw, sreason, stotal, calls, sdur sql.NullFloat64
			var raw, fin, snames, preview, warns, sresp sql.NullString
			if err := rows.Scan(&sid, &sop, &smid, &stid, &seq, &num, &typ, &raw, &fin, &sin, &sout, &scached, &scw, &sreason, &stotal, &calls,
				&snames, &preview, &warns, &sresp, &sdur, &screated); err != nil {
				t.Fatal(err)
			}
			line(name + " step " + nf(seq) + " id=op+seq: " + boolStr(sid == opID+"__"+nf(seq)) + " ids: " + boolStr(sop == opID && smid == mid && stid == otid) +
				" number=" + nf(num) + " type=" + typ + " raw=" + ns(raw) + " finish=" + ns(fin))
			line(name + " step " + nf(seq) + " in=" + nf(sin) + " out=" + nf(sout) + " cached=" + nf(scached) + " cacheWrite=" + nf(scw) + " reasoning=" +
				nf(sreason) + " total=" + nf(stotal) + " calls=" + nf(calls) + " names=" + ns(snames) + " preview=" + ns(preview) + " warnings=" + ns(warns) +
				" responseId=" + boolStr(sresp.Valid && sresp.String != "") + " duration>=0: " + boolStr(sdur.Float64 >= 0) +
				" created ISO: " + boolStr(turnUsageISO.MatchString(screated)))
		}
		rows.Close()

		urows, err := db.Query(`SELECT id, purpose, model, provider_id, thread_id, date, input_tokens, output_tokens, cached_input_tokens,
			cache_write_input_tokens, reasoning_tokens, total_tokens, timestamp, created_at FROM aux_usage_records
			WHERE purpose = 'subagent' AND thread_id = ? ORDER BY timestamp`, tid)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for urows.Next() {
			n++
			var id, purpose, date, ts, ucreated string
			var umodel, uprov, uthread sql.NullString
			var uin, uout, ucached, ucw, ureason, utotal sql.NullFloat64
			if err := urows.Scan(&id, &purpose, &umodel, &uprov, &uthread, &date, &uin, &uout, &ucached, &ucw, &ureason, &utotal, &ts, &ucreated); err != nil {
				t.Fatal(err)
			}
			line(name + " usage purpose=" + purpose + " model=" + ns(umodel) + " provider=" + ns(uprov) + " thread=" + ns(uthread) +
				" in=" + nf(uin) + " out=" + nf(uout) + " cached=" + nf(ucached) + " cacheWrite=" + nf(ucw) + " reasoning=" + nf(ureason) + " total=" + nf(utotal))
			line(name + " usage id=" + boolStr(g3bAuxID.MatchString(id)) + " ISO: " + boolStr(turnUsageISO.MatchString(ts) && turnUsageISO.MatchString(ucreated)) +
				" date=ts: " + boolStr(len(ts) >= 10 && date == ts[:10]))
		}
		urows.Close()
		line(name + " usage rows=" + itoa(n))

		res, _ := rec.Get("result")
		ro, _ := res.(*jsjson.Object)
		line(name + " record status=" + rec.GetString("status") + " result keys=" + strings.Join(ro.Keys(), ",") + " error=" + norm(ro.GetString("error")))
		if fv, ok := ro.Get("failure"); ok {
			if f, _ := fv.(*jsjson.Object); f != nil {
				if s := f.GetString("stack"); s != "" {
					f.Set("stack", norm(s))
				}
			}
			line(name + " failure " + norm(jsjson.MarshalString(fv)))
		}
		for _, l := range ctTaskLog(t, rec) {
			line(name + " log " + norm(l))
		}
	}

	// turn runs one parent turn that calls Task with args.
	turn := func(tag, callID, args string) string {
		llm.On(func(r *mockllm.Request) bool { return r.Stream && r.HasToolResult(callID) }, mockllm.Reply{Text: "parent done " + tag})
		llm.Once(func(r *mockllm.Request) bool {
			return r.Stream && strings.Contains(r.LastUserText(), tag+"-go") && !r.HasToolResult(callID)
		}, mockllm.Reply{ToolCalls: []mockllm.ToolCall{{ID: callID, Name: "Task", Args: args}}})
		tid := str(ctThread(t, c, map[string]any{"model": model})["id"])
		ws := wsDial(t, "/ws/threads")
		evs := turnEvents(t, ws, generate(t, ws, tid, model, tag+"-go"), tid)
		if indexOf(evs, 0, isType("generation_completed")) < 0 {
			t.Fatalf("%s: turn did not complete; types %v", tag, evTypes(evs))
		}
		return tid
	}
	taskArgs := func(desc, prompt, extra string) string {
		return `{"description":"` + desc + `","prompt":"` + prompt + `","subagent_type":"general-purpose","model":"` + model + `"` + extra + `}`
	}

	// A run with a tool call: two steps with their usage.
	{
		tag := uniq("ct-g3b-tool")
		names[tag] = "<tag>"
		subPrompt, subFinal, readCall, callID := "G3BTOOL "+tag, "G3BRESULT "+tag, "call_g3b_read", "call_g3b_tool"
		file := filepath.Join(home, "ct-g3b-"+tag+".txt")
		if err := os.WriteFile(file, []byte("g3b file\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		llm.On(func(r *mockllm.Request) bool { return r.Stream && r.HasToolResult(readCall) },
			mockllm.Reply{Text: subFinal, Usage: &mockllm.Usage{Input: 150, Output: 40, Reasoning: 5, CachedInput: 30}})
		llm.Once(func(r *mockllm.Request) bool {
			return r.Stream && strings.Contains(r.LastUserText(), subPrompt) && !r.HasToolResult(readCall)
		}, mockllm.Reply{ToolCalls: []mockllm.ToolCall{{ID: readCall, Name: "Read", Args: `{"file_path":"` + file + `"}`}},
			Usage: &mockllm.Usage{Input: 100, Output: 20, Reasoning: 3, CachedInput: 10}})
		tid := turn(tag, callID, taskArgs("g3b tool", subPrompt, ""))
		out := ctLastToolOutput(t, llm, callID)
		report("tool", out.GetString("taskId"), tid, ctTaskRecord(t, dir, subPrompt, "completed"))
	}

	// A failed request.
	{
		tag := uniq("ct-g3b-fail")
		names[tag] = "<tag>"
		subPrompt, callID := "G3BFAIL "+tag, "call_g3b_fail"
		names["g3b refused "+tag] = "g3b refused <tag>"
		llm.On(func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), subPrompt) },
			mockllm.Reply{Status: 400, ErrorMessage: "g3b refused " + tag})
		tid := turn(tag, callID, taskArgs("g3b fail", subPrompt, ""))
		out := ctLastToolOutput(t, llm, callID)
		report("fail", out.GetString("taskId"), tid, ctTaskRecord(t, dir, subPrompt, "failed"))
	}

	// A stream that breaks with an in-stream error after some text.
	{
		tag := uniq("ct-g3b-stream")
		names[tag] = "<tag>"
		subPrompt, callID := "G3BSTREAM "+tag, "call_g3b_stream"
		names["g3b stream broke "+tag] = "g3b stream broke <tag>"
		llm.On(func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), subPrompt) },
			mockllm.Reply{Text: "half an answer", StreamError: "g3b stream broke " + tag, StreamErrorType: "invalid_request_error"})
		tid := turn(tag, callID, taskArgs("g3b stream", subPrompt, ""))
		out := ctLastToolOutput(t, llm, callID)
		rec := g3SettledRecord(t, dir, subPrompt)
		report("stream", out.GetString("taskId"), tid, rec)
	}

	// A background run.
	{
		tag := uniq("ct-g3b-bg")
		names[tag] = "<tag>"
		subPrompt, subFinal, callID := "G3BBG "+tag, "G3BBGRESULT "+tag, "call_g3b_bg"
		llm.On(func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), subPrompt) },
			mockllm.Reply{Text: subFinal, Delay: 100 * time.Millisecond, Usage: &mockllm.Usage{Input: 70, Output: 15}})
		tid := turn(tag, callID, taskArgs("g3b bg", subPrompt, `,"run_in_background":true`))
		out := ctLastToolOutput(t, llm, callID)
		report("bg", out.GetString("taskId"), tid, ctTaskRecord(t, dir, subPrompt, "completed"))
	}

	goldenCompare(t, "g3b_task_finish.txt", lines)
}

// g3bFrames is a stack's frame lines.
var g3bFrames = regexp.MustCompile(`(\n    at [^\n]*)+`)

// g3bAuxID is saveAuxUsageRecord's id.
var g3bAuxID = regexp.MustCompile(`^aux_[0-9a-z]+_[0-9a-z]{1,8}$`)

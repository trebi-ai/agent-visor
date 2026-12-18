package agentvisor

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	agentwire "github.com/trebi-ai/agent-wire"
)

const (
	trCodexMainID = "01a12345-6789-7abc-8def-0123456789ab"
	trCodexSubID  = "01a12345-6789-7abc-8def-0123456789ac"
)

func trFixture(t *testing.T, parts ...string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(append([]string{"testdata", "transcript"}, parts...)...))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func trWrite(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// trCodexDay gives the day folder that agent-wire searches for a Codex id.
func trCodexDay(id string) string {
	h := id[0:8] + id[9:13]
	n, err := strconv.ParseUint(h, 16, 64)
	if err != nil {
		panic(err)
	}
	day := time.UnixMilli(int64(n)).In(time.Local)
	return filepath.Join(day.Format("2006"), day.Format("01"), day.Format("02"))
}

func trCodexPath(home, id string) string {
	return filepath.Join(home, "harness", "codex", "sessions", trCodexDay(id), "rollout-2026-10-22T10-00-00-"+id+".jsonl")
}

func trCodexHome(t *testing.T, home string) string {
	t.Helper()
	mainPath := trCodexPath(home, trCodexMainID)
	trWrite(t, mainPath, trFixture(t, "codex", "rollout-0.177.4", "main.jsonl"))
	trWrite(t, trCodexPath(home, trCodexSubID), trFixture(t, "codex", "rollout-0.177.4", "sub.jsonl"))
	return mainPath
}

func trHook(t *testing.T, v *Visor, harness, event, cwd, vendorID, transcript string, extra map[string]any) Session {
	t.Helper()
	p := map[string]any{"transcript_path": transcript}
	maps.Copy(p, extra)
	return hookCall(t, v, HookCall{Harness: harness, Payload: hookPayload(t, event, vendorID, cwd, p)})
}

func trStart(t *testing.T, v *Visor, harness, cwd, vendorID, transcript string) string {
	t.Helper()
	s := trHook(t, v, harness, "SessionStart", cwd, vendorID, transcript, map[string]any{"source": "startup"})
	if s.ID == "" {
		t.Fatal("no observed session")
	}
	return s.ID
}

func trStop(t *testing.T, v *Visor, harness, cwd, vendorID, transcript string) {
	t.Helper()
	trHook(t, v, harness, "Stop", cwd, vendorID, transcript, map[string]any{"last_assistant_message": "done"})
}

func trSessionEvents(t *testing.T, v *Visor, id string) []Event {
	t.Helper()
	rows, err := v.st.Events(t.Context(), 0, v.events.head(), []string{id}, 10000)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]Event, 0, len(rows))
	for _, r := range rows {
		var e Event
		if err := json.Unmarshal(r.Data, &e); err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
	}
	return out
}

func trImportedUsage(t *testing.T, v *Visor, id string) []string {
	t.Helper()
	var out []string
	for _, e := range trSessionEvents(t, v, id) {
		if e.Type == EventUsage && e.Source == SourceTranscript && e.Usage != nil {
			out = append(out, e.Usage.MessageID)
		}
	}
	return out
}

func trImportedTools(t *testing.T, v *Visor, id string) []string {
	t.Helper()
	var out []string
	for _, e := range trSessionEvents(t, v, id) {
		if e.Type == EventTool && e.Source == SourceTranscript && e.Tool != nil {
			out = append(out, e.Tool.ID)
		}
	}
	return out
}

func trAt(t *testing.T, s string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

func TestObservedCodexUsage(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	home := t.TempDir()
	v := newTestVisor(t, home, "", nil)
	defer v.Close(ctx)
	mainPath := trCodexHome(t, home)
	cwd := t.TempDir()
	id := trStart(t, v, "codex", cwd, trCodexMainID, mainPath)
	trStop(t, v, "codex", cwd, trCodexMainID, mainPath)

	got, err := v.SessionUsage(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	wantTotal := Usage{Input: 1600, Output: 180, CacheRead: 200, CacheCreation: 50, Reasoning: 35, Model: "model-a"}
	if got.Total != wantTotal {
		t.Fatalf("total = %+v, want %+v", got.Total, wantTotal)
	}
	if got.Pending != (Usage{}) {
		t.Fatalf("pending = %+v, want zero", got.Pending)
	}
	wantModel := Usage{Input: 1600, Output: 180, CacheRead: 200, CacheCreation: 50, Reasoning: 35, Model: "model-a"}
	if !slices.ContainsFunc(got.Models, func(u Usage) bool { return u == wantModel }) {
		t.Fatalf("models = %+v, want %+v", got.Models, wantModel)
	}
}

func TestObservedCodexSpans(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	home := t.TempDir()
	v := newTestVisor(t, home, "", nil)
	defer v.Close(ctx)
	mainPath := trCodexHome(t, home)
	cwd := t.TempDir()
	id := trStart(t, v, "codex", cwd, trCodexMainID, mainPath)
	trStop(t, v, "codex", cwd, trCodexMainID, mainPath)

	got, err := v.SessionSpans(ctx, id, SpanFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Open) != 0 {
		t.Fatalf("open spans = %+v, want none", got.Open)
	}
	byID := map[string]Span{}
	for _, s := range got.Spans {
		byID[s.ID] = s
	}
	model, ok := byID[id+":model:resp-1"]
	if !ok || model.Type != SpanModel || model.Status != SpanCompleted ||
		!model.Start.Equal(trAt(t, "2026-12-17T10:00:02.050Z")) || !model.End.Equal(trAt(t, "2026-12-17T10:00:02.100Z")) {
		t.Fatalf("model span = %+v, %v", model, ok)
	}
	tool, ok := byID[id+":tool:call-shell"]
	if !ok || tool.Type != SpanTool || tool.Tool != "command" || tool.ToolKind != "exec" || tool.ToolID != "call-shell" ||
		tool.Status != SpanCompleted ||
		!tool.Start.Equal(trAt(t, "2026-12-17T10:00:01.000Z")) || !tool.End.Equal(trAt(t, "2026-12-17T10:00:02.000Z")) {
		t.Fatalf("tool span = %+v, %v", tool, ok)
	}
	if got.Spans[0].Start.After(time.Now().Add(-time.Hour)) {
		t.Fatalf("span start looks like import time: %+v", got.Spans[0])
	}
}

func TestObservedImportResume(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	home := t.TempDir()
	lines := strings.Split(strings.TrimSuffix(string(trFixture(t, "codex", "rollout-0.177.4", "main.jsonl")), "\n"), "\n")
	if len(lines) < 30 {
		t.Fatalf("fixture has %d lines", len(lines))
	}
	mainPath := trCodexPath(home, trCodexMainID)
	trWrite(t, mainPath, []byte(strings.Join(lines[:21], "\n")+"\n"))
	trWrite(t, trCodexPath(home, trCodexSubID), trFixture(t, "codex", "rollout-0.177.4", "sub.jsonl"))
	cwd := t.TempDir()

	v := newTestVisor(t, home, "", nil)
	id := trStart(t, v, "codex", cwd, trCodexMainID, mainPath)
	trStop(t, v, "codex", cwd, trCodexMainID, mainPath)
	first, err := v.SessionUsage(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Usage{Input: 800, Output: 100, CacheRead: 200, CacheCreation: 50, Reasoning: 20, Model: "model-a"}); first.Total != want {
		t.Fatalf("first total = %+v, want %+v", first.Total, want)
	}
	if ids := trImportedUsage(t, v, id); !slices.Equal(ids, []string{"resp-1"}) {
		t.Fatalf("first usage ids = %v", ids)
	}

	// More lines arrive before the next stop.
	data, err := os.OpenFile(mainPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := data.WriteString(strings.Join(lines[21:], "\n") + "\n"); err != nil {
		t.Fatal(err)
	}
	if err := data.Close(); err != nil {
		t.Fatal(err)
	}
	trStop(t, v, "codex", cwd, trCodexMainID, mainPath)
	second, err := v.SessionUsage(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Usage{Input: 1600, Output: 180, CacheRead: 200, CacheCreation: 50, Reasoning: 35}); second.Total != want {
		t.Fatalf("second total = %+v, want %+v", second.Total, want)
	}
	if ids := trImportedUsage(t, v, id); !slices.Equal(ids, []string{"resp-1", "resp-2", "resp-3"}) {
		t.Fatalf("second usage ids = %v", ids)
	}

	// A new call arrives after a visor restart. The cursor comes from the store.
	extra := `{"timestamp":"2026-12-17T10:00:12.000Z","ordinal":30,"type":"token_usage_record","payload":{"thread_id":"` + trCodexMainID + `","response_id":"resp-4","model":"model-a","usage":{"input_tokens":50,"cached_input_tokens":0,"cache_write_input_tokens":0,"output_tokens":5,"reasoning_output_tokens":0}}}` + "\n"
	data, err = os.OpenFile(mainPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := data.WriteString(extra); err != nil {
		t.Fatal(err)
	}
	if err := data.Close(); err != nil {
		t.Fatal(err)
	}
	if err := v.Close(ctx); err != nil {
		t.Fatal(err)
	}
	v2 := newTestVisor(t, home, "", nil)
	defer v2.Close(ctx)
	third, err := v2.SessionUsage(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Usage{Input: 1650, Output: 185, CacheRead: 200, CacheCreation: 50, Reasoning: 35}); third.Total != want {
		t.Fatalf("third total = %+v, want %+v", third.Total, want)
	}
	if ids := trImportedUsage(t, v2, id); !slices.Equal(ids, []string{"resp-1", "resp-2", "resp-3", "resp-4"}) {
		t.Fatalf("third usage ids = %v", ids)
	}
}

func TestObservedImportReset(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	home := t.TempDir()
	v := newTestVisor(t, home, "", nil)
	defer v.Close(ctx)
	mainPath := trCodexHome(t, home)
	cwd := t.TempDir()
	id := trStart(t, v, "codex", cwd, trCodexMainID, mainPath)
	trStop(t, v, "codex", cwd, trCodexMainID, mainPath)
	first, err := v.SessionUsage(ctx, id)
	if err != nil {
		t.Fatal(err)
	}

	state, err := v.loadTranscriptState(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := state.Files[mainPath]
	if !ok {
		t.Fatalf("no state for %s: %+v", mainPath, state)
	}
	entry.Cursor = agentwire.TranscriptCursor{Offset: 1 << 30}
	state.Files[mainPath] = entry
	if err := v.saveTranscriptState(ctx, id, state); err != nil {
		t.Fatal(err)
	}

	second, err := v.SessionUsage(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if second.Total != first.Total || !slices.Equal(second.Models, first.Models) || !slices.Equal(second.Tools, first.Tools) || second.Pending != first.Pending {
		t.Fatalf("totals changed after reset:\nfirst  %+v\nsecond %+v", first, second)
	}
	if ids := trImportedUsage(t, v, id); len(ids) != 6 {
		t.Fatalf("usage ids after reset = %v, want the repeated events", ids)
	}
}

func TestObservedSubagentUsage(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	home := t.TempDir()
	v := newTestVisor(t, home, "", nil)
	defer v.Close(ctx)
	mainPath := trCodexHome(t, home)
	subPath := trCodexPath(home, trCodexSubID)
	data, err := os.OpenFile(subPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	extra := strings.Join([]string{
		`{"timestamp":"2026-12-17T10:00:05.400Z","ordinal":3,"type":"token_usage_record","payload":{"thread_id":"` + trCodexSubID + `","response_id":"resp-sub","model":"model-a","usage":{"input_tokens":400,"cached_input_tokens":0,"cache_write_input_tokens":0,"output_tokens":40,"reasoning_output_tokens":4}}}`,
		`{"timestamp":"2026-12-17T10:00:05.500Z","ordinal":4,"type":"response_item","payload":{"type":"function_call","name":"exec_command","namespace":null,"arguments":"{\"cmd\":\"ls\"}","call_id":"call-sub"}}`,
		`{"timestamp":"2026-12-17T10:00:05.600Z","ordinal":5,"type":"response_item","payload":{"type":"function_call_output","call_id":"call-sub","output":"<text>"}}`,
	}, "\n") + "\n"
	if _, err := data.WriteString(extra); err != nil {
		t.Fatal(err)
	}
	if err := data.Close(); err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	id := trStart(t, v, "codex", cwd, trCodexMainID, mainPath)
	trStop(t, v, "codex", cwd, trCodexMainID, mainPath)

	got, err := v.SessionUsage(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	wantTool := Usage{Input: 400, Output: 40, Reasoning: 4, Model: "model-a", ParentToolUseID: "call-spawn"}
	if !slices.Contains(got.Tools, wantTool) {
		t.Fatalf("tools = %+v, want %+v", got.Tools, wantTool)
	}
	if want := (Usage{Input: 2000, Output: 220, CacheRead: 200, CacheCreation: 50, Reasoning: 39, Model: "model-a"}); got.Total != want {
		t.Fatalf("total = %+v, want %+v", got.Total, want)
	}
	for _, e := range trSessionEvents(t, v, id) {
		if e.Type == EventUsage && e.Source == SourceTranscript && e.Usage != nil && e.Usage.MessageID == "resp-sub" &&
			e.Usage.ParentToolUseID != "call-spawn" {
			t.Fatalf("sub usage event = %+v", e)
		}
	}
	if tools := trImportedTools(t, v, id); slices.Contains(tools, "call-sub") {
		t.Fatalf("sub-agent tool imported: %v", tools)
	}
}

func TestObservedNoTranscript(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	for name, harness := range map[string]string{"codex": "codex", "claude": "claude"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			v := newTestVisor(t, home, "", nil)
			defer v.Close(ctx)
			cwd := t.TempDir()
			missing := filepath.Join(cwd, "missing.jsonl")
			s := trHook(t, v, harness, "SessionStart", cwd, "v-missing", missing, map[string]any{"source": "startup"})
			trStop(t, v, harness, cwd, "v-missing", missing)
			if s.ID == "" {
				t.Fatal("no observed session")
			}
			u, err := v.SessionUsage(ctx, s.ID)
			if err != nil {
				t.Fatal(err)
			}
			if u.Total != (Usage{}) || u.Pending != (Usage{}) {
				t.Fatalf("usage = %+v, want zero totals", u)
			}
			sp, err := v.SessionSpans(ctx, s.ID, SpanFilter{})
			if err != nil {
				t.Fatal(err)
			}
			if len(sp.Spans) != 0 || len(sp.Open) != 0 {
				t.Fatalf("spans = %+v, want none", sp)
			}
		})
	}
}

func TestTranscriptStateRoundTrip(t *testing.T) {
	t.Parallel()
	state := transcriptState{Files: map[string]transcriptFile{
		"/a.jsonl": {Harness: "codex", Session: trCodexMainID, Cursor: agentwire.TranscriptCursor{Offset: 10}},
		"/b.jsonl": {Harness: "codex", Session: trCodexSubID, Parent: trCodexMainID, ParentTool: "call-spawn"},
	}}
	data, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	var got transcriptState
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(state, got) {
		t.Fatalf("round trip: %+v vs %+v", got, state)
	}
	if !strings.Contains(string(data), `"parentTool":"call-spawn"`) {
		t.Fatalf("json = %s", data)
	}
}

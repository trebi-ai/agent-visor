package agentvisor

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestSessionSpansFold(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	at := func(ms int) time.Time { return t0.Add(time.Duration(ms) * time.Millisecond) }
	for name, tc := range map[string]struct {
		events []Event
		want   SessionSpans
	}{
		"model then tool": {
			events: []Event{
				{At: at(0), Type: EventUser, Input: true, Text: "Fix it."},
				{At: at(2000), Type: EventAssistant, Text: "I run the tests."},
				toolEvent(at(2100), "toolu_1", toolStarted),
				toolEvent(at(9000), "toolu_1", string(SpanCompleted)),
				{At: at(12000), Type: EventAssistant, Text: "Done."},
				{At: at(12500), Type: EventResult, Result: &Result{}},
			},
			want: SessionSpans{Session: "s1", Seq: 6, Spans: []Span{
				{ID: "s1:model:1", Type: SpanModel, Start: at(0), End: at(2000), Status: SpanCompleted, Seq: 3},
				{ID: "s1:tool:toolu_1", Type: SpanTool, Start: at(2100), End: at(9000), Tool: "Bash", ToolKind: "exec", ToolID: "toolu_1", Status: SpanCompleted, Seq: 4},
				{ID: "s1:model:4", Type: SpanModel, Start: at(9000), End: at(12000), Status: SpanCompleted, Seq: 6},
			}},
		},
		"request": {
			events: []Event{
				{At: at(0), Type: EventRequest, Request: &Request{ID: "perm_1", Tool: "Bash", Kind: "permission", Input: "ls", ToolUseID: "toolu_1"}},
				{At: at(15000), Type: EventRequestClosed, RequestID: "perm_1"},
			},
			want: SessionSpans{Session: "s1", Seq: 2, Spans: []Span{
				{ID: "s1:request:perm_1", Type: SpanRequest, Start: at(0), End: at(15000), Tool: "Bash", ToolID: "toolu_1", RequestKind: "permission", Status: SpanCompleted, Seq: 2},
			}},
		},
		"tool with no id": {
			events: []Event{
				toolEvent(at(0), "", ""),
				toolEvent(at(10), "", toolStarted),
			},
			want: SessionSpans{Session: "s1", Seq: 2},
		},
		"exit closes open spans": {
			events: []Event{
				toolEvent(at(0), "toolu_1", toolStarted),
				{At: at(5000), Type: EventExit},
			},
			want: SessionSpans{Session: "s1", Seq: 2, Spans: []Span{
				{ID: "s1:tool:toolu_1", Type: SpanTool, Start: at(0), End: at(5000), Tool: "Bash", ToolKind: "exec", ToolID: "toolu_1", Status: SpanFailed, Seq: 2},
			}},
		},
		"cancelled tool": {
			events: []Event{
				toolEvent(at(0), "toolu_1", toolStarted),
				{At: at(700), Type: EventTool, Tool: &Tool{ID: "toolu_1", Status: string(SpanCancelled)}},
			},
			want: SessionSpans{Session: "s1", Seq: 2, Spans: []Span{
				{ID: "s1:tool:toolu_1", Type: SpanTool, Start: at(0), End: at(700), Tool: "Bash", ToolKind: "exec", ToolID: "toolu_1", Status: SpanCancelled, Seq: 2},
			}, Open: []Span{{ID: "s1:model:2", Type: SpanModel, Start: at(700)}}},
		},
		"a repeated start keeps the first start": {
			events: []Event{
				toolEvent(at(0), "toolu_1", toolStarted),
				toolEvent(at(300), "toolu_1", toolStarted),
			},
			want: SessionSpans{Session: "s1", Seq: 2, Open: []Span{
				{ID: "s1:tool:toolu_1", Type: SpanTool, Start: at(0), Tool: "Bash", ToolKind: "exec", ToolID: "toolu_1"},
			}},
		},
		"a model stretch with no message gives no span": {
			events: []Event{
				{At: at(0), Type: EventUser, Input: true},
				toolEvent(at(400), "toolu_1", toolStarted),
			},
			want: SessionSpans{Session: "s1", Seq: 2, Open: []Span{
				{ID: "s1:tool:toolu_1", Type: SpanTool, Start: at(400), Tool: "Bash", ToolKind: "exec", ToolID: "toolu_1"},
			}},
		},
		"parallel tools open one model span after the last": {
			events: []Event{
				toolEvent(at(0), "a", toolStarted),
				toolEvent(at(10), "b", toolStarted),
				toolEvent(at(500), "a", string(SpanCompleted)),
				toolEvent(at(800), "b", string(SpanFailed)),
				{At: at(900), Type: EventThought, Text: "Hm."},
				{At: at(1000), Type: EventResult, Result: &Result{}},
			},
			want: SessionSpans{Session: "s1", Seq: 6, Spans: []Span{
				{ID: "s1:tool:a", Type: SpanTool, Start: at(0), End: at(500), Tool: "Bash", ToolKind: "exec", ToolID: "a", Status: SpanCompleted, Seq: 3},
				{ID: "s1:tool:b", Type: SpanTool, Start: at(10), End: at(800), Tool: "Bash", ToolKind: "exec", ToolID: "b", Status: SpanFailed, Seq: 4},
				{ID: "s1:model:4", Type: SpanModel, Start: at(800), End: at(900), Status: SpanCompleted, Seq: 6},
			}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newSpanFold("s1")
			for i, e := range tc.events {
				e.Seq = uint64(i + 1)
				f.apply(e)
			}
			if got := f.since(0); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got  %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

func TestSessionSpansHaveNoInput(t *testing.T) {
	t.Parallel()
	f := newSpanFold("s1")
	at := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	f.apply(Event{Seq: 1, At: at, Type: EventTool, Tool: &Tool{ID: "t", Name: "Bash", Input: "secret-in", Output: "secret-out", Status: toolStarted}})
	f.apply(Event{Seq: 2, At: at, Type: EventTool, Tool: &Tool{ID: "t", Input: "secret-in", Output: "secret-out", Status: string(SpanCompleted)}})
	f.apply(Event{Seq: 3, At: at, Type: EventRequest, Request: &Request{ID: "r", Question: "secret-q", Input: "secret-in"}})
	data, err := json.Marshal(f.since(0))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{`"input"`, `"output"`, `"text"`, "secret"} {
		if strings.Contains(string(data), s) {
			t.Errorf("the spans have %s: %s", s, data)
		}
	}
}

func TestSessionSpansIncremental(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	v, err := New(ctx, Options{Home: t.TempDir(), Client: "test"})
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close(ctx)
	v.mu.Lock()
	v.sessions["s1"] = &record{s: Session{ID: "s1"}}
	v.mu.Unlock()
	t0 := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	add := func(events ...Event) {
		for i, e := range events {
			e.Session, e.At = "s1", t0.Add(time.Duration(i)*time.Second)
			if _, err := v.events.append(ctx, e); err != nil {
				t.Fatal(err)
			}
			if _, err := v.events.append(ctx, Event{Session: "s2", Type: EventAssistant}); err != nil {
				t.Fatal(err)
			}
		}
	}
	read := func(after uint64) SessionSpans {
		got, err := v.SessionSpans(ctx, "s1", SpanFilter{After: after})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	add(Event{Type: EventUser, Input: true}, Event{Type: EventAssistant}, toolEvent(time.Time{}, "toolu_1", toolStarted))
	first := read(0)
	if len(first.Spans) != 1 || first.Spans[0].Type != SpanModel || len(first.Open) != 1 || first.Open[0].ToolID != "toolu_1" {
		t.Fatalf("first read %+v", first)
	}
	add(toolEvent(time.Time{}, "toolu_1", string(SpanCompleted)), Event{Type: EventAssistant}, Event{Type: EventResult, Result: &Result{}})
	next := read(first.Seq)
	if len(next.Spans) != 2 || next.Spans[0].ToolID != "toolu_1" || next.Spans[1].Type != SpanModel || next.Open != nil {
		t.Fatalf("next read %+v", next)
	}
	if all := read(0); !reflect.DeepEqual(all.Spans, append(first.Spans, next.Spans...)) || all.Seq != next.Seq {
		t.Fatalf("full read %+v", all)
	}
	if _, err := v.SessionSpans(ctx, "nope", SpanFilter{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown session: %v", err)
	}
}

func TestClientSessionSpans(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	v, err := New(ctx, Options{Home: t.TempDir(), Client: "test"})
	if err != nil {
		t.Fatal(err)
	}
	v.mu.Lock()
	v.sessions["s1"] = &record{s: Session{ID: "s1"}}
	v.mu.Unlock()
	t0 := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	for i, e := range []Event{
		{Type: EventUser, Input: true}, {Type: EventAssistant}, toolEvent(time.Time{}, "a", toolStarted),
		toolEvent(time.Time{}, "a", string(SpanCompleted)), toolEvent(time.Time{}, "b", toolStarted),
		{Type: EventRequest, Request: &Request{ID: "perm_1", Kind: "permission"}},
	} {
		e.Session, e.At = "s1", t0.Add(time.Duration(i)*time.Second)
		if _, err := v.events.append(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	sock := shortSocket(t)
	ts := serveTest(t, v, sock)
	defer ts.stop(t)
	c := dialTest(t, sock)
	defer c.Close(ctx)
	for _, f := range []SpanFilter{{}, {After: 3}} {
		got, err := c.SessionSpans(ctx, "s1", f)
		if err != nil {
			t.Fatal(err)
		}
		want, err := v.SessionSpans(ctx, "s1", f)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("after %d: client %+v\nvisor %+v", f.After, got, want)
		}
	}
	if _, err := c.SessionSpans(ctx, "nope", SpanFilter{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown session: %v", err)
	}
}

func TestImportedEventsLeaveLiveRulesSpans(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	at := func(ms int) time.Time { return t0.Add(time.Duration(ms) * time.Millisecond) }
	// A driven sequence with no Source keeps the live rules, even with Start.
	f := newSpanFold("s1")
	for _, e := range []Event{
		{At: at(0), Start: at(0), Type: EventUser, Input: true},
		{At: at(1000), Start: at(0), Type: EventAssistant, Text: "run"},
		{At: at(2000), Start: at(0), Type: EventTool, Tool: &Tool{ID: "a", Name: "Bash", Kind: "exec", Status: toolStarted}},
		{At: at(4000), Start: at(0), Type: EventTool, Tool: &Tool{ID: "a", Name: "Bash", Kind: "exec", Status: string(SpanCompleted)}},
		{At: at(4500), Type: EventAssistant, Text: "done"},
		{At: at(5000), Type: EventResult, Result: &Result{}},
	} {
		f.seq++
		e.Seq = f.seq
		f.apply(e)
	}
	want := SessionSpans{Session: "s1", Seq: 6, Spans: []Span{
		{ID: "s1:model:1", Type: SpanModel, Start: at(0), End: at(1000), Status: SpanCompleted, Seq: 3},
		{ID: "s1:tool:a", Type: SpanTool, Start: at(2000), End: at(4000), Tool: "Bash", ToolKind: "exec", ToolID: "a", Status: SpanCompleted, Seq: 4},
		{ID: "s1:model:4", Type: SpanModel, Start: at(4000), End: at(4500), Status: SpanCompleted, Seq: 6},
	}}
	if got := f.since(0); !reflect.DeepEqual(got, want) {
		t.Fatalf("driven spans = %+v, want %+v", got, want)
	}
	// An imported event never opens or closes a live span.
	f = newSpanFold("s1")
	f.apply(Event{Seq: 1, At: at(0), Type: EventTool, Tool: &Tool{ID: "a", Name: "Bash", Kind: "exec", Status: toolStarted}})
	f.apply(Event{Seq: 2, At: at(1000), Start: at(500), Source: SourceTranscript, Type: EventTool,
		Tool: &Tool{ID: "a", Name: "Bash", Kind: "exec", Status: string(SpanCompleted)}})
	got := f.since(0)
	if len(got.Open) != 1 || got.Open[0].ID != "s1:tool:a" {
		t.Fatalf("live span changed: %+v", got)
	}
	// An imported started tool gives no span, and a duplicate imported event is ignored.
	f = newSpanFold("s1")
	f.apply(Event{Seq: 1, At: at(1000), Start: at(0), Source: SourceTranscript, Type: EventTool,
		Tool: &Tool{ID: "b", Name: "Bash", Kind: "exec", Status: toolStarted}})
	f.apply(Event{Seq: 2, At: at(1000), Start: at(0), Source: SourceTranscript, Type: EventUsage, Usage: &Usage{MessageID: "m"}})
	f.apply(Event{Seq: 3, At: at(1000), Start: at(0), Source: SourceTranscript, Type: EventUsage, Usage: &Usage{MessageID: "m"}})
	got = f.since(0)
	if got.Open != nil || len(got.Spans) != 1 || got.Spans[0].ID != "s1:model:m" || got.Spans[0].Seq != 2 {
		t.Fatalf("imported spans = %+v", got)
	}
}

func toolEvent(at time.Time, id, status string) Event {
	return Event{At: at, Type: EventTool, Tool: &Tool{ID: id, Name: "Bash", Kind: "exec", Input: "ls", Status: status}}
}

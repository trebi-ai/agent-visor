package agentvisor

import (
	"reflect"
	"testing"
	"time"
)

func TestSessionUsageFold(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		events []Event
		want   SessionUsage
	}{
		"results add up by model": {
			events: []Event{
				resultEvent(1, Usage{Input: 10, Output: 2, Model: "m1"}),
				resultEvent(2, Usage{Input: 30, Output: 4}, Usage{Input: 20, Output: 3, Model: "m1"}, Usage{Input: 10, Output: 1, Model: "m2"}),
			},
			want: SessionUsage{
				Session: "s1", Seq: 2, Total: Usage{Input: 40, Output: 6},
				Models: []Usage{{Input: 30, Output: 5, Model: "m1"}, {Input: 10, Output: 1, Model: "m2"}},
			},
		},
		"a result with no model goes under the session model": {
			events: []Event{resultEvent(3, Usage{Input: 5})},
			want:   SessionUsage{Session: "s1", Seq: 3, Total: Usage{Input: 5}, Models: []Usage{{Input: 5, Model: "sess"}}},
		},
		"the last count of each sub-agent call": {
			events: []Event{
				usageEvent(1, Usage{Input: 1, MessageID: "msg_A", ParentToolUseID: "toolu_T", Model: "m2"}),
				usageEvent(2, Usage{Input: 1, Output: 5, MessageID: "msg_A", ParentToolUseID: "toolu_T", Model: "m2"}),
				usageEvent(3, Usage{Input: 1, Output: 9, MessageID: "msg_A", ParentToolUseID: "toolu_T", Model: "m2"}),
				usageEvent(4, Usage{Input: 2, Output: 3, MessageID: "msg_B", ParentToolUseID: "toolu_T", Model: "m2"}),
			},
			want: SessionUsage{
				Session: "s1", Seq: 4,
				Tools:   []Usage{{Input: 3, Output: 12, Model: "m2", ParentToolUseID: "toolu_T"}},
				Pending: Usage{Input: 3, Output: 12, Model: "m2"},
			},
		},
		"a usage event with no message id changes nothing": {
			events: []Event{usageEvent(5, Usage{Input: 100, Output: 100})},
			want:   SessionUsage{Session: "s1", Seq: 5},
		},
		"a main-agent call is pending, not a tool": {
			events: []Event{usageEvent(6, Usage{Input: 7, MessageID: "msg_M"})},
			want:   SessionUsage{Session: "s1", Seq: 6, Pending: Usage{Input: 7}},
		},
		"a result clears pending": {
			events: []Event{
				usageEvent(1, Usage{Input: 7, MessageID: "msg_M"}),
				usageEvent(2, Usage{Input: 4, MessageID: "msg_S", ParentToolUseID: "toolu_T"}),
				resultEvent(3, Usage{Input: 11, Model: "m1"}),
			},
			want: SessionUsage{
				Session: "s1", Seq: 3, Total: Usage{Input: 11, Model: "m1"},
				Models: []Usage{{Input: 11, Model: "m1"}},
				Tools:  []Usage{{Input: 4, ParentToolUseID: "toolu_T"}},
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := foldUsage(tc.events, "sess"); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got  %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

func TestSessionUsageIncremental(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	v, err := New(ctx, Options{Home: t.TempDir(), Client: "test"})
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close(ctx)
	events := []Event{
		usageEvent(0, Usage{Input: 1, MessageID: "msg_A", ParentToolUseID: "toolu_T"}),
		{Type: EventAssistant, Text: "x"},
		resultEvent(0, Usage{Input: 5, Model: "m1"}),
		usageEvent(0, Usage{Input: 2, MessageID: "msg_A", ParentToolUseID: "toolu_T"}),
		usageEvent(0, Usage{Input: 3, MessageID: "msg_B"}),
		resultEvent(0, Usage{Input: 8}, Usage{Input: 6, Model: "m1"}, Usage{Input: 2, Model: "m2"}),
		usageEvent(0, Usage{Input: 4, MessageID: "msg_C"}),
	}
	var stored []Event
	read := func(id string) SessionUsage {
		var got SessionUsage
		if err := v.folds.read(ctx, id, "m0", v.events.head(), func(u *usageFold, _ *spanFold) { got = u.snapshot() }); err != nil {
			t.Fatal(err)
		}
		return got
	}
	for i, e := range events {
		e.Session = "s1"
		out, err := v.events.append(ctx, e)
		if err != nil {
			t.Fatal(err)
		}
		stored = append(stored, out)
		if _, err := v.events.append(ctx, Event{Session: "s2", Type: EventAssistant}); err != nil {
			t.Fatal(err)
		}
		if i == 2 {
			read("s1")
		}
	}
	want := newUsageFold("s1")
	for _, e := range stored {
		want.apply(e, "m0")
	}
	if got := read("s1"); !reflect.DeepEqual(got, want.snapshot()) {
		t.Fatalf("incremental %+v\nwant %+v", got, want.snapshot())
	}
	if got := read("s1"); !reflect.DeepEqual(got, want.snapshot()) {
		t.Fatalf("second read %+v", got)
	}
}

func TestImportedEventsLeaveLiveRules(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	// An event with no Source keeps the live rule, even with a Start.
	f := newUsageFold("s1")
	f.apply(Event{Seq: 1, At: start, Start: start, Type: EventUsage, Usage: &Usage{Input: 5, MessageID: "msg_d"}}, "sess")
	if got, want := f.snapshot(), (SessionUsage{Session: "s1", Seq: 1, Pending: Usage{Input: 5}}); !reflect.DeepEqual(got, want) {
		t.Fatalf("driven usage = %+v, want %+v", got, want)
	}
	// An imported usage counts once in Total and Models, not Pending.
	f = newUsageFold("s1")
	ev := Event{Seq: 1, At: start, Start: start, Source: SourceTranscript, Type: EventUsage, Usage: &Usage{Input: 7, Model: "m", MessageID: "msg_i"}}
	f.apply(ev, "sess")
	ev.Seq = 2
	f.apply(ev, "sess")
	want := SessionUsage{Session: "s1", Seq: 2, Total: Usage{Input: 7, Model: "m"}, Models: []Usage{{Input: 7, Model: "m"}}}
	if got := f.snapshot(); !reflect.DeepEqual(got, want) {
		t.Fatalf("imported usage = %+v, want %+v", got, want)
	}
}

func usageEvent(seq uint64, u Usage) Event { return Event{Seq: seq, Type: EventUsage, Usage: &u} }

func resultEvent(seq uint64, u Usage, models ...Usage) Event {
	return Event{Seq: seq, Type: EventResult, Result: &Result{Usage: u, Models: models}}
}

func foldUsage(events []Event, model string) SessionUsage {
	f := newUsageFold("s1")
	for _, e := range events {
		f.apply(e, model)
	}
	return f.snapshot()
}

package agentvisor

import (
	"context"
	"slices"
	"sort"
	"strconv"
	"time"
)

// SpanType is the type of a time span.
type SpanType string

// Span types.
const (
	SpanModel   SpanType = "model"
	SpanTool    SpanType = "tool"
	SpanRequest SpanType = "request"
)

// SpanStatus is how a span ended.
type SpanStatus string

// Span statuses. The tool statuses of agent-wire have the same values.
const (
	SpanCompleted SpanStatus = "completed"
	SpanFailed    SpanStatus = "failed"
	SpanCancelled SpanStatus = "cancelled"
)

// toolStarted is the agent-wire status of a tool start.
const toolStarted = "started"

// Span is one stretch of time of a session: a model stretch, a tool call, or
// an open permission or question. It has no input, output, or text.
type Span struct {
	// ID is <session>:<type>:<tool id | request id | seq of the start event>.
	ID    string    `json:"id"`
	Type  SpanType  `json:"type"`
	Start time.Time `json:"start"`
	// End is zero for an open span.
	End      time.Time `json:"end,omitzero"`
	Turn     int       `json:"turn,omitempty"`
	Tool     string    `json:"tool,omitempty"`
	ToolKind string    `json:"tool_kind,omitempty"`
	// ToolID is the Tool.ID of a tool span, or the Request.ToolUseID of a
	// request span.
	ToolID      string     `json:"tool_id,omitempty"`
	Status      SpanStatus `json:"status,omitempty"`
	RequestKind string     `json:"request_kind,omitempty"`
	// Seq is the event that closed the span. It is 0 for an open span.
	Seq uint64 `json:"seq,omitempty"`
}

// SessionSpans is the time spans of a session.
type SessionSpans struct {
	Session string `json:"session"`
	// Seq is the last event of the session that the fold includes. Give it
	// as SpanFilter.After to read only the spans that close later.
	Seq uint64 `json:"seq"`
	// Spans is the closed spans with Seq above SpanFilter.After, in the
	// order of Seq.
	Spans []Span `json:"spans,omitempty"`
	// Open is the spans with no end yet, in the order of Start.
	Open []Span `json:"open,omitempty"`
}

// SpanFilter selects the spans of a read.
type SpanFilter struct {
	// After drops the closed spans with Seq at or below it.
	After uint64
}

// spanFold folds the events of one session into its time spans.
type spanFold struct {
	session string
	seq     uint64
	closed  []Span
	open    []Span
	// model is the ID of the open model span, or empty.
	model string
	// said is the At of the last model message of the open model span.
	said time.Time
	// done is the IDs of the spans that the fold has already closed.
	done map[string]bool
}

func newSpanFold(session string) *spanFold {
	return &spanFold{session: session, done: map[string]bool{}}
}

func (f *spanFold) apply(e Event) {
	f.seq = max(f.seq, e.Seq)
	if e.Source == SourceTranscript {
		f.imported(e)
		return
	}
	switch e.Type {
	case EventUser:
		if e.Input {
			f.openModel(e)
		}
	case EventAssistant, EventThought:
		if f.model != "" {
			f.said = e.At
		}
	case EventTool:
		f.tool(e)
	case EventRequest:
		if r := e.Request; r != nil && f.find(f.id(SpanRequest, r.ID)) < 0 {
			f.open = append(f.open, Span{
				ID: f.id(SpanRequest, r.ID), Type: SpanRequest, Start: e.At, Turn: e.Turn,
				Tool: r.Tool, ToolID: r.ToolUseID, RequestKind: r.Kind,
			})
		}
	case EventRequestClosed:
		f.end(f.id(SpanRequest, e.RequestID), e, SpanCompleted)
	case EventResult:
		f.endModel(e)
	case EventExit:
		f.endAll(e)
	case EventSessionState:
		if e.State == StateExited {
			f.endAll(e)
		}
	}
}

// imported adds the closed span of an imported transcript event. These
// events never open or close a live span.
func (f *spanFold) imported(e Event) {
	if e.Start.IsZero() {
		return
	}
	switch e.Type {
	case EventTool:
		t := e.Tool
		if t == nil || t.ID == "" {
			return
		}
		status := SpanStatus(t.Status)
		if status != SpanCompleted && status != SpanFailed && status != SpanCancelled {
			return
		}
		id := f.id(SpanTool, t.ID)
		if f.done[id] {
			return
		}
		f.done[id] = true
		f.closed = append(f.closed, Span{
			ID: id, Type: SpanTool, Start: e.Start, End: e.At, Turn: e.Turn,
			Tool: t.Name, ToolKind: t.Kind, ToolID: t.ID, Status: status, Seq: e.Seq,
		})
	case EventUsage:
		if e.Usage == nil || e.Usage.MessageID == "" {
			return
		}
		id := f.id(SpanModel, e.Usage.MessageID)
		if f.done[id] {
			return
		}
		f.done[id] = true
		f.closed = append(f.closed, Span{
			ID: id, Type: SpanModel, Start: e.Start, End: e.At, Turn: e.Turn, Status: SpanCompleted, Seq: e.Seq,
		})
	}
}

// tool opens a tool span at a start and closes it at the end of the same
// tool call. A tool with no ID gives no span.
func (f *spanFold) tool(e Event) {
	t := e.Tool
	if t == nil || t.ID == "" {
		return
	}
	id := f.id(SpanTool, t.ID)
	switch status := SpanStatus(t.Status); status {
	case toolStarted:
		if f.find(id) >= 0 {
			return
		}
		f.endModel(e)
		f.open = append(f.open, Span{ID: id, Type: SpanTool, Start: e.At, Turn: e.Turn, Tool: t.Name, ToolKind: t.Kind, ToolID: t.ID})
	case SpanCompleted, SpanFailed, SpanCancelled:
		if !f.end(id, e, status) {
			return
		}
		if !slices.ContainsFunc(f.open, func(s Span) bool { return s.Type == SpanTool }) {
			f.openModel(e)
		}
	}
}

// openModel opens a model span at e, when none is open.
func (f *spanFold) openModel(e Event) {
	if f.model != "" {
		return
	}
	f.model, f.said = f.id(SpanModel, strconv.FormatUint(e.Seq, 10)), time.Time{}
	f.open = append(f.open, Span{ID: f.model, Type: SpanModel, Start: e.At, Turn: e.Turn})
}

// endModel closes the open model span at the last model message. With no
// model message, the span is dropped.
func (f *spanFold) endModel(e Event) {
	if f.model == "" {
		return
	}
	i := f.find(f.model)
	if i >= 0 {
		f.done[f.model] = true
	}
	f.model = ""
	if f.said.IsZero() {
		f.open = slices.Delete(f.open, i, i+1)
		return
	}
	s := f.open[i]
	s.End, s.Status, s.Seq = f.said, SpanCompleted, e.Seq
	f.open = slices.Delete(f.open, i, i+1)
	f.closed = append(f.closed, s)
}

// end closes the open span id at e. It reports false when no such span is
// open.
func (f *spanFold) end(id string, e Event, status SpanStatus) bool {
	i := f.find(id)
	if i < 0 {
		return false
	}
	s := f.open[i]
	s.End, s.Status, s.Seq = e.At, status, e.Seq
	if s.Turn == 0 {
		s.Turn = e.Turn
	}
	f.open = slices.Delete(f.open, i, i+1)
	f.closed = append(f.closed, s)
	f.done[id] = true
	if id == f.model {
		f.model = ""
	}
	return true
}

// endAll closes each open span at e as failed: the session ended.
func (f *spanFold) endAll(e Event) {
	for _, s := range f.open {
		s.End, s.Status, s.Seq = e.At, SpanFailed, e.Seq
		f.closed = append(f.closed, s)
		f.done[s.ID] = true
	}
	f.open, f.model = nil, ""
}

func (f *spanFold) find(id string) int {
	return slices.IndexFunc(f.open, func(s Span) bool { return s.ID == id })
}

func (f *spanFold) id(t SpanType, key string) string {
	return f.session + ":" + string(t) + ":" + key
}

// since gives a copy of the closed spans with Seq above after, and of the
// open spans. An empty list is nil, as it decodes from JSON.
func (f *spanFold) since(after uint64) SessionSpans {
	out := SessionSpans{Session: f.session, Seq: f.seq}
	if i := sort.Search(len(f.closed), func(i int) bool { return f.closed[i].Seq > after }); i < len(f.closed) {
		out.Spans = slices.Clone(f.closed[i:])
	}
	if len(f.open) > 0 {
		out.Open = slices.Clone(f.open)
	}
	return out
}

// SessionSpans gives the time spans of a session of any kind, folded from
// its event log.
func (v *Visor) SessionSpans(ctx context.Context, id string, sf SpanFilter) (SessionSpans, error) {
	var out SessionSpans
	err := v.readFolds(ctx, id, func(_ *usageFold, s *spanFold) { out = s.since(sf.After) })
	return out, err
}

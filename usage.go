package agentvisor

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sync"

	"github.com/trebi-ai/agent-visor/internal/store"
)

// SessionUsage is the token totals of a session.
type SessionUsage struct {
	Session string `json:"session"`
	// Seq is the last event of the session that the totals include.
	Seq uint64 `json:"seq"`
	// Total is the sum of the usage of all turns.
	Total Usage `json:"total"`
	// Models is Total for each model, sorted by model.
	Models []Usage `json:"models,omitempty"`
	// Tools is the usage of each sub-agent tool call, sorted by
	// ParentToolUseID. It is a part of Total, not in addition to it.
	Tools []Usage `json:"tools,omitempty"`
	// Pending is the usage since the last result, one count for each model
	// call. It goes into the next turn, not in addition to it.
	Pending Usage `json:"pending"`
}

// usageFold folds the events of one session into its totals.
type usageFold struct {
	out    SessionUsage
	models map[string]Usage
	// last is the last count of each model call. A result drops the calls
	// of the main agent; the calls of sub-agents stay for Tools.
	last map[string]Usage
	// pending is the last count of each model call since the last result.
	pending map[string]Usage
	// seen is the message IDs of the imported model calls that are in Total.
	seen map[string]bool
}

func newUsageFold(id string) *usageFold {
	return &usageFold{
		out:    SessionUsage{Session: id},
		models: map[string]Usage{}, last: map[string]Usage{}, pending: map[string]Usage{}, seen: map[string]bool{},
	}
}

// apply folds one event. model is the model of the session.
func (f *usageFold) apply(e Event, model string) {
	f.out.Seq = max(f.out.Seq, e.Seq)
	switch {
	case e.Type == EventUsage && e.Source == SourceTranscript:
		u := e.Usage
		if u == nil || u.MessageID == "" || f.seen[u.MessageID] {
			return
		}
		f.seen[u.MessageID] = true
		f.out.Total.add(*u)
		m := u.Model
		sum := f.models[m]
		sum.add(*u)
		sum.Model = m
		f.models[m] = sum
		f.last[u.MessageID] = *u
	case e.Type == EventResult && e.Result != nil:
		r := e.Result
		f.out.Total.add(r.Usage)
		models := r.Models
		if len(models) == 0 {
			models = []Usage{r.Usage}
		}
		for _, u := range models {
			m := cmp.Or(u.Model, model)
			sum := f.models[m]
			sum.add(u)
			sum.Model = m
			f.models[m] = sum
		}
		clear(f.pending)
		maps.DeleteFunc(f.last, func(_ string, u Usage) bool { return u.ParentToolUseID == "" })
	case e.Type == EventUsage && e.Usage != nil && e.Usage.MessageID != "":
		f.last[e.Usage.MessageID] = *e.Usage
		f.pending[e.Usage.MessageID] = *e.Usage
	}
}

// snapshot gives a copy of the totals.
func (f *usageFold) snapshot() SessionUsage {
	out := f.out
	out.Models = nil
	for _, m := range slices.Sorted(maps.Keys(f.models)) {
		out.Models = append(out.Models, f.models[m])
	}
	tools := map[string]Usage{}
	for _, id := range slices.Sorted(maps.Keys(f.last)) {
		u := f.last[id]
		if u.ParentToolUseID == "" {
			continue
		}
		sum := tools[u.ParentToolUseID]
		sum.add(u)
		tools[u.ParentToolUseID] = sum
	}
	out.Tools = nil
	for _, id := range slices.Sorted(maps.Keys(tools)) {
		u := tools[id]
		u.ParentToolUseID = id
		out.Tools = append(out.Tools, u)
	}
	out.Pending = Usage{}
	for _, id := range slices.Sorted(maps.Keys(f.pending)) {
		out.Pending.add(f.pending[id])
	}
	return out
}

// foldBook keeps the folds of each session that a client read. One read of
// the log feeds the usage and the spans.
type foldBook struct {
	st    *store.Store
	mu    sync.Mutex
	folds map[string]*sessionFolds
}

// sessionFolds is the folds of one session.
type sessionFolds struct {
	// after is the log head of the last read.
	after uint64
	usage *usageFold
	spans *spanFold
}

func newFoldBook(st *store.Store) *foldBook {
	return &foldBook{st: st, folds: map[string]*sessionFolds{}}
}

// read folds the events of session id after the last read, up to head, and
// then calls use under the lock.
func (b *foldBook) read(ctx context.Context, id, model string, head uint64, use func(u *usageFold, s *spanFold)) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	f, ok := b.folds[id]
	if !ok {
		f = &sessionFolds{usage: newUsageFold(id), spans: newSpanFold(id)}
		b.folds[id] = f
	}
	for f.after < head {
		rows, err := b.st.Events(ctx, f.after, head, []string{id}, replayPage)
		if err != nil {
			return fmt.Errorf("fold the events of session %s: %w", id, err)
		}
		if len(rows) == 0 {
			f.after = head
			break
		}
		for _, r := range rows {
			var e Event
			if err := json.Unmarshal(r.Data, &e); err != nil {
				return fmt.Errorf("fold the events of session %s: decode event %d: %w", id, r.Seq, err)
			}
			f.usage.apply(e, model)
			f.spans.apply(e)
			f.after = r.Seq
		}
	}
	use(f.usage, f.spans)
	return nil
}

func (b *foldBook) forget(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.folds, id)
}

// readFolds folds the log of session id up to the head, and then calls use.
func (v *Visor) readFolds(ctx context.Context, id string, use func(u *usageFold, s *spanFold)) error {
	if v.isClosed() {
		return ErrClosed
	}
	v.mu.Lock()
	rec, ok := v.sessions[id]
	var model string
	var observed bool
	if ok {
		model = rec.s.Model
		observed = rec.s.Kind == KindObserved
	}
	v.mu.Unlock()
	if !ok {
		return fmt.Errorf("%w: session %s", ErrNotFound, id)
	}
	if observed {
		if err := v.importTranscript(ctx, rec, false); err != nil {
			v.log.Debug("import transcript", "session_id", id, "err", err)
		}
	}
	return v.folds.read(ctx, id, model, v.events.head(), use)
}

// SessionUsage gives the token totals of a session of any kind. A session
// with no usage gives zero totals.
func (v *Visor) SessionUsage(ctx context.Context, id string) (SessionUsage, error) {
	var out SessionUsage
	err := v.readFolds(ctx, id, func(u *usageFold, _ *spanFold) { out = u.snapshot() })
	return out, err
}

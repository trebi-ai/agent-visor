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
	out SessionUsage
	// after is the log head of the last read.
	after  uint64
	models map[string]Usage
	// last is the last count of each model call. A result drops the calls
	// of the main agent; the calls of sub-agents stay for Tools.
	last map[string]Usage
	// pending is the last count of each model call since the last result.
	pending map[string]Usage
}

func newUsageFold(id string) *usageFold {
	return &usageFold{
		out:    SessionUsage{Session: id},
		models: map[string]Usage{}, last: map[string]Usage{}, pending: map[string]Usage{},
	}
}

// apply folds one event. model is the model of the session.
func (f *usageFold) apply(e Event, model string) {
	f.out.Seq = max(f.out.Seq, e.Seq)
	switch {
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

// usageBook keeps a fold for each session that a client read.
type usageBook struct {
	st    *store.Store
	mu    sync.Mutex
	folds map[string]*usageFold
}

func newUsageBook(st *store.Store) *usageBook {
	return &usageBook{st: st, folds: map[string]*usageFold{}}
}

// read folds the events of session id after the last read, up to head.
func (b *usageBook) read(ctx context.Context, id, model string, head uint64) (SessionUsage, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	f, ok := b.folds[id]
	if !ok {
		f = newUsageFold(id)
		b.folds[id] = f
	}
	for f.after < head {
		rows, err := b.st.Events(ctx, f.after, head, []string{id}, replayPage)
		if err != nil {
			return SessionUsage{}, fmt.Errorf("read usage of session %s: %w", id, err)
		}
		if len(rows) == 0 {
			f.after = head
			break
		}
		for _, r := range rows {
			var e Event
			if err := json.Unmarshal(r.Data, &e); err != nil {
				return SessionUsage{}, fmt.Errorf("read usage of session %s: decode event %d: %w", id, r.Seq, err)
			}
			f.apply(e, model)
			f.after = r.Seq
		}
	}
	return f.snapshot(), nil
}

func (b *usageBook) forget(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.folds, id)
}

// SessionUsage gives the token totals of a session of any kind. A session
// with no usage gives zero totals.
func (v *Visor) SessionUsage(ctx context.Context, id string) (SessionUsage, error) {
	if v.isClosed() {
		return SessionUsage{}, ErrClosed
	}
	v.mu.Lock()
	rec, ok := v.sessions[id]
	var model string
	if ok {
		model = rec.s.Model
	}
	v.mu.Unlock()
	if !ok {
		return SessionUsage{}, fmt.Errorf("%w: session %s", ErrNotFound, id)
	}
	return v.usage.read(ctx, id, model, v.events.head())
}

package agentvisor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	agentwire "github.com/trebi-ai/agent-wire"

	"github.com/trebi-ai/agent-visor/internal/store"
)

// transcriptState is the place of the visor in each transcript file of a
// session.
type transcriptState struct {
	Files map[string]transcriptFile `json:"files"`
}

// transcriptFile is the state of one transcript file.
type transcriptFile struct {
	Harness    string                     `json:"harness"`
	Session    string                     `json:"session"`
	Parent     string                     `json:"parent,omitempty"`
	ParentTool string                     `json:"parentTool,omitempty"`
	Cursor     agentwire.TranscriptCursor `json:"cursor"`
}

// recordTranscriptPath keeps the transcript path of a hook call in the state.
func (v *Visor) recordTranscriptPath(ctx context.Context, rec *record, path string) {
	if path == "" {
		return
	}
	v.mu.Lock()
	s := rec.s
	v.mu.Unlock()
	if s.Kind != KindObserved || s.VendorID == "" {
		return
	}
	rec.importMu.Lock()
	defer rec.importMu.Unlock()
	state, err := v.loadTranscriptState(ctx, s.ID)
	if err != nil {
		v.log.Debug("load transcript state", "session_id", s.ID, "err", err)
		return
	}
	if f, ok := state.Files[path]; ok && f.Harness == s.Harness && f.Session == s.VendorID && f.Parent == "" && f.ParentTool == "" {
		return
	}
	f := transcriptFile{Harness: s.Harness, Session: s.VendorID, Cursor: state.Files[path].Cursor}
	for p, old := range state.Files {
		if old.Parent == "" && old.ParentTool == "" && old.Harness == f.Harness && old.Session == f.Session {
			delete(state.Files, p)
		}
	}
	state.Files[path] = f
	if err := v.saveTranscriptState(ctx, s.ID, state); err != nil {
		v.log.Debug("save transcript state", "session_id", s.ID, "err", err)
	}
}

// importTranscript appends the model and tool calls of the vendor transcript
// of an observed session to its event log.
func (v *Visor) importTranscript(ctx context.Context, rec *record, final bool) error {
	v.mu.Lock()
	s := rec.s
	v.mu.Unlock()
	if s.Kind != KindObserved || s.VendorID == "" || s.Harness == "" {
		return nil
	}
	rec.importMu.Lock()
	defer rec.importMu.Unlock()
	state, err := v.loadTranscriptState(ctx, s.ID)
	if err != nil {
		return err
	}
	main, ok, err := v.mainTranscript(s, state)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	changed := false
	for p, old := range state.Files {
		if p != main.Path && old.Parent == "" && old.ParentTool == "" && old.Harness == s.Harness && old.Session == s.VendorID {
			delete(state.Files, p)
			changed = true
		}
	}
	f, exists := state.Files[main.Path]
	if !exists || f.Parent != "" || f.ParentTool != "" || f.Harness != s.Harness || f.Session != s.VendorID {
		f = transcriptFile{Harness: s.Harness, Session: s.VendorID, Cursor: f.Cursor}
		state.Files[main.Path] = f
		changed = true
	}
	queue := []string{main.Path}
	var subs []string
	for p, sf := range state.Files {
		if p == main.Path || (sf.Parent == "" && sf.ParentTool == "") {
			continue
		}
		subs = append(subs, p)
	}
	slices.Sort(subs)
	queued := map[string]bool{main.Path: true}
	for _, p := range subs {
		queue = append(queue, p)
		queued[p] = true
	}
	for i := 0; i < len(queue); i++ {
		path := queue[i]
		f := state.Files[path]
		tr, err := agentwire.TranscriptAt(agentwire.Harness(f.Harness), path)
		if err != nil {
			if errors.Is(err, agentwire.ErrNoTranscript) || errors.Is(err, agentwire.ErrUnsupported) {
				continue
			}
			return fmt.Errorf("find transcript %s: %w", path, err)
		}
		read, err := agentwire.ReadTranscript(ctx, tr, f.Cursor, agentwire.TranscriptOptions{Final: final})
		if err != nil {
			if changed {
				if serr := v.saveTranscriptState(ctx, s.ID, state); serr != nil {
					return serr
				}
			}
			if errors.Is(err, agentwire.ErrNoTranscript) || errors.Is(err, agentwire.ErrUnsupported) {
				continue
			}
			return fmt.Errorf("read transcript %s: %w", path, err)
		}
		if !sameTranscriptCursor(f.Cursor, read.Cursor) {
			f.Cursor = read.Cursor
			state.Files[path] = f
			changed = true
		}
		sub := f.Parent != "" || f.ParentTool != ""
		for _, te := range read.Events {
			if te.Type == agentwire.EventTool && !sub && te.Tool != nil && te.SubAgent && len(te.SubSessions) > 0 {
				for _, id := range te.SubSessions {
					if id == "" || hasSubTranscript(state, id) {
						continue
					}
					str, err := v.findTranscript(s.Harness, id)
					if err != nil {
						if errors.Is(err, agentwire.ErrNoTranscript) || errors.Is(err, agentwire.ErrUnsupported) {
							continue
						}
						return fmt.Errorf("find transcript of %s: %w", id, err)
					}
					existing := state.Files[str.Path]
					state.Files[str.Path] = transcriptFile{
						Harness: s.Harness, Session: id, Parent: s.VendorID, ParentTool: te.Tool.ID, Cursor: existing.Cursor,
					}
					if !queued[str.Path] {
						queue = append(queue, str.Path)
						queued[str.Path] = true
					}
					changed = true
				}
			}
			ev, ok := transcriptEvent(te, f)
			if !ok {
				continue
			}
			if err := v.appendImported(ctx, rec, ev); err != nil {
				return err
			}
		}
		if changed {
			if err := v.saveTranscriptState(ctx, s.ID, state); err != nil {
				return err
			}
			changed = false
		}
	}
	if changed {
		return v.saveTranscriptState(ctx, s.ID, state)
	}
	return nil
}

func (v *Visor) loadTranscriptState(ctx context.Context, id string) (transcriptState, error) {
	data, err := v.st.Get(ctx, store.KindTranscript, id)
	if errors.Is(err, store.ErrNotFound) {
		return transcriptState{Files: map[string]transcriptFile{}}, nil
	}
	if err != nil {
		return transcriptState{}, err
	}
	var state transcriptState
	if err := json.Unmarshal(data, &state); err != nil {
		return transcriptState{}, fmt.Errorf("decode transcript state %s: %w", id, err)
	}
	if state.Files == nil {
		state.Files = map[string]transcriptFile{}
	}
	return state, nil
}

func (v *Visor) saveTranscriptState(ctx context.Context, id string, state transcriptState) error {
	data, err := json.Marshal(state)
	if err != nil {
		return fmt.Errorf("encode transcript state %s: %w", id, err)
	}
	return v.st.Put(context.WithoutCancel(ctx), store.KindTranscript, id, data)
}

// mainTranscript finds the main transcript file: the last hook path, else the
// stored session file of the vendor id.
func (v *Visor) mainTranscript(s Session, state transcriptState) (agentwire.Transcript, bool, error) {
	var paths []string
	for path, f := range state.Files {
		if f.Parent == "" && f.ParentTool == "" && f.Harness == s.Harness && f.Session == s.VendorID {
			paths = append(paths, path)
		}
	}
	slices.Sort(paths)
	for _, path := range paths {
		tr, err := agentwire.TranscriptAt(agentwire.Harness(s.Harness), path)
		if err == nil {
			return tr, true, nil
		}
		if errors.Is(err, agentwire.ErrNoTranscript) {
			continue
		}
		if errors.Is(err, agentwire.ErrUnsupported) {
			return agentwire.Transcript{}, false, nil
		}
		return agentwire.Transcript{}, false, err
	}
	tr, err := v.findTranscript(s.Harness, s.VendorID)
	if errors.Is(err, agentwire.ErrNoTranscript) || errors.Is(err, agentwire.ErrUnsupported) {
		return agentwire.Transcript{}, false, nil
	}
	if err != nil {
		return agentwire.Transcript{}, false, err
	}
	return tr, true, nil
}

// findTranscript finds the stored session file of vendor id in a vendor home
// of the harness.
func (v *Visor) findTranscript(harness, id string) (agentwire.Transcript, error) {
	homes, err := v.hookHomes(harness, HookSpec{})
	if err != nil {
		return agentwire.Transcript{}, err
	}
	for _, home := range homes {
		tr, err := agentwire.FindTranscript(agentwire.Harness(harness), home.dir, id)
		if err == nil {
			return tr, nil
		}
		if errors.Is(err, agentwire.ErrNoTranscript) || errors.Is(err, agentwire.ErrUnsupported) {
			continue
		}
		return agentwire.Transcript{}, err
	}
	return agentwire.Transcript{}, agentwire.ErrNoTranscript
}

func hasSubTranscript(state transcriptState, id string) bool {
	for _, f := range state.Files {
		if f.Session == id && (f.Parent != "" || f.ParentTool != "") {
			return true
		}
	}
	return false
}

func sameTranscriptCursor(a, b agentwire.TranscriptCursor) bool {
	return a.Offset == b.Offset && a.Row == b.Row && bytes.Equal(a.State, b.State)
}

// transcriptEvent converts one transcript event to a visor event. User,
// assistant, and result events come from the hooks, not the transcript.
func transcriptEvent(te agentwire.TranscriptEvent, f transcriptFile) (Event, bool) {
	switch te.Type {
	case agentwire.EventUsage:
		if te.Usage == nil {
			return Event{}, false
		}
		u := usageOf(*te.Usage)
		if f.ParentTool != "" {
			u.ParentToolUseID = f.ParentTool
		}
		ev := Event{Type: EventUsage, At: te.At, Turn: te.Turn, Usage: &u, Source: SourceTranscript}
		if !te.Aside {
			ev.Start = te.Start
		}
		return ev, true
	case agentwire.EventTool:
		if f.Parent != "" || f.ParentTool != "" || te.Tool == nil {
			return Event{}, false
		}
		t := &Tool{
			ID: te.Tool.ID, Name: te.Tool.Name, Kind: string(te.Tool.Kind), Status: te.Tool.Status,
			Paths: slices.Clone(te.Tool.Paths), ExitCode: te.Tool.ExitCode,
		}
		return Event{Type: EventTool, At: te.At, Start: te.Start, Turn: te.Turn, Tool: t, Source: SourceTranscript}, true
	}
	return Event{}, false
}

func (v *Visor) appendImported(ctx context.Context, rec *record, e Event) error {
	v.mu.Lock()
	e.Session = rec.s.ID
	v.mu.Unlock()
	out, err := v.events.append(ctx, e)
	if err != nil {
		return fmt.Errorf("append imported event: %w", err)
	}
	v.mu.Lock()
	rec.s.Seq = out.Seq
	v.mu.Unlock()
	return nil
}

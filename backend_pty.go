package agentvisor

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/hinshun/vt10x"

	agentwire "github.com/trebi-ai/agent-wire"

	"github.com/trebi-ai/agent-visor/holder"
)

// TerminalCommand builds the command line of a vendor terminal program for
// an agent session in a PTY. l.Resume asks for the command that continues
// the vendor session l.Session.VendorID.
type TerminalCommand func(l Launch) ([]string, error)

// ptyBackend hosts sessions in a PTY. A holder process owns each PTY, so the
// session lives through a visor restart.
type ptyBackend struct {
	home    string
	hs      *holders
	termCmd TerminalCommand
	log     *slog.Logger

	handles handleSet[*ptyHandle]
}

// ptyHandle is the connection of the visor to one holder. It keeps a copy
// of the screen buffer for the attachments.
type ptyHandle struct {
	b      *ptyBackend
	id     string
	vendor string
	events chan Event
	holderConn

	pid   int
	size  holder.Size
	ring  holder.Ring
	subs  map[*AttachStream]struct{}
	lease *AttachStream
	ended bool
	// vt renders the output for Screen. It is lazy: pending is the output
	// that it did not read, and stale means that it must read the ring
	// again. answers holds its replies to terminal queries; they go to the
	// PTY while no client holds the lease.
	vt      vt10x.Terminal
	pending []byte
	stale   bool
	answers []byte
	fresh   bool
	// paste is true while the program asks for bracketed paste.
	paste bool
}

var (
	_ Backend      = (*ptyBackend)(nil)
	_ Handle       = (*ptyHandle)(nil)
	_ TextTerminal = (*ptyHandle)(nil)

	// dsrQuery is a status query that the emulator answers.
	dsrQuery = regexp.MustCompile(`\x1b\[[0-9;?]*n`)
)

const (
	holderDialTimeout = 10 * time.Second
	holderRedial      = 2 * time.Second
	holderPoll        = 20 * time.Millisecond
	defaultTerm       = "xterm-256color"
	// defaultCols and defaultRows are the size of a holder that gave none.
	defaultCols = 80
	defaultRows = 24
	// pasteAbove is the body length above which Send pastes and does not type.
	pasteAbove = 4096
)

func newPTYBackend(home string, holderCmd []string, termCmd TerminalCommand, log *slog.Logger) *ptyBackend {
	return &ptyBackend{home: home, hs: newHolders(home, "holders", holderCmd), termCmd: termCmd, log: log}
}

func (b *ptyBackend) Kind() Kind { return KindPTY }

func (b *ptyBackend) Caps(string) Caps { return Caps{Terminal: true, Survives: true} }

// Start spawns a holder for the session and connects to it. A first prompt
// goes to the terminal as typed input.
func (b *ptyBackend) Start(ctx context.Context, l Launch) (Handle, error) {
	env := childEnv(l.Env)
	argv, err := b.command(l, env)
	if err != nil {
		return nil, err
	}
	id := l.Session.ID
	cfg := holder.Config{
		ID: id, Socket: b.hs.socket(id), Command: argv, Dir: l.Dir, Env: env,
		Cols: l.Spec.Cols, Rows: l.Spec.Rows,
		Log: b.logPath(id), ExitFile: b.hs.exitFile(id),
	}
	exited, err := b.hs.spawn(ctx, cfg, nil)
	if err != nil {
		return nil, err
	}
	c, err := b.hs.dial(ctx, id, exited, holderDialTimeout)
	if err != nil {
		return nil, err
	}
	h := b.track(id, l.Session.VendorID, c, true)
	if l.Prompt != nil {
		if _, err := h.Send(ctx, *l.Prompt); err != nil {
			_ = h.Close(context.WithoutCancel(ctx)) // the send error is the one to report
			return nil, err
		}
	}
	return h, nil
}

// Recover connects to each live holder. A holder that ended while no visor
// ran left an exit file; its handle reports the exit and ends.
func (b *ptyBackend) Recover(ctx context.Context) ([]Handle, error) {
	socks, exits, err := b.hs.scan()
	if err != nil {
		return nil, err
	}
	var out []Handle
	for _, id := range socks {
		dctx, cancel := context.WithTimeout(ctx, holderRedial)
		c, err := holder.Dial(dctx, b.hs.socket(id), holder.Cursor{})
		cancel()
		if err != nil {
			b.log.Warn("recover a holder", "session_id", id, "err", err)
			if !errors.Is(err, holder.ErrProtocol) {
				_ = os.Remove(b.hs.socket(id)) // a stale socket of a dead holder
			}
			continue
		}
		out = append(out, b.track(id, "", c, false))
	}
	for _, id := range exits {
		out = append(out, b.track(id, "", nil, false))
	}
	return out, nil
}

// Close detaches from each holder. The holders and their processes keep
// running.
func (b *ptyBackend) Close(context.Context) error {
	b.handles.detachAll()
	return nil
}

// command gives the command line of the session.
func (b *ptyBackend) command(l Launch, env []string) ([]string, error) {
	switch l.Spec.Role {
	case RoleShell:
		if len(l.Spec.Command) > 0 {
			return l.Spec.Command, nil
		}
		return []string{cmp.Or(envValue(env, "SHELL"), "/bin/sh"), "-l"}, nil
	case RoleScript:
		if len(l.Spec.Command) == 0 {
			return nil, fmt.Errorf("%w: a script session needs a command", ErrInvalid)
		}
		return l.Spec.Command, nil
	}
	if b.termCmd != nil {
		return b.termCmd(l)
	}
	if l.Resume {
		return nil, fmt.Errorf("%w: no terminal resume command for harness %s", ErrUnsupported, l.Spec.Harness)
	}
	if len(l.Spec.Command) > 0 {
		return l.Spec.Command, nil
	}
	kind := cmp.Or(l.Kind, l.Spec.Harness)
	argv := []string{cmp.Or(l.Binary, kind)}
	argv = append(argv, agentwire.ModelArgs(agentwire.Harness(kind), l.Spec.Model, l.Spec.Effort)...)
	return append(argv, l.Spec.ExtraArgs...), nil
}

// track starts the pump of a holder. A nil client is a holder that ended
// while no visor ran. A new session answers the terminal queries in its
// first snapshot; a recovered one does not, because they are old.
func (b *ptyBackend) track(id, vendor string, c *holder.Client, fresh bool) *ptyHandle {
	h := &ptyHandle{
		b: b, id: id, vendor: vendor, holderConn: newHolderConn(c), fresh: fresh, events: make(chan Event, 8),
		subs: map[*AttachStream]struct{}{},
	}
	if c != nil {
		hello := c.Hello()
		h.pid, h.size = hello.ChildPID, holder.Size{Cols: hello.Cols, Rows: hello.Rows}
	}
	h.vt = h.newVT()
	h.stale = true
	b.handles.add(h)
	go h.pump()
	return h
}

func (b *ptyBackend) logPath(id string) string {
	return filepath.Join(b.home, "sessions", id, "pty.log")
}

// dropLog removes the output log of a session. A missing log is not an error.
func (b *ptyBackend) dropLog(id string) error {
	if err := os.Remove(b.logPath(id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("drop the output of %s: %w", id, err)
	}
	return nil
}

// logTail gives the end of the output log of a session, one ring long.
func (b *ptyBackend) logTail(id string) ([]byte, error) {
	f, err := os.Open(b.logPath(id))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	off := max(0, st.Size()-holder.DefaultRing)
	buf := make([]byte, st.Size()-off)
	if _, err := f.ReadAt(buf, off); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return buf, nil
}

func (h *ptyHandle) Session() string { return h.id }

func (h *ptyHandle) VendorID() string { return h.vendor }

func (h *ptyHandle) PID() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.pid
}

// Send types the text, or pastes it when it is long or has a line break, and
// then presses return as a write of its own. A TUI can take text and a return
// in one write as a paste, and then the return does not submit.
func (h *ptyHandle) Send(_ context.Context, in Input) (Delivery, error) {
	if body := strings.TrimRight(in.Text, "\r\n"); body != "" {
		data := []byte(body)
		if len(body) > pasteAbove || strings.ContainsAny(body, "\r\n") {
			data = h.pasteData(body)
		}
		if err := h.write(data); err != nil {
			return "", err
		}
	}
	if err := h.write([]byte("\r")); err != nil {
		return "", err
	}
	return DeliveryPrompted, nil
}

func (h *ptyHandle) Interrupt(context.Context) error { return h.write([]byte{0x03}) }

func (h *ptyHandle) Answer(context.Context, string, Answer) error {
	return fmt.Errorf("%w: a terminal session takes answers as input", ErrUnsupported)
}

// Close ends the process and waits for the holder to report the exit.
func (h *ptyHandle) Close(ctx context.Context) error {
	if c := h.client(); c != nil {
		if err := c.Kill(); err != nil {
			h.b.log.Debug("kill the holder process", "session_id", h.id, "err", err)
		}
	}
	select {
	case <-h.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (h *ptyHandle) Events() <-chan Event { return h.events }

// Screen, Keys, Paste, and Output make the handle a TextTerminal.
func (h *ptyHandle) Screen(context.Context) (Screen, error) { return h.screen(), nil }

func (h *ptyHandle) Keys(_ context.Context, data []byte) error { return h.write(data) }

func (h *ptyHandle) Paste(_ context.Context, text string) error { return h.write(h.pasteData(text)) }

func (h *ptyHandle) Output(context.Context) (string, error) { return plainText(h.tail()), nil }

// pump reads the holder until the process ends or the visor detaches.
func (h *ptyHandle) pump() {
	defer h.b.handles.remove(h)
	defer close(h.done)
	defer close(h.events)
	c := h.client()
	for c != nil {
		m, err := c.Read()
		if err != nil {
			c = h.redial()
			continue
		}
		switch m.Type {
		case holder.MsgSnapshot:
			h.snapshot(m.Data)
		case holder.MsgOutput:
			h.output(m.Data)
		case holder.MsgResized:
			h.resized(m.Size)
		case holder.MsgExit:
			h.finish(&m.Exit.Code)
			return
		}
	}
	if h.isDetached() {
		h.endAll(EndClosed)
		return
	}
	// The holder ended while the visor was away, so the log has the last output.
	if tail, err := h.b.logTail(h.id); err == nil {
		h.snapshot(tail)
	}
	var code *int
	if e, ok := h.b.hs.readExit(h.id); ok {
		code = &e.Code
	}
	h.finish(code)
}

// redial connects again after a lost connection, for example when the
// holder dropped a slow visor. nil means that the holder is gone.
func (h *ptyHandle) redial() *holder.Client {
	h.mu.Lock()
	old := h.c
	h.c = nil
	h.mu.Unlock()
	_ = old.Close() // the connection failed already
	deadline := time.Now().Add(holderRedial)
	for !h.isDetached() && time.Now().Before(deadline) {
		if _, err := os.Stat(h.b.hs.socket(h.id)); err != nil {
			return nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), holderRedial)
		c, err := holder.Dial(ctx, h.b.hs.socket(h.id), holder.Cursor{})
		cancel()
		if err == nil {
			h.mu.Lock()
			if h.detached {
				h.mu.Unlock()
				_ = c.Close() // the visor detaches
				return nil
			}
			h.c = c
			h.mu.Unlock()
			return c
		}
		time.Sleep(holderPoll)
	}
	return nil
}

// finish reports the exit and ends the attachments.
func (h *ptyHandle) finish(code *int) {
	select {
	case h.events <- Event{Type: EventExit, ExitCode: code}:
	case <-h.stop:
	}
	if err := h.b.hs.remove(h.id); err != nil {
		h.b.log.Warn("remove the exit file", "session_id", h.id, "err", err)
	}
	h.mu.Lock()
	if h.c != nil {
		_ = h.c.Close() // the holder ends
		h.c = nil
	}
	h.mu.Unlock()
	h.endAll(EndExited)
}

func (h *ptyHandle) write(p []byte) error {
	c := h.client()
	if c == nil {
		return fmt.Errorf("%w: session %s has no terminal", ErrState, h.id)
	}
	if err := c.Input(p); err != nil {
		return fmt.Errorf("write to %s: %w", h.id, err)
	}
	return nil
}

// join adds an attachment: the attached frame, the snapshot, and the lease.
func (h *ptyHandle) join(a *AttachStream, o AttachOptions, title string) error {
	h.mu.Lock()
	if h.ended {
		h.mu.Unlock()
		return fmt.Errorf("%w: session %s ended", ErrState, h.id)
	}
	h.subs[a] = struct{}{}
	a.queue = []Frame{
		{Type: FrameAttached, View: ViewTerminal, Source: KindPTY, Cols: h.size.Cols, Rows: h.size.Rows, Writable: true, Resizable: true, Title: title},
		{Op: OpSnapshot, Data: bytes.Clone(h.ring.Bytes())},
	}
	take := h.lease == nil && o.Cols > 0 && o.Rows > 0
	if !take {
		a.queue = append(a.queue, Frame{Type: FrameLease, Holder: h.holderFor(a)})
	}
	h.mu.Unlock()
	if take {
		return h.take(a, o.Cols, o.Rows)
	}
	return nil
}

// leave removes an attachment and frees its lease.
func (h *ptyHandle) leave(a *AttachStream) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.subs, a)
	if h.lease == a {
		h.lease = nil
		h.notifyLease()
	}
}

// take gives the size lease to a and resizes the PTY.
func (h *ptyHandle) take(a *AttachStream, cols, rows int) error {
	h.mu.Lock()
	if h.lease != a {
		h.lease = a
		h.notifyLease()
	}
	c := h.c
	h.mu.Unlock()
	if c == nil {
		return fmt.Errorf("%w: session %s has no terminal", ErrState, h.id)
	}
	return c.Resize(cols, rows)
}

func (h *ptyHandle) release(a *AttachStream) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.lease == a {
		h.lease = nil
		h.notifyLease()
	}
}

// notifyLease tells each attachment who holds the lease. The caller holds
// h.mu.
func (h *ptyHandle) notifyLease() {
	for a := range h.subs {
		a.push(Frame{Type: FrameLease, Holder: h.holderFor(a)})
	}
}

func (h *ptyHandle) holderFor(a *AttachStream) LeaseHolder {
	switch h.lease {
	case nil:
		return LeaseNone
	case a:
		return LeaseYou
	}
	return LeaseOther
}

// resnapshot gives a stale attachment the screen buffer.
func (h *ptyHandle) resnapshot(a *AttachStream) {
	h.mu.Lock()
	defer h.mu.Unlock()
	a.resync(bytes.Clone(h.ring.Bytes()))
}

// snapshot replaces the screen buffer after a connect. Each attachment gets
// the new buffer.
func (h *ptyHandle) snapshot(p []byte) {
	h.mu.Lock()
	h.ring.Reset(p)
	h.pending, h.stale = nil, true
	h.paste = pasteMode(p, false)
	if h.fresh {
		h.pending = bytes.Clone(p)
		h.render(true)
	}
	for a := range h.subs {
		a.markStale()
	}
	h.mu.Unlock()
	h.answer(h.fresh)
	h.fresh = false
}

func (h *ptyHandle) output(p []byte) {
	h.mu.Lock()
	h.ring.Write(p)
	if len(h.pending)+len(p) > holder.DefaultRing {
		h.pending, h.stale = nil, true
	}
	h.pending = append(h.pending, p...)
	h.paste = pasteMode(h.ring.Bytes()[max(0, h.ring.Len()-len(p)-8):], h.paste)
	if dsrQuery.Match(h.pending[max(0, len(h.pending)-len(p)-16):]) {
		h.render(true)
	}
	for a := range h.subs {
		a.output(p)
	}
	h.mu.Unlock()
	h.answer(true)
}

// answer sends the replies of the emulator to the PTY when send is true and
// no client holds the lease. Else the attached terminal answers.
func (h *ptyHandle) answer(send bool) {
	h.mu.Lock()
	answers, c := h.answers, h.c
	h.answers = nil
	send = send && h.lease == nil && c != nil && len(answers) > 0
	h.mu.Unlock()
	if !send {
		return
	}
	if err := c.Input(answers); err != nil {
		h.b.log.Debug("answer a terminal query", "session_id", h.id, "err", err)
	}
}

// tail gives a copy of the output ring.
func (h *ptyHandle) tail() []byte {
	h.mu.Lock()
	defer h.mu.Unlock()
	return bytes.Clone(h.ring.Bytes())
}

// render brings the emulator up to date. The caller holds h.mu. With keep
// false, or for the output before pending, the replies are dropped, because
// the program asked them before.
func (h *ptyHandle) render(keep bool) {
	if h.stale {
		h.vt = h.newVT()
		b := h.ring.Bytes()
		old := b[:max(0, len(b)-len(h.pending))]
		_, _ = h.vt.Write(old) // the emulator never fails a write
		h.answers, h.stale = nil, false
	}
	_, _ = h.vt.Write(h.pending) // the emulator never fails a write
	h.pending = nil
	if !keep {
		h.answers = nil
	}
}

// newVT gives an emulator of the PTY size. The caller holds h.mu, or owns h.
func (h *ptyHandle) newVT() vt10x.Terminal {
	return vt10x.New(vt10x.WithSize(cmp.Or(h.size.Cols, defaultCols), cmp.Or(h.size.Rows, defaultRows)), vt10x.WithWriter(answerWriter{h}))
}

// screen renders the terminal as text, with no trailing spaces on a line.
func (h *ptyHandle) screen() Screen {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.render(false)
	h.vt.Lock()
	defer h.vt.Unlock()
	cols, rows := h.vt.Size()
	out := Screen{Cols: cols, Rows: rows, Lines: make([]string, rows)}
	line := make([]rune, cols)
	for y := range rows {
		for x := range cols {
			line[x] = h.vt.Cell(x, y).Char
		}
		out.Lines[y] = strings.TrimRight(string(line), " \x00")
	}
	cur := h.vt.Cursor()
	out.CursorRow, out.CursorCol = cur.Y, cur.X
	return out
}

func (h *ptyHandle) resized(s holder.Size) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.size = s
	h.render(false)
	h.vt.Resize(cmp.Or(s.Cols, defaultCols), cmp.Or(s.Rows, defaultRows))
	for a := range h.subs {
		a.push(Frame{Type: FrameResized, Cols: s.Cols, Rows: s.Rows})
	}
}

func (h *ptyHandle) endAll(reason EndReason) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ended = true
	for a := range h.subs {
		a.end(reason)
	}
}

// plainText removes the escape sequences and the control characters of
// terminal output. A carriage return starts a new line, and a cursor move to
// the right is one space, so that words stay apart.
func plainText(p []byte) string {
	var b strings.Builder
	b.Grow(len(p))
	for i := 0; i < len(p); i++ {
		switch c := p[i]; {
		case c == 0x1b:
			i = skipEscape(p, i, &b)
		case c == '\r':
			if i+1 >= len(p) || p[i+1] != '\n' {
				b.WriteByte('\n')
			}
		case c == '\n' || c == '\t' || c >= 0x20 && c != 0x7f:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// skipEscape gives the index of the last byte of the escape sequence at
// p[i]. A cursor move to the right writes one space to b.
func skipEscape(p []byte, i int, b *strings.Builder) int {
	if i+1 >= len(p) {
		return i
	}
	j := i + 2
	switch {
	case p[i+1] == '[':
		for j < len(p) && (p[j] < 0x40 || p[j] > 0x7e) {
			j++
		}
		if j < len(p) && p[j] == 'C' {
			b.WriteByte(' ')
		}
		return j
	case p[i+1] == ']':
		return oscEnd(p, j)
	case strings.IndexByte("()*+", p[i+1]) >= 0:
		return i + 2 // a charset select has one more byte
	}
	return i + 1
}

// oscEnd gives the index of the last byte of the OSC string that starts at
// p[j]. BEL or ESC \\ ends it.
func oscEnd(p []byte, j int) int {
	for ; j < len(p); j++ {
		if p[j] == 0x07 {
			return j
		}
		if p[j] == 0x1b && j+1 < len(p) && p[j+1] == '\\' {
			return j + 1
		}
	}
	return j
}

// pasteMode gives the bracketed paste mode after output p, which starts in
// mode cur.
func pasteMode(p []byte, cur bool) bool {
	on, off := bytes.LastIndex(p, []byte("\x1b[?2004h")), bytes.LastIndex(p, []byte("\x1b[?2004l"))
	if on < 0 && off < 0 {
		return cur
	}
	return on > off
}

// pasteData gives text as the program wants a paste: in bracketed paste
// markers when it asks for them.
func (h *ptyHandle) pasteData(text string) []byte {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.paste {
		return []byte("\x1b[200~" + text + "\x1b[201~")
	}
	return []byte(text)
}

// answerWriter keeps the replies of the emulator. The emulator writes while
// h.mu is held.
type answerWriter struct{ h *ptyHandle }

func (w answerWriter) Write(p []byte) (int, error) {
	w.h.answers = append(w.h.answers, p...)
	return len(p), nil
}

// childEnv gives the env of the process in the PTY: the env of the visor
// process, then the session env.
func childEnv(env map[string]string) []string {
	merged := map[string]string{"TERM": defaultTerm}
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok {
			merged[k] = v
		}
	}
	for k, v := range env {
		merged[k] = v
	}
	out := make([]string, 0, len(merged))
	for _, k := range envKeys(merged) {
		out = append(out, k+"="+merged[k])
	}
	return out
}

func envValue(env []string, key string) string {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, key+"="); ok {
			return v
		}
	}
	return ""
}

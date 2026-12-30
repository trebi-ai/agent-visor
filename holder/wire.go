package holder

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"slices"
	"sync"
	"time"

	agentwire "github.com/trebi-ai/agent-wire"
)

// WireConfig is the agent-wire session of a wire holder.
type WireConfig struct {
	agentwire.StartRequest
	// Resume continues the vendor session VendorID.
	Resume   bool   `json:"resume,omitempty"`
	VendorID string `json:"vendor_id,omitempty"`
	// Ledger is the agent-wire process ledger of the session.
	Ledger        string `json:"ledger,omitempty"`
	ClientName    string `json:"client_name,omitempty"`
	ClientVersion string `json:"client_version,omitempty"`
	// Drivers replace agent-wire drivers when Run runs in the caller process.
	Drivers map[string]agentwire.Driver `json:"-"`
}

// Spool is the content of Config.Spool: the events of run that no client
// stored.
type Spool struct {
	Run    string      `json:"run"`
	Events []WireEvent `json:"events"`
}

// wireServer is one running wire holder. It keeps each event until a client
// acks it, so a new client gets the events that the last one did not store.
type wireServer struct {
	acceptor
	cfg   Config
	rt    *agentwire.Runtime
	sess  agentwire.Session
	run   string
	start time.Time
	// acked signals a new ack.
	acked chan struct{}
	// callDone signals that a call replied.
	callDone chan struct{}

	mu      sync.Mutex
	peer    *peer
	seq     uint64
	outbox  []WireEvent
	vendor  string
	status  agentwire.SessionStatus
	pending []agentwire.Permission
	// sending counts the sends in progress; held means that a held prompt
	// starts the next turn.
	sending int
	// calls counts the calls that did not reply yet.
	calls  int
	held   bool
	turned bool
	// joined counts the prompts sent into a running turn. The vendor can end
	// the turn before it reads one, and then starts a turn by itself. After
	// such a result, awaiting keeps the session until ownTurn fires.
	joined   int
	awaiting bool
	ownTurn  *time.Timer
	// background counts the open background tasks of the vendor. The close
	// at idle stops them, so the session stays while it is above 0.
	background int
	// ending refuses new calls; idle means that the end is the close at
	// idle.
	ending   bool
	idle     bool
	closing  bool
	exitCode *int
	exitErr  string
	exit     *Exit
}

const (
	wirePeerQueue = 8192
	callTimeout   = time.Minute
	closeTimeout  = 30 * time.Second
	ackWait       = 5 * time.Second
	peerGrace     = time.Second
	// ownTurnWait is the time that a vendor gets to start its own turn.
	ownTurnWait = 5 * time.Second
)

var errEnding = errors.New("holder: the session ends at idle")

// ReadSpool reads the spool of a wire holder.
func ReadSpool(path string) (Spool, error) {
	var sp Spool
	data, err := os.ReadFile(path)
	if err != nil {
		return sp, err
	}
	if err := json.Unmarshal(data, &sp); err != nil {
		return sp, fmt.Errorf("read holder spool: %w", err)
	}
	return sp, nil
}

// runWire starts the agent-wire session and serves the socket until the
// session ends.
func runWire(ctx context.Context, c Config) error {
	s := &wireServer{
		acceptor: acceptor{log: cmp.Or(c.Logger, slog.Default()).With("source", "holder", "session_id", c.ID, "mode", ModeWire), socket: c.Socket},
		cfg:      c,
		run:      newRun(), start: time.Now().UTC(), acked: make(chan struct{}, 1), callDone: make(chan struct{}, 1),
		ownTurn: time.NewTimer(ownTurnWait),
	}
	defer s.ownTurn.Stop()
	w := c.Wire
	s.rt = agentwire.New(agentwire.Options{
		ClientName: w.ClientName, ClientVersion: w.ClientVersion, LedgerPath: w.Ledger, Logger: s.log,
	})
	for h, d := range w.Drivers {
		s.rt.SetDriver(agentwire.Harness(h), d)
	}
	if err := s.rt.Reconcile(); err != nil {
		s.log.Warn("reconcile the agent-wire ledger", "err", err)
	}
	defer func() { _ = s.rt.Close(context.WithoutCancel(ctx)) }() // the session is closed already
	sess, err := s.open(ctx)
	if err != nil {
		return err
	}
	s.sess, s.vendor = sess, cmp.Or(sess.ID(), w.VendorID)
	if s.ln, err = listen(ctx, c.Socket); err != nil {
		_ = sess.Close(context.WithoutCancel(ctx)) // the socket error is the one to report
		return err
	}
	defer s.removeSocket()
	s.wg.Add(1)
	go s.acceptLoop(s.serve)
	stop := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			s.closeSession(false)
		case <-stop:
		}
	}()
	s.pump()
	close(stop)
	s.finish()
	return nil
}

func (s *wireServer) open(ctx context.Context) (agentwire.Session, error) {
	w := s.cfg.Wire
	req := w.StartRequest
	if w.Resume {
		req.SessionID = w.VendorID
		return s.rt.Resume(ctx, req)
	}
	return s.rt.Start(ctx, req)
}

// pump reads the session events until the session ends.
func (s *wireServer) pump() {
	for {
		var idle bool
		select {
		case e, ok := <-s.sess.Events():
			if !ok {
				return
			}
			e.Raw = nil // the frame log has the vendor frames
			idle = s.record(e)
		case <-s.ownTurn.C:
			idle = s.noOwnTurn()
		}
		if idle {
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				s.closeSession(true)
			}()
		}
	}
}

// record keeps one event for the clients and tracks the session. It
// reports when the session became idle and the holder must end.
func (s *wireServer) record(e agentwire.Event) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch e.Type {
	case agentwire.EventInit:
		s.vendor = cmp.Or(e.SessionID, s.vendor)
	case agentwire.EventPermission:
		if p := e.Permission; p != nil && !slices.ContainsFunc(s.pending, func(q agentwire.Permission) bool { return q.ID == p.ID }) {
			s.pending = append(s.pending, *p)
		}
		s.status = agentwire.StatusWaiting
	case agentwire.EventResult:
		if r := e.Result; r != nil {
			s.vendor = cmp.Or(r.SessionID, s.vendor)
		}
		s.turnEndedLocked()
	case agentwire.EventExit:
		if s.idle {
			return false // the close at idle ends the process; the session does not exit
		}
		s.exitCode, s.exitErr = e.ExitCode, e.Error
	case agentwire.EventStatus:
		s.status = cmp.Or(e.Status, s.status)
	case agentwire.EventAssistant, agentwire.EventThought, agentwire.EventTool, agentwire.EventUser:
		if len(s.pending) == 0 {
			s.status = agentwire.StatusRunning
		}
	}
	if e.Background != nil {
		s.noteBackgroundLocked(*e.Background)
	}
	s.seq++
	we := WireEvent{Seq: s.seq, Event: e}
	s.outbox = append(s.outbox, we)
	if s.peer != nil {
		s.sendLocked(s.peer, MsgEvent, we)
	}
	return s.idleLocked()
}

// turnEndedLocked moves the session to idle, or to the turn of a prompt that
// waits. The caller holds s.mu.
func (s *wireServer) turnEndedLocked() {
	s.pending, s.turned, s.status = nil, true, agentwire.StatusIdle
	if s.held {
		s.held, s.status = false, agentwire.StatusRunning
	}
	s.awaiting = false
	if s.joined > 0 {
		s.joined--
		s.awaitOwnTurnLocked()
	}
}

// awaitOwnTurnLocked delays the close at idle, so that the vendor can start a
// turn for a prompt that the ended turn did not read. The caller holds s.mu.
func (s *wireServer) awaitOwnTurnLocked() {
	s.awaiting = true
	s.ownTurn.Reset(ownTurnWait)
}

// noOwnTurn ends the wait for a turn of the vendor. It reports when the
// holder must end.
func (s *wireServer) noOwnTurn() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.awaiting = false
	if s.status == agentwire.StatusIdle {
		s.joined = 0 // the ended turn read them
	}
	return s.idleLocked()
}

// noteBackgroundLocked keeps the count of background tasks. When the last
// one ends, the vendor can start a turn by itself to report the tasks, so
// the close at idle waits for its result. The caller holds s.mu.
func (s *wireServer) noteBackgroundLocked(n int) {
	if n <= 0 && s.background > 0 {
		s.turned = false
	}
	s.background = max(n, 0)
}

// idleLocked marks the end at idle: a turn ended, no send or held prompt
// waits, the vendor gets no time for its own turn, no background task runs,
// and the vendor session id is known, so the next holder can resume. The
// caller holds s.mu.
func (s *wireServer) idleLocked() bool {
	if !s.turned || s.ending || s.sending > 0 || s.held || s.awaiting || s.background > 0 || s.status != agentwire.StatusIdle || s.vendor == "" {
		return false
	}
	s.ending, s.idle = true, true
	return true
}

// closeSession closes the session once. Its events end, and so does pump.
func (s *wireServer) closeSession(idle bool) {
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return
	}
	s.closing, s.ending = true, true
	s.idle = s.idle || idle
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	if err := s.sess.Close(ctx); err != nil {
		s.log.Debug("close the session", "err", err)
	}
}

// serve exchanges the hellos, sends the events after the ack of the client,
// and reads its acks and calls.
func (s *wireServer) serve(conn net.Conn) {
	defer s.wg.Done()
	p, err := s.join(conn)
	if err != nil {
		s.log.Debug("refuse a peer", "err", err)
		_ = conn.Close() // the peer is gone or speaks another protocol
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		p.write(s.drop)
	}()
	for {
		t, data, err := readMsg(conn)
		if err != nil {
			s.drop(p)
			return
		}
		switch t {
		case MsgAck:
			var seq uint64
			if json.Unmarshal(data, &seq) == nil {
				s.ack(seq)
			}
		case MsgCall:
			var c Call
			if json.Unmarshal(data, &c) == nil {
				s.mu.Lock()
				s.calls++
				s.mu.Unlock()
				s.wg.Add(1)
				go s.call(p, c)
			}
		}
	}
}

func (s *wireServer) join(conn net.Conn) (*peer, error) {
	s.mu.Lock()
	h := Hello{
		Protocol: Protocol, Mode: ModeWire, ID: s.cfg.ID, PID: os.Getpid(), ChildPID: s.sess.PID(), StartedAt: s.start,
		Run: s.run, VendorID: s.vendor, Status: s.status, Pending: slices.Clone(s.pending),
	}
	s.mu.Unlock()
	their, err := exchangeHello(conn, h)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.peer != nil {
		s.dropLocked(s.peer)
	}
	p := &peer{conn: conn, out: make(chan []byte, wirePeerQueue+len(s.outbox))}
	s.peer = p
	for _, we := range s.outbox {
		if we.Seq > their.After {
			s.sendLocked(p, MsgEvent, we)
		}
	}
	if s.exit != nil {
		s.sendLocked(p, MsgExit, s.exit)
	}
	return p, nil
}

// call runs one call and sends the reply to the peer that asked.
func (s *wireServer) call(p *peer, c Call) {
	defer s.wg.Done()
	r := Reply{ID: c.ID}
	if err := s.do(c, &r); err != nil {
		r.Error = err.Error()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls--
	select {
	case s.callDone <- struct{}{}:
	default:
	}
	if s.peer == p {
		s.sendLocked(p, MsgReply, r)
	}
}

func (s *wireServer) do(c Call, r *Reply) error {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	s.mu.Lock()
	if s.ending && c.Op != OpClose {
		s.mu.Unlock()
		r.Code = CodeEnding
		return errEnding
	}
	if c.Op == OpSend {
		s.sending++
	}
	s.mu.Unlock()
	switch c.Op {
	case OpSend:
		return s.send(ctx, c, r)
	case OpInterrupt:
		return s.sess.Interrupt(ctx)
	case OpAnswer:
		if c.Decision == nil {
			return errors.New("holder: an answer needs a decision")
		}
		if err := s.sess.AnswerPermission(ctx, c.RequestID, *c.Decision); err != nil {
			return err
		}
		s.mu.Lock()
		s.pending = slices.DeleteFunc(s.pending, func(p agentwire.Permission) bool { return p.ID == c.RequestID })
		if len(s.pending) == 0 && s.status == agentwire.StatusWaiting {
			s.status = agentwire.StatusRunning
		}
		s.mu.Unlock()
		return nil
	case OpClose:
		s.closeSession(false)
		return nil
	case OpAccount:
		return s.account(ctx, r)
	}
	return fmt.Errorf("holder: unknown op %q", c.Op)
}

// account reads the account through the session.
func (s *wireServer) account(ctx context.Context, r *Reply) error {
	sa, ok := s.sess.(agentwire.SessionAccount)
	if !ok {
		r.Code = CodeUnsupported
		return errors.New("holder: the session reads no account")
	}
	a, err := sa.ReadAccount(ctx)
	switch {
	case err == nil:
		r.Account = &a
	case errors.Is(err, agentwire.ErrUnsupported):
		r.Code = CodeUnsupported
	}
	return err
}

// send delivers a prompt. A turn that ended while the send ran ends the
// holder after the send.
func (s *wireServer) send(ctx context.Context, c Call, r *Reply) error {
	var (
		d   agentwire.Delivery
		err = errors.New("holder: a send needs a prompt")
	)
	s.mu.Lock()
	busy := s.status == agentwire.StatusRunning || s.status == agentwire.StatusWaiting
	s.mu.Unlock()
	if c.Prompt != nil {
		d, err = agentwire.Send(ctx, s.sess, *c.Prompt)
	}
	s.mu.Lock()
	s.sending--
	switch {
	case err != nil:
	case d == agentwire.DeliveryHeld:
		s.held = true
	case busy || d == agentwire.DeliverySteered:
		if s.status == agentwire.StatusIdle { // the turn ended during the send
			s.awaitOwnTurnLocked()
		} else {
			s.joined++
		}
	case d == agentwire.DeliveryPrompted:
		s.status = agentwire.StatusRunning
	}
	idle := s.idleLocked()
	s.mu.Unlock()
	if idle {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.closeSession(true)
		}()
	}
	r.Delivery = d
	return err
}

// ack drops the events that the client stored.
func (s *wireServer) ack(seq uint64) {
	s.mu.Lock()
	i := 0
	for i < len(s.outbox) && s.outbox[i].Seq <= seq {
		i++
	}
	s.outbox = s.outbox[i:]
	s.mu.Unlock()
	select {
	case s.acked <- struct{}{}:
	default:
	}
}

// finish sends the exit, waits a short time for the acks, and keeps the
// rest in the spool. The exit file comes last, so a client that finds no
// socket finds the spool.
func (s *wireServer) finish() {
	s.waitCalls()
	s.mu.Lock()
	exit := Exit{Idle: s.idle, Last: s.seq, Error: s.exitErr}
	if s.exitCode != nil {
		exit.Code = *s.exitCode
	}
	s.exit = &exit
	if s.peer != nil {
		s.sendLocked(s.peer, MsgExit, exit)
	}
	s.mu.Unlock()
	s.waitAcks()
	_ = s.ln.Close() // the accept loop ends on this close
	s.mu.Lock()
	rest := slices.Clone(s.outbox)
	s.mu.Unlock()
	if len(rest) > 0 && s.cfg.Spool != "" {
		if err := writeJSON(s.cfg.Spool, Spool{Run: s.run, Events: rest}); err != nil {
			s.log.Warn("write the spool", "err", err)
		}
	}
	if s.cfg.ExitFile != "" {
		if err := writeJSON(s.cfg.ExitFile, exit); err != nil {
			s.log.Warn("write the exit file", "err", err)
		}
	}
	s.removeSocket()
	s.mu.Lock()
	if s.peer != nil {
		s.dropLocked(s.peer)
	}
	s.mu.Unlock()
	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(writeTimeout):
		s.log.Warn("a peer did not take the exit")
	}
	s.log.Info("session ended", "idle", exit.Idle, "code", exit.Code)
}

// waitCalls waits a short time for the replies of the open calls. A send can
// end the vendor process, and its reply must go out before the exit.
func (s *wireServer) waitCalls() {
	timer := time.NewTimer(ackWait)
	defer timer.Stop()
	for {
		s.mu.Lock()
		open := s.calls
		s.mu.Unlock()
		if open == 0 {
			return
		}
		select {
		case <-s.callDone:
		case <-timer.C:
			s.log.Warn("a call did not reply before the exit", "calls", open)
			return
		}
	}
}

// waitAcks waits until a client stored each event. With no client, it
// waits peerGrace for a new one.
func (s *wireServer) waitAcks() {
	start := time.Now()
	t := time.NewTicker(50 * time.Millisecond)
	defer t.Stop()
	for {
		s.mu.Lock()
		empty, gone := len(s.outbox) == 0, s.peer == nil
		s.mu.Unlock()
		wait := time.Since(start)
		if empty || wait > ackWait || (gone && wait > peerGrace) {
			return
		}
		select {
		case <-s.acked:
		case <-t.C:
		}
	}
}

// sendLocked queues a message for p. A peer that cannot keep up is dropped;
// it dials again and gets the events after its last one. The caller holds
// s.mu.
func (s *wireServer) sendLocked(p *peer, t MsgType, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		s.log.Warn("encode a message", "type", t, "err", err)
		return
	}
	select {
	case p.out <- encodeMsg(t, data):
	default:
		s.dropLocked(p)
	}
}

func (s *wireServer) drop(p *peer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropLocked(p)
}

// dropLocked removes the peer. Its write loop sends what is queued, then
// closes the connection.
func (s *wireServer) dropLocked(p *peer) {
	if s.peer != p {
		return
	}
	s.peer = nil
	close(p.out)
	_ = p.conn.SetReadDeadline(time.Now()) // stops the read loop of the peer
}

// writeJSON writes v to path with mode 0600.
func writeJSON(path string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

func newRun() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b) // crypto/rand.Read never fails
	return hex.EncodeToString(b)
}

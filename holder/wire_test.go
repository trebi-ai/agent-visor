package holder

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	agentwire "github.com/trebi-ai/agent-wire"
)

const wireTurns = `while read -r line; do
  echo '{"type":"init","session_id":"v1"}'
  echo '{"type":"assistant","text":"a"}'
  echo '{"type":"assistant","text":"b"}'
  echo '{"type":"result","subtype":"success","session_id":"v1"}'
done`

func TestWireReplayAfterAckAndIdleEnd(t *testing.T) {
	t.Parallel()
	cfg := wireConfig(t, "w1")
	errc := make(chan error, 1)
	go func() { errc <- Run(t.Context(), cfg) }()
	c := dial(t, cfg.Socket)
	h := c.Hello()
	if h.Protocol != Protocol || h.Mode != ModeWire || h.Run == "" {
		t.Fatalf("hello: %+v", h)
	}
	if err := c.Call(Call{ID: 1, Op: OpSend, Prompt: &agentwire.Prompt{Text: "go"}}); err != nil {
		t.Fatal(err)
	}
	var events []WireEvent
	var out bytes.Buffer
	readUntil(t, c, &out, func(m Msg) bool {
		if m.Type == MsgReply && (m.Reply.ID != 1 || m.Reply.Delivery != agentwire.DeliveryPrompted) {
			t.Errorf("reply: %+v", m.Reply)
		}
		if m.Type == MsgEvent {
			events = append(events, m.Event)
		}
		return m.Type == MsgEvent && m.Event.Event.Type == agentwire.EventResult
	})
	if err := c.Ack(2); err != nil {
		t.Fatal(err)
	}
	_ = c.Close() // a new client takes over

	c = dialFrom(t, cfg.Socket, Cursor{Run: h.Run, Seq: 2})
	defer c.Close()
	var exit Exit
	readUntil(t, c, &out, func(m Msg) bool {
		switch m.Type {
		case MsgEvent:
			if m.Event.Seq <= 2 {
				t.Errorf("event %d again after the cursor", m.Event.Seq)
			}
			if err := c.Ack(m.Event.Seq); err != nil {
				t.Error(err)
			}
		case MsgExit:
			exit = m.Exit
		}
		return m.Type == MsgExit
	})
	if !exit.Idle || exit.Last != uint64(len(events)) {
		t.Fatalf("exit: %+v, %d events", exit, len(events))
	}
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cfg.Spool); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a spool with each event acked: %v", err)
	}
	var e Exit
	if data, err := os.ReadFile(cfg.ExitFile); err != nil || json.Unmarshal(data, &e) != nil || !e.Idle {
		t.Fatalf("exit file: %v %+v", err, e)
	}
}

func TestWireSpoolKeepsUnackedEvents(t *testing.T) {
	t.Parallel()
	cfg := wireConfig(t, "w2")
	errc := make(chan error, 1)
	go func() { errc <- Run(t.Context(), cfg) }()
	c := dial(t, cfg.Socket)
	run := c.Hello().Run
	if err := c.Call(Call{ID: 1, Op: OpSend, Prompt: &agentwire.Prompt{Text: "go"}}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	readUntil(t, c, &out, func(m Msg) bool { return m.Type == MsgEvent && m.Event.Seq == 1 })
	_ = c.Close() // the client goes away with no ack
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	sp, err := ReadSpool(cfg.Spool)
	if err != nil {
		t.Fatal(err)
	}
	if sp.Run != run || len(sp.Events) < 4 || sp.Events[0].Seq != 1 {
		t.Fatalf("spool: %+v", sp)
	}
	if st, err := os.Stat(cfg.Spool); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("spool mode: %v %v", st, err)
	}
}

// lateSend returns from a prompt after the vendor process ended.
type lateSend struct{ agentwire.FakeDriver }

func (d lateSend) Start(ctx context.Context, req agentwire.StartRequest) (agentwire.Session, error) {
	s, err := d.FakeDriver.Start(ctx, req)
	return lateSession{s}, err
}

type lateSession struct{ agentwire.Session }

func (s lateSession) Prompt(ctx context.Context, p agentwire.Prompt) error {
	err := s.Session.Prompt(ctx, p)
	time.Sleep(300 * time.Millisecond)
	return err
}

// TestWireReplyBeforeExit checks that a send gets its reply when the vendor
// process ends before the send returns.
func TestWireReplyBeforeExit(t *testing.T) {
	t.Parallel()
	cfg := wireConfig(t, "w3")
	cfg.Wire.Drivers = map[string]agentwire.Driver{"fake": lateSend{agentwire.FakeDriver{Script: agentwire.DefaultFakeScript}}}
	errc := make(chan error, 1)
	go func() { errc <- Run(t.Context(), cfg) }()
	c := dial(t, cfg.Socket)
	defer c.Close()
	if err := c.Call(Call{ID: 1, Op: OpSend, Prompt: &agentwire.Prompt{Text: "go"}}); err != nil {
		t.Fatal(err)
	}
	var reply *Reply
	var out bytes.Buffer
	readUntil(t, c, &out, func(m Msg) bool {
		switch m.Type {
		case MsgEvent:
			if err := c.Ack(m.Event.Seq); err != nil {
				t.Error(err)
			}
		case MsgReply:
			reply = &m.Reply
		}
		return m.Type == MsgExit
	})
	if reply == nil || reply.Error != "" || reply.Delivery != agentwire.DeliveryPrompted {
		t.Fatalf("reply before the exit: %+v", reply)
	}
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
}

func TestWaitCallsReturnsOnReply(t *testing.T) {
	t.Parallel()
	s := newCallServer()
	s.calls = 1
	replied := make(chan time.Time, 1)
	go func() {
		time.Sleep(30 * time.Millisecond)
		finishCall(s)
		replied <- time.Now()
	}()
	s.waitCalls()
	done := time.Now()
	if late := done.Sub(<-replied); late > 25*time.Millisecond {
		t.Fatalf("waitCalls returned %s after the reply", late)
	}
}

func TestWaitCallsDeadline(t *testing.T) {
	if testing.Short() {
		t.Skip("waits for ackWait")
	}
	t.Parallel()
	s := newCallServer()
	s.calls = 1
	start := time.Now()
	s.waitCalls()
	if d := time.Since(start); d < ackWait || d > ackWait+time.Second {
		t.Fatalf("waitCalls took %s, want about %s", d, ackWait)
	}
}

func TestWireConfigJSON(t *testing.T) {
	t.Parallel()
	in := WireConfig{
		StartRequest: agentwire.StartRequest{
			Harness: "claude", Binary: "/bin/claude", WorkingDir: "/w", Env: map[string]string{"A": "b"}, Home: "/h",
			Model: "m", Effort: "high", Permissions: agentwire.PermissionPolicy{},
			MCPServers: []agentwire.MCPServer{{Name: "s"}}, Skills: []agentwire.Skill{{Name: "k"}}, Instructions: "i",
			ExtraArgs: []string{"-x"}, Raw: map[string]any{"r": "v"},
			LogPath: "/f", FragmentLogPath: "/g", LogFragments: true, OwnSetup: true,
		},
		Resume: true, VendorID: "v-1", Ledger: "/l", ClientName: "c", ClientVersion: "1",
	}
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	want, err := os.ReadFile("testdata/wire-config.keys")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(keys, "\n") + "\n"; got != string(want) {
		t.Fatalf("keys:\n%s\nwant:\n%s", got, want)
	}
	var out WireConfig
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(in, out) {
		t.Fatalf("round trip:\n%+v\n%+v", out, in)
	}
}

// recordDriver keeps the call and the request of the last open.
type recordDriver struct {
	agentwire.Driver
	call string
	req  agentwire.StartRequest
}

func (d *recordDriver) Start(ctx context.Context, req agentwire.StartRequest) (agentwire.Session, error) {
	d.call, d.req = "start", req
	return d.Driver.Start(ctx, req)
}

func (d *recordDriver) Resume(ctx context.Context, req agentwire.StartRequest) (agentwire.Session, error) {
	d.call, d.req = "resume", req
	return d.Driver.Resume(ctx, req)
}

func TestWireResumeSetsSessionID(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		resume   bool
		call, id string
	}{{true, "resume", "v-1"}, {false, "start", ""}} {
		d := &recordDriver{Driver: agentwire.FakeDriver{Script: wireTurns}}
		rt := agentwire.New(agentwire.Options{})
		rt.SetDriver("fake", d)
		s := &wireServer{rt: rt, cfg: Config{Wire: &WireConfig{
			StartRequest: agentwire.StartRequest{Harness: "fake", WorkingDir: t.TempDir()}, Resume: tc.resume, VendorID: "v-1",
		}}}
		sess, err := s.open(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		_ = sess.Close(t.Context())
		if d.call != tc.call || d.req.SessionID != tc.id {
			t.Fatalf("resume=%v: call %q, session id %q", tc.resume, d.call, d.req.SessionID)
		}
	}
}

func TestHolderAccountOp(t *testing.T) {
	t.Parallel()
	want := agentwire.Account{ID: "fake-1", Harness: agentwire.Fake, Login: agentwire.LoginSubscription, Plan: "max",
		Limits: &agentwire.Limits{Windows: []agentwire.LimitWindow{{Key: "five_hour", Minutes: 300, Below: 90}}}}
	for name, tc := range map[string]struct {
		d    agentwire.Driver
		code string
		err  bool
	}{
		"account":       {d: agentwire.FakeDriver{Account: &want, Script: wireTurns}},
		"unsupported":   {d: accountDriver{err: agentwire.ErrUnsupported}, code: CodeUnsupported, err: true},
		"no reader":     {d: accountDriver{plain: true}, code: CodeUnsupported, err: true},
		"other failure": {d: accountDriver{err: errors.New("transport")}, err: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := callOnce(t, tc.d, Call{Op: OpAccount})
			if r.Code != tc.code || (r.Error != "") != tc.err {
				t.Fatalf("reply: %+v", r)
			}
			if tc.err == (r.Account != nil) {
				t.Fatalf("account: %+v", r.Account)
			}
			if r.Account != nil {
				got := *r.Account
				if got.ReadAt.IsZero() {
					t.Fatalf("account with no read time: %+v", got)
				}
				got.ReadAt = time.Time{}
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("account: %+v", got)
				}
			}
		})
	}
}

func TestHolderUnknownOp(t *testing.T) {
	t.Parallel()
	for _, op := range []Op{"bogus", "limits"} {
		r := callOnce(t, agentwire.FakeDriver{Script: wireTurns}, Call{Op: op})
		if r.Code != "" || !strings.Contains(r.Error, "unknown op") {
			t.Fatalf("%s: reply: %+v", op, r)
		}
	}
}

// TestWireIdleWaitsForBackgroundTasks: the close at idle stops the background
// tasks of the vendor, so the holder waits while one runs. When the last task
// ends, it waits for the result of the turn that reports it.
func TestWireIdleWaitsForBackgroundTasks(t *testing.T) {
	t.Parallel()
	one, zero := 1, 0
	result := agentwire.Event{Type: agentwire.EventResult, Result: &agentwire.Result{Subtype: "success", SessionID: "v1"}}
	steps := []struct {
		name string
		ev   agentwire.Event
		idle bool
	}{
		{"task starts", agentwire.Event{Type: agentwire.EventStatus, Background: &one}, false},
		{"turn ends", result, false},
		{"task ends", agentwire.Event{Type: agentwire.EventStatus, Background: &zero}, false},
		{"report turn", agentwire.Event{Type: agentwire.EventAssistant, Text: "the task ended"}, false},
		{"report result", result, true},
	}
	s := &wireServer{vendor: "v1"}
	for _, st := range steps {
		if got := s.record(st.ev); got != st.idle {
			t.Fatalf("%s: idle = %v, want %v", st.name, got, st.idle)
		}
	}
	plain := &wireServer{vendor: "v1"}
	if !plain.record(result) {
		t.Fatal("a result with no background task did not end at idle")
	}
}

// TestWireIdleAfterJoinedPrompt: a vendor can end a turn before it reads a
// prompt that joined the turn, and then starts a turn by itself. The holder
// must not close the session in that turn.
func TestWireIdleAfterJoinedPrompt(t *testing.T) {
	t.Parallel()
	const (
		say    = `echo '{"type":"assistant","text":"work"}'; `
		result = `echo '{"type":"result","subtype":"success","session_id":"v1"}'; `
		own    = `sleep 0.2; ` + say
	)
	for _, tc := range []struct {
		name, script string
		joins        int
		results      int
	}{
		{"own turn for each prompt", `read -r l; ` + say + `read -r l; ` + result + own + `read -r l; ` + result + own + result + `read -r l`, 2, 3},
		{"the turn read the prompt", `read -r l; ` + say + `read -r l; ` + result + `read -r l`, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := wireConfig(t, "w1")
			cfg.Wire.Drivers["fake"] = agentwire.FakeDriver{Script: tc.script}
			errc := make(chan error, 1)
			go func() { errc <- Run(t.Context(), cfg) }()
			c := dial(t, cfg.Socket)
			defer c.Close()
			send := func(id uint64) {
				if err := c.Call(Call{ID: id, Op: OpSend, Prompt: &agentwire.Prompt{Text: "go"}}); err != nil {
					t.Error(err)
				}
			}
			send(1)
			var out bytes.Buffer
			var exit Exit
			sent, results := 0, 0
			readUntil(t, c, &out, func(m Msg) bool {
				switch m.Type {
				case MsgReply:
					if m.Reply.Error != "" {
						t.Errorf("reply: %+v", m.Reply)
					}
				case MsgEvent:
					if err := c.Ack(m.Event.Seq); err != nil {
						t.Error(err)
					}
					switch m.Event.Event.Type {
					case agentwire.EventAssistant:
						if sent < tc.joins {
							sent++
							send(uint64(sent) + 1)
						}
					case agentwire.EventResult:
						results++
					}
				case MsgExit:
					exit = m.Exit
				}
				return m.Type == MsgExit
			})
			if !exit.Idle || results != tc.results {
				t.Fatalf("exit: %+v, %d results, want %d", exit, results, tc.results)
			}
			if err := <-errc; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func dialFrom(t *testing.T, path string, from Cursor) *Client {
	t.Helper()
	c, err := Dial(t.Context(), path, from)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func wireConfig(t *testing.T, id string) Config {
	t.Helper()
	dir := shortDir(t)
	return Config{
		ID: id, Mode: ModeWire, Socket: filepath.Join(dir, "w.sock"), ExitFile: filepath.Join(dir, "w.exit"), Spool: filepath.Join(dir, "w.spool"),
		Wire: &WireConfig{StartRequest: agentwire.StartRequest{Harness: "fake", WorkingDir: dir}, Drivers: map[string]agentwire.Driver{"fake": agentwire.FakeDriver{Script: wireTurns}}},
	}
}

func newCallServer() *wireServer {
	return &wireServer{acceptor: acceptor{log: slog.New(slog.DiscardHandler)}, callDone: make(chan struct{}, 1)}
}

func finishCall(s *wireServer) {
	s.mu.Lock()
	s.calls--
	s.mu.Unlock()
	select {
	case s.callDone <- struct{}{}:
	default:
	}
}

// accountDriver gives a session whose ReadAccount returns err, or a session
// with no ReadAccount when plain is set.
type accountDriver struct {
	agentwire.FakeDriver
	err   error
	plain bool
}

func (d accountDriver) Start(ctx context.Context, req agentwire.StartRequest) (agentwire.Session, error) {
	s, err := d.FakeDriver.Start(ctx, req)
	switch {
	case err != nil:
		return nil, err
	case d.plain:
		return struct{ agentwire.Session }{s}, nil
	case d.err != nil:
		return failingAccount{s, d.err}, nil
	}
	return s, nil
}

type failingAccount struct {
	agentwire.Session
	err error
}

func (s failingAccount) ReadAccount(context.Context) (agentwire.Account, error) {
	return agentwire.Account{}, s.err
}

// callOnce runs a holder, sends one call, and ends the holder.
func callOnce(t *testing.T, d agentwire.Driver, c Call) Reply {
	t.Helper()
	cfg := wireConfig(t, "w9")
	cfg.Wire.Drivers = map[string]agentwire.Driver{"fake": d}
	errc := make(chan error, 1)
	go func() { errc <- Run(t.Context(), cfg) }()
	cl := dial(t, cfg.Socket)
	defer cl.Close()
	c.ID = 1
	if err := cl.Call(c); err != nil {
		t.Fatal(err)
	}
	var reply Reply
	var out bytes.Buffer
	readUntil(t, cl, &out, func(m Msg) bool {
		reply = m.Reply
		return m.Type == MsgReply
	})
	if err := cl.Call(Call{ID: 2, Op: OpClose}); err != nil {
		t.Fatal(err)
	}
	readUntil(t, cl, &out, func(m Msg) bool { return m.Type == MsgExit })
	_ = cl.Close() // the holder ends when the peer leaves
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	return reply
}

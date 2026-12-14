package cli

import (
	"bytes"
	"context"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	agentwire "github.com/trebi-ai/agent-wire"

	agentvisor "github.com/trebi-ai/agent-visor"
)

var update = flag.Bool("update", false, "write the golden files")

// fakeVisor gives fixed projects, workdirs, and sessions.
type fakeVisor struct {
	projects []agentvisor.Project
	workdirs []agentvisor.Workdir
	sessions []agentvisor.Session
	upgrade  agentvisor.UpgradeSpec
}

// syncBuffer is a bytes.Buffer that two goroutines can use.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (f *fakeVisor) Info(context.Context) (agentvisor.Info, error) {
	return agentvisor.Info{Build: "test", Protocol: agentvisor.Protocol, Home: "/visor", Seq: 30, PID: 1}, nil
}

func (f *fakeVisor) Upgrade(_ context.Context, spec agentvisor.UpgradeSpec) (agentvisor.Info, error) {
	f.upgrade = spec
	return agentvisor.Info{Build: "test", Protocol: agentvisor.Protocol, Home: "/visor", Upgrade: spec.Build, PID: 1}, nil
}

func (f *fakeVisor) Start(context.Context, agentvisor.StartSpec) (agentvisor.Session, error) {
	return agentvisor.Session{}, agentvisor.ErrUnsupported
}

func (f *fakeVisor) Session(_ context.Context, id string) (agentvisor.Session, error) {
	for _, s := range f.sessions {
		if s.ID == id {
			return s, nil
		}
	}
	return agentvisor.Session{}, agentvisor.ErrNotFound
}

func (f *fakeVisor) Sessions(_ context.Context, fl agentvisor.Filter) ([]agentvisor.Session, error) {
	var out []agentvisor.Session
	for _, s := range f.sessions {
		if (fl.Project != "" && s.Project != fl.Project) || (fl.Workdir != "" && s.Workdir != fl.Workdir) ||
			(len(fl.States) > 0 && !slices.Contains(fl.States, s.State)) {
			continue
		}
		out = append(out, s)
	}
	return out, nil
}

func (f *fakeVisor) Send(context.Context, string, agentvisor.Input) (agentvisor.Delivery, error) {
	return "", agentvisor.ErrUnsupported
}
func (f *fakeVisor) Interrupt(context.Context, string) error { return agentvisor.ErrUnsupported }
func (f *fakeVisor) Answer(context.Context, string, string, agentvisor.Answer) error {
	return agentvisor.ErrUnsupported
}
func (f *fakeVisor) Stop(context.Context, string) error { return agentvisor.ErrUnsupported }
func (f *fakeVisor) Hook(context.Context, agentvisor.HookCall) (agentvisor.Session, error) {
	return agentvisor.Session{}, agentvisor.ErrUnsupported
}
func (f *fakeVisor) Events(context.Context, agentvisor.Filter, uint64) (*agentvisor.EventStream, error) {
	return nil, agentvisor.ErrUnsupported
}

func (f *fakeVisor) Projects(context.Context, agentvisor.Filter) ([]agentvisor.Project, error) {
	return f.projects, nil
}
func (f *fakeVisor) ForgetProject(context.Context, string) error { return agentvisor.ErrUnsupported }
func (f *fakeVisor) Workdirs(_ context.Context, fl agentvisor.Filter) ([]agentvisor.Workdir, error) {
	var out []agentvisor.Workdir
	for _, w := range f.workdirs {
		if fl.Project == "" || w.Project == fl.Project {
			out = append(out, w)
		}
	}
	return out, nil
}

func (f *fakeVisor) EnsureWorkdir(context.Context, agentvisor.WorkdirSpec) (agentvisor.Workdir, error) {
	return agentvisor.Workdir{}, agentvisor.ErrUnsupported
}
func (f *fakeVisor) ArchiveWorkdir(context.Context, string) error { return agentvisor.ErrUnsupported }
func (f *fakeVisor) RestoreWorkdir(context.Context, string) (agentvisor.Workdir, error) {
	return agentvisor.Workdir{}, agentvisor.ErrUnsupported
}
func (f *fakeVisor) RemoveWorkdir(context.Context, string, bool) error {
	return agentvisor.ErrUnsupported
}
func (f *fakeVisor) Close(context.Context) error { return nil }

func (f *fakeVisor) Attach(context.Context, string, agentvisor.AttachOptions) (*agentvisor.AttachStream, error) {
	return nil, agentvisor.ErrUnsupported
}

func (f *fakeVisor) Handover(context.Context, string, agentvisor.Kind) error {
	return agentvisor.ErrUnsupported
}

func (f *fakeVisor) Screen(context.Context, string) (agentvisor.Screen, error) {
	return agentvisor.Screen{}, agentvisor.ErrUnsupported
}

func (f *fakeVisor) Harnesses(context.Context) ([]agentvisor.Harness, error) {
	return []agentvisor.Harness{
		{Name: "claude", Installed: true, Version: "2.1.0", Latest: "2.2.0", Path: "/visor/bin/claude/current/claude", Source: agentvisor.SourceVisor, Installs: []string{"2.0.0", "2.1.0"}, Installable: true, Supported: true, AuthMode: agentvisor.AuthSeparate, Auth: agentvisor.AuthOK, EnvKeys: []string{"API_TOKEN"}},
		{Name: "codex", Installed: true, Version: "0.9.0", Path: "/usr/local/bin/codex", Source: agentvisor.SourceSystem, Installable: true, Supported: true, AuthMode: agentvisor.AuthShared, Auth: agentvisor.AuthMissing},
		{Name: "gemini", Installable: true, AuthMode: agentvisor.AuthShared, Auth: agentvisor.AuthUnknown, Detail: "not installed"},
	}, nil
}

func (f *fakeVisor) Harness(ctx context.Context, name string) (agentvisor.Harness, error) {
	hs, _ := f.Harnesses(ctx) //nolint:errcheck // a fixed list
	for _, h := range hs {
		if h.Name == name {
			return h, nil
		}
	}
	return agentvisor.Harness{}, agentvisor.ErrNotFound
}

func (f *fakeVisor) InstallHarness(context.Context, string, string) (agentvisor.Harness, error) {
	return agentvisor.Harness{}, agentvisor.ErrUnsupported
}

func (f *fakeVisor) UpdateHarness(context.Context, string, string) (agentvisor.Harness, error) {
	return agentvisor.Harness{}, agentvisor.ErrUnsupported
}

func (f *fakeVisor) SetHarnessAuth(context.Context, string, agentvisor.AuthMode) (agentvisor.Harness, error) {
	return agentvisor.Harness{}, agentvisor.ErrUnsupported
}

func (f *fakeVisor) SetHarnessUpdates(context.Context, string, agentvisor.UpdateMode, string) (agentvisor.Harness, error) {
	return agentvisor.Harness{}, agentvisor.ErrUnsupported
}

func (f *fakeVisor) CheckHarnesses(context.Context) error { return nil }

func (f *fakeVisor) LoginHarness(_ context.Context, name string, _ agentvisor.LoginSpec) (agentvisor.Login, error) {
	return agentvisor.Login{Harness: name, Phase: agentvisor.LoginBrowser, URL: "https://login.example/device", Code: "ABCD-1234"}, nil
}

func (f *fakeVisor) HarnessLoginCode(context.Context, string, string) (agentvisor.Login, error) {
	return agentvisor.Login{}, agentvisor.ErrUnsupported
}

func (f *fakeVisor) HarnessFiles(context.Context, string) ([]agentvisor.HomeFile, error) {
	return []agentvisor.HomeFile{
		{Key: "login", Kind: "link", Shared: true, Login: true, Locked: true, UserPath: "/home/u/.claude/.credentials.json", HomePath: "/visor/harness/claude/.credentials.json"},
		{Key: "settings_prefs", Kind: "keys", Format: "json", UserPath: "/home/u/.claude/settings.json", HomePath: "/visor/harness/claude/settings.json"},
	}, nil
}

func (f *fakeVisor) ShareHarnessFile(context.Context, string, string) (agentvisor.HomeFile, error) {
	return agentvisor.HomeFile{}, agentvisor.ErrUnsupported
}

func (f *fakeVisor) OwnHarnessFile(context.Context, string, string, agentvisor.OwnStart) (agentvisor.HomeFile, error) {
	return agentvisor.HomeFile{}, agentvisor.ErrUnsupported
}

func (f *fakeVisor) LogoutHarness(context.Context, string) error { return agentvisor.ErrUnsupported }

func (f *fakeVisor) HarnessAccount(context.Context, string) (agentvisor.Account, error) {
	reset := time.Date(2026, 12, 4, 15, 0, 0, 0, time.UTC)
	return agentvisor.Account{ID: "claude-0123456789abcdef0123", Harness: "claude", Login: agentwire.LoginSubscription, Plan: "max",
		ReadAt: time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC),
		Limits: &agentvisor.Limits{Windows: []agentvisor.LimitWindow{
			{Key: "five_hour", UsedPercent: 42, ResetsAt: reset},
			{Key: "weekly", Scope: "opus", Below: 75},
		}}}, nil
}

func (f *fakeVisor) SessionAccount(_ context.Context, id string) (agentvisor.Account, error) {
	if _, err := f.Session(context.Background(), id); err != nil {
		return agentvisor.Account{}, err
	}
	return agentvisor.Account{ID: "claude-fedcba9876543210fedc", Harness: "claude", Login: agentwire.LoginToken}, nil
}

func (f *fakeVisor) SessionUsage(_ context.Context, id string) (agentvisor.SessionUsage, error) {
	if _, err := f.Session(context.Background(), id); err != nil {
		return agentvisor.SessionUsage{}, err
	}
	return agentvisor.SessionUsage{
		Session: id, Seq: 48,
		Total: agentvisor.Usage{Input: 1200, Output: 340, CacheRead: 9000, CacheCreation: 700, CacheCreation5m: 200, CacheCreation1h: 400, Reasoning: 120},
		Models: []agentvisor.Usage{
			{Model: "claude-haiku-4-5", Input: 200, Output: 40, CacheRead: 1000, CacheCreation: 100, CacheCreation5m: 100},
			{Model: "claude-sonnet-4-5", Input: 1000, Output: 300, CacheRead: 8000, CacheCreation: 600, CacheCreation5m: 100, CacheCreation1h: 400, Reasoning: 120},
		},
		Tools:   []agentvisor.Usage{{ParentToolUseID: "toolu_01", Model: "claude-haiku-4-5", Input: 200, Output: 40, CacheRead: 1000, CacheCreation: 100, CacheCreation5m: 100}},
		Pending: agentvisor.Usage{Input: 30, Output: 5},
	}, nil
}

func (f *fakeVisor) SessionSpans(_ context.Context, id string, sf agentvisor.SpanFilter) (agentvisor.SessionSpans, error) {
	if _, err := f.Session(context.Background(), id); err != nil {
		return agentvisor.SessionSpans{}, err
	}
	at := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	sp := agentvisor.SessionSpans{Session: id, Seq: 48, Open: []agentvisor.Span{
		{ID: id + ":request:perm_2", Type: agentvisor.SpanRequest, Start: at.Add(20 * time.Second), Turn: 2, Tool: "Bash", RequestKind: "permission"},
	}}
	for _, s := range []agentvisor.Span{
		{ID: id + ":model:40", Type: agentvisor.SpanModel, Start: at, End: at.Add(2 * time.Second), Turn: 1, Status: agentvisor.SpanCompleted, Seq: 42},
		{ID: id + ":tool:toolu_01", Type: agentvisor.SpanTool, Start: at.Add(2100 * time.Millisecond), End: at.Add(9 * time.Second), Turn: 1, Tool: "Bash", ToolKind: "exec", ToolID: "toolu_01", Status: agentvisor.SpanFailed, Seq: 44},
		{ID: id + ":request:perm_1", Type: agentvisor.SpanRequest, Start: at.Add(10 * time.Second), End: at.Add(25 * time.Second), Turn: 1, RequestKind: "question", Status: agentvisor.SpanCompleted, Seq: 47},
	} {
		if s.Seq > sf.After {
			sp.Spans = append(sp.Spans, s)
		}
	}
	return sp, nil
}

func (f *fakeVisor) HarnessModels(context.Context, string) ([]agentvisor.Model, error) {
	return []agentvisor.Model{
		{ID: "opus", Name: "Opus", Default: true, Efforts: []string{"low", "medium", "high"}},
		{ID: "haiku", Name: "Haiku"},
	}, nil
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func TestGolden(t *testing.T) {
	t.Parallel()
	for name, args := range map[string][]string{
		"ls.txt":                  {"ls"},
		"ls.json":                 {"--json", "ls"},
		"ls_all.txt":              {"ls", "--all"},
		"session_ls.txt":          {"session", "ls"},
		"session_ls.json":         {"session", "ls", "--json"},
		"session_ls_all.txt":      {"session", "ls", "--all"},
		"session_show.txt":        {"session", "show", "ses_b"},
		"workdir_ls.txt":          {"workdir", "ls"},
		"project_show.txt":        {"project", "show", "prj_notes"},
		"status.txt":              {"status"},
		"harness_ls.txt":          {"harness", "ls"},
		"harness_ls.json":         {"--json", "harness", "ls"},
		"harness_show.txt":        {"harness", "show", "claude"},
		"harness_models.txt":      {"harness", "models", "claude"},
		"harness_account.txt":     {"harness", "account", "claude"},
		"session_account.txt":     {"session", "account", "ses_b"},
		"session_usage.txt":       {"session", "usage", "ses_b"},
		"session_spans.txt":       {"session", "spans", "ses_b"},
		"session_spans_after.txt": {"session", "spans", "ses_b", "--after", "44"},
		"harness_login.txt":       {"harness", "login", "codex"},
		"harness_files.txt":       {"harness", "files", "claude"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out, err := runFake(t, args...)
			if err != nil {
				out += "error: " + err.Error() + "\n"
			}
			golden(t, name, out)
		})
	}
}

func TestSocketFromFlags(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		opts Options
		args []string
		want string
	}{
		"default home":   {Options{Home: "/h"}, nil, "/h/visor.sock"},
		"default socket": {Options{Home: "/h", Socket: "/s.sock"}, nil, "/s.sock"},
		"home flag":      {Options{Home: "/h", Socket: "/s.sock"}, []string{"--home", "/x"}, "/x/visor.sock"},
		"socket flag":    {Options{Home: "/h"}, []string{"--home", "/x", "--socket", "/y.sock"}, "/y.sock"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var got string
			tc.opts.Stdout, tc.opts.Stderr = &bytes.Buffer{}, &bytes.Buffer{}
			tc.opts.Dial = func(_ context.Context, socket string) (Visor, error) {
				got = socket
				return newFakeVisor(), nil
			}
			args := append(append([]string{"agent-visor"}, tc.args...), "project", "ls")
			if err := Command(tc.opts).Run(t.Context(), args); err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("socket %q, want %q", got, tc.want)
			}
		})
	}
}

func TestMountUnderProduct(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	root := Command(Options{Name: "visor", Home: "/h", Stdout: &out, Stderr: &out, Dial: func(context.Context, string) (Visor, error) {
		return nil, os.ErrNotExist
	}})
	err := root.Run(t.Context(), []string{"visor", "status"})
	if err == nil || !strings.Contains(err.Error(), `"visor serve"`) {
		t.Fatalf("status with no visor: %v", err)
	}
}

func TestUpgradeCommand(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	f := newFakeVisor()
	root := Command(Options{Name: "visor", Home: "/h", Build: "v2.0.0", Stdout: &out, Stderr: &out, Dial: func(context.Context, string) (Visor, error) {
		return f, nil
	}})
	if err := root.Run(t.Context(), []string{"visor", "upgrade"}); err != nil {
		t.Fatal(err)
	}
	exe, _ := os.Executable() //nolint:errcheck // an empty path fails the check below
	if f.upgrade.Binary != exe || f.upgrade.Build != "v2.0.0" || f.upgrade.Protocol != agentvisor.Protocol {
		t.Fatalf("upgrade spec: %+v", f.upgrade)
	}
	if !strings.Contains(out.String(), "upgrades to v2.0.0") {
		t.Fatalf("output: %q", out.String())
	}
}

func TestParseEnvHidesValues(t *testing.T) {
	t.Parallel()
	_, err := parseEnv([]string{"A=1", "s3cr3t"})
	if err == nil || strings.Contains(err.Error(), "s3cr3t") {
		t.Fatalf("parse env error: %v", err)
	}
}

// runFake runs the command tree against the fake visor.
func runFake(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	cmd := Command(Options{
		Home: "/visor", Build: "test", Stdout: &out, Stderr: &errOut,
		Dial: func(context.Context, string) (Visor, error) { return newFakeVisor(), nil },
	})
	err := cmd.Run(t.Context(), append([]string{"agent-visor"}, args...))
	return out.String(), err
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.MkdirAll("testdata", 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden file (run with -update): %v", err)
	}
	if got != string(want) {
		t.Fatalf("%s differs:\n--- got\n%s--- want\n%s", name, got, want)
	}
}

func newFakeVisor() *fakeVisor {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	return &fakeVisor{
		projects: []agentvisor.Project{
			{ID: "prj_app", Name: "app", Path: "/src/app", Git: true, CreatedAt: at},
			{ID: "prj_notes", Name: "notes", Path: "/src/notes", CreatedAt: at},
		},
		workdirs: []agentvisor.Workdir{
			{ID: "wd_main", Project: "prj_app", Kind: agentvisor.WorkdirMain, Path: "/src/app", Branch: "main", State: agentvisor.WorkdirActive, PortBase: 41000, CreatedAt: at, UpdatedAt: at},
			{ID: "wd_feat", Project: "prj_app", Key: "feat", Kind: agentvisor.WorkdirWorktree, Path: "/visor/worktrees/app/feat", Branch: "feat-x", Base: "main", State: agentvisor.WorkdirActive, PortBase: 41010, CreatedAt: at, UpdatedAt: at},
			{ID: "wd_old", Project: "prj_app", Key: "old", Kind: agentvisor.WorkdirWorktree, Path: "/visor/worktrees/app/old", Branch: "old", State: agentvisor.WorkdirArchived, PortBase: 41020, CreatedAt: at, UpdatedAt: at},
			{ID: "wd_notes", Project: "prj_notes", Kind: agentvisor.WorkdirFolder, Path: "/src/notes", State: agentvisor.WorkdirActive, PortBase: 41030, CreatedAt: at, UpdatedAt: at},
		},
		sessions: []agentvisor.Session{
			{ID: "ses_a", Project: "prj_app", Workdir: "wd_main", Kind: agentvisor.KindWire, Role: agentvisor.RoleAgent, Title: "Fix the flaky test", Harness: "claude", Model: "opus", WorkingDir: "/src/app", State: agentvisor.StateIdle, VendorID: "v-a", Labels: map[string]string{"app.run": "r1"}, EnvKeys: []string{"API_TOKEN"}, Seq: 12, Turns: 3, CreatedAt: at, UpdatedAt: at},
			{ID: "ses_b", Project: "prj_app", Workdir: "wd_feat", Kind: agentvisor.KindWire, Role: agentvisor.RoleAgent, Harness: "codex", WorkingDir: "/visor/worktrees/app/feat", State: agentvisor.StateWaiting, Pending: []agentvisor.Request{{ID: "p1", Tool: "Bash", Question: "Run it?"}}, Seq: 20, Turns: 1, CreatedAt: at, UpdatedAt: at},
			{ID: "ses_c", Project: "prj_app", Workdir: "wd_main", Kind: agentvisor.KindPTY, Role: agentvisor.RoleShell, WorkingDir: "/src/app", State: agentvisor.StateRunning, PID: 4242, Seq: 21, CreatedAt: at, UpdatedAt: at},
			{ID: "ses_d", Project: "prj_notes", Workdir: "wd_notes", Kind: agentvisor.KindWire, Role: agentvisor.RoleAgent, Harness: "claude", WorkingDir: "/src/notes", State: agentvisor.StateExited, Seq: 30, Turns: 2, CreatedAt: at, UpdatedAt: at},
		},
	}
}

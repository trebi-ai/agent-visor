package harness

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	agentwire "github.com/trebi-ai/agent-wire"
)

func TestHomeShared(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	ctx := t.Context()
	writeFile(t, filepath.Join(r.user, ".claude/skills/a/SKILL.md"), "a")
	writeFile(t, filepath.Join(r.user, ".claude/.credentials.json"), `{"t":1}`)
	writeFile(t, filepath.Join(r.user, ".claude/settings.json"), `{"model":"m","hooks":{"Stop":[]},"statusLine":"s"}`)
	writeFile(t, filepath.Join(r.user, ".claude.json"), `{"oauthAccount":{"id":"x"},"theme":"dark","projects":{"p":1}}`)
	home := filepath.Join(r.home, "harness", "claude")
	// A login of the visor waits in .own while the user login is shared.
	writeFile(t, filepath.Join(home, ".credentials.json"), `{"own":1}`)

	l, err := r.m.Launch(ctx, "claude")
	if err != nil {
		t.Fatal(err)
	}
	if l.Home != home || l.Env["FAKEH_HOME"] != home {
		t.Fatalf("launch: %+v", l)
	}
	if got := linkTarget(t, filepath.Join(home, "skills")); got != filepath.Join(r.user, ".claude/skills") {
		t.Fatalf("skills link: %q", got)
	}
	if got := linkTarget(t, filepath.Join(home, ".credentials.json")); got != filepath.Join(r.user, ".claude/.credentials.json") {
		t.Fatalf("login link: %q", got)
	}
	settings := readJSON(t, filepath.Join(home, "settings.json"))
	if settings["model"] != "m" || settings["hooks"] != nil || settings["statusLine"] != "s" {
		t.Fatalf("settings: %v", settings)
	}
	cj := readJSON(t, filepath.Join(home, ".claude.json"))
	servers, _ := cj["mcpServers"].(map[string]any)
	if cj["oauthAccount"] == nil || cj["theme"] != "dark" || cj["projects"] != nil || cj["hasCompletedOnboarding"] != true || cj["chrome"] != false || servers["tool"] == nil {
		t.Fatalf(".claude.json: %v", cj)
	}
	if b, err := os.ReadFile(filepath.Join(home, "product.json")); err != nil || string(b) != `{"p":1}` {
		t.Fatalf("product file: %q %v", b, err)
	}

	// The separate login gets its own login back.
	if _, err := r.m.SetAuthMode(ctx, "claude", AuthSeparate); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(home, ".credentials.json")); err != nil || string(b) != `{"own":1}` || linkTarget(t, filepath.Join(home, ".credentials.json")) != "" {
		t.Fatalf("own login: %q %v", b, err)
	}
	if got := linkTarget(t, filepath.Join(home, "skills")); got == "" {
		t.Fatal("a separate login drops the shared skills")
	}

	// A harness with no home layout uses the user home.
	l, err = r.m.Launch(ctx, "fakeh")
	if err != nil || l.Home != "" {
		t.Fatalf("fakeh: %+v %v", l, err)
	}
}

func TestTrustDir(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	ctx := t.Context()
	if _, err := r.m.Launch(ctx, "claude"); err != nil {
		t.Fatal(err)
	}
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if err := r.m.TrustDir("claude", link); err != nil {
		t.Fatal(err)
	}
	if err := r.m.TrustDir("fakeh", link); err != nil {
		t.Fatal(err)
	}
	cj := readJSON(t, filepath.Join(r.home, "harness", "claude", ".claude.json"))
	projects, _ := cj["projects"].(map[string]any)
	realDir, _ := filepath.EvalSymlinks(real)
	for _, d := range []string{link, realDir} {
		p, _ := projects[d].(map[string]any)
		if p["hasTrustDialogAccepted"] != true {
			t.Fatalf("%s not trusted: %v", d, projects)
		}
	}
	if cj["hasCompletedOnboarding"] != true {
		t.Fatalf("the other keys: %v", cj)
	}
	// A new launch keeps the trust marks.
	if _, err := r.m.Launch(ctx, "claude"); err != nil {
		t.Fatal(err)
	}
	if cj = readJSON(t, filepath.Join(r.home, "harness", "claude", ".claude.json")); cj["projects"] == nil {
		t.Fatalf("launch dropped the trust: %v", cj)
	}
}

func TestHomeFiles(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	ctx := t.Context()
	writeFile(t, filepath.Join(r.user, ".claude/settings.local.json"), `{"a":1}`)
	writeFile(t, filepath.Join(r.user, ".claude/settings.json"), `{"model":"m","hooks":{}}`)
	home := filepath.Join(r.home, "harness", "claude")
	if _, err := r.m.Launch(ctx, "claude"); err != nil {
		t.Fatal(err)
	}
	rows, err := r.m.Files(ctx, "claude")
	if err != nil {
		t.Fatal(err)
	}
	byKey := map[string]HomeFile{}
	for _, f := range rows {
		byKey[f.Key] = f
	}
	if f := byKey["hooks"]; f.Shared || !f.Locked {
		t.Fatalf("hooks row: %+v", f)
	}
	if f := byKey["login"]; !f.Shared || !f.Locked {
		t.Fatalf("login row: %+v", f)
	}
	if f := byKey["settings_local"]; !f.Shared || !f.UserExists || f.UserModAt == nil {
		t.Fatalf("settings_local row: %+v", f)
	}
	if _, err := r.m.OwnFile(ctx, "claude", "hooks", OwnFromUser); !errors.Is(err, ErrState) {
		t.Fatalf("own a locked file: %v", err)
	}
	if _, err := r.m.OwnFile(ctx, "nope", "hooks", OwnFromUser); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown harness: %v", err)
	}

	f, err := r.m.OwnFile(ctx, "claude", "settings_local", OwnFromUser)
	if err != nil || f.Shared || f.OwnSince == nil {
		t.Fatalf("own: %+v %v", f, err)
	}
	path := filepath.Join(home, "settings.local.json")
	if linkTarget(t, path) != "" {
		t.Fatal("the own copy is a link")
	}
	c, err := r.m.ReadFile(ctx, "claude", "settings_local", "")
	if err != nil || c.Side != SideHome || c.Content != `{"a":1}` {
		t.Fatalf("read: %+v %v", c, err)
	}
	if _, err := r.m.WriteFile(ctx, "claude", "settings_local", `{"a":`, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad JSON: %v", err)
	}
	if _, err := r.m.WriteFile(ctx, "claude", "settings_local", `{"a":2}`, "stale"); !errors.Is(err, ErrStale) {
		t.Fatalf("stale write: %v", err)
	}
	w, err := r.m.WriteFile(ctx, "claude", "settings_local", `{"a":2}`, c.ETag)
	if err != nil || w.ETag == c.ETag {
		t.Fatalf("write: %+v %v", w, err)
	}
	// A rebuild keeps the own copy.
	if _, err := r.m.Launch(ctx, "claude"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != `{"a":2}` {
		t.Fatalf("rebuild: %q", b)
	}

	f, err = r.m.ShareFile(ctx, "claude", "settings_local")
	if err != nil || !f.Shared || f.BackupUntil == nil {
		t.Fatalf("share: %+v %v", f, err)
	}
	if linkTarget(t, path) != filepath.Join(r.user, ".claude/settings.local.json") {
		t.Fatal("no link after share")
	}
	if _, err := r.m.WriteFile(ctx, "claude", "settings_local", `{}`, ""); !errors.Is(err, ErrState) {
		t.Fatalf("write a shared file: %v", err)
	}
	if _, err := r.m.OwnFile(ctx, "claude", "settings_local", OwnFromBackup); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != `{"a":2}` {
		t.Fatalf("from backup: %q", b)
	}

	// A keys entry: the own copy keeps the keys and stops the copy.
	if _, err := r.m.OwnFile(ctx, "claude", "settings_prefs", OwnFromUser); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(r.user, ".claude/settings.json"), `{"model":"new"}`)
	if _, err := r.m.Launch(ctx, "claude"); err != nil {
		t.Fatal(err)
	}
	if s := readJSON(t, filepath.Join(home, "settings.json")); s["model"] != "m" {
		t.Fatalf("own keys: %v", s)
	}
}

func TestHomeBlocked(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	ctx := t.Context()
	writeFile(t, filepath.Join(r.user, ".claude/CLAUDE.md"), "user")
	writeFile(t, filepath.Join(r.home, "harness/claude/CLAUDE.md"), "real")
	if _, err := r.m.Launch(ctx, "claude"); err != nil {
		t.Fatal(err)
	}
	rows, err := r.m.Files(ctx, "claude")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range rows {
		if f.Key == "user_memory" && !f.Blocked {
			t.Fatalf("not blocked: %+v", f)
		}
	}
}

// TestBuildKeyFileSkipsForeignModel covers a separate Codex home and the
// home of a Codex variant. They copy the model of the user only when the
// config of the user names OpenAI or no service.
func TestBuildKeyFileSkipsForeignModel(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	o := r.m.o
	o.Names = []string{"codex"}
	o.Variants = func() map[string]string { return map[string]string{"codex-alt": "codex"} }
	m := New(r.home, r.m.st, r.wire, o)
	t.Cleanup(func() { _ = m.Close(context.Background()) }) // test cleanup
	ctx := t.Context()
	names := []string{"codex", "codex-alt"}
	for _, name := range names {
		if _, err := m.SetAuthMode(ctx, name, AuthSeparate); err != nil {
			t.Fatal(err)
		}
	}
	// The home of an earlier build holds a copy of the model of ZAI.
	stale := "model = \"glm-5.4\"\n\n[models]\ndefault = \"glm-5.4\"\n"
	zai := "model_provider = \"ZAI\"\nmodel = \"glm-5.4\"\npermission_mode = \"read-only\"\n\n[models]\ndefault = \"glm-5.4\"\n\n[model_providers.ZAI]\nname = \"ZAI\"\n"
	for _, tc := range []struct{ name, user, model, def string }{
		{"ZAI", zai, "", ""},
		{"openai", "model_provider = \"openai\"\nmodel = \"gpt-5.5\"\npermission_mode = \"read-only\"\n\n[models]\ndefault = \"gpt-5.5\"\n", `"gpt-5.5"`, `"gpt-5.5"`},
		{"no service", "model = \"gpt-5.5\"\npermission_mode = \"read-only\"\n\n[models]\ndefault = \"gpt-5.5\"\n", `"gpt-5.5"`, `"gpt-5.5"`},
	} {
		for _, name := range names {
			writeFile(t, filepath.Join(r.home, "harness", name, "config.toml"), stale)
		}
		writeFile(t, filepath.Join(r.user, ".codex/config.toml"), tc.user)
		for _, name := range names {
			l, err := m.Launch(ctx, name)
			if err != nil {
				t.Fatal(err)
			}
			keys := configKeys(t, filepath.Join(l.Home, "config.toml"))
			if keys["model"] != tc.model || keys["models.default"] != tc.def {
				t.Errorf("%s, %s: model %q and default %q, want %q and %q", tc.name, name, keys["model"], keys["models.default"], tc.model, tc.def)
			}
			if keys["permission_mode"] != `"read-only"` {
				t.Errorf("%s, %s: permission_mode %q", tc.name, name, keys["permission_mode"])
			}
			if keys["model_provider"] != "" || keys["model_providers.ZAI.name"] != "" {
				t.Errorf("%s, %s: the service came along: %v", tc.name, name, keys)
			}
		}
	}

	// A rebuild drops the model of an earlier copy. From empty, the own copy
	// loses the keys that the entry copies.
	home := filepath.Join(r.home, "harness", "codex", "config.toml")
	writeFile(t, filepath.Join(r.user, ".codex/config.toml"), zai)
	if _, err := m.Launch(ctx, "codex"); err != nil {
		t.Fatal(err)
	}
	if keys := configKeys(t, home); keys["model"] != "" || keys["permission_mode"] != `"read-only"` {
		t.Fatalf("rebuild: %v", keys)
	}
	if _, err := m.OwnFile(ctx, "codex", "config_prefs", OwnFromEmpty); err != nil {
		t.Fatal(err)
	}
	if keys := configKeys(t, home); keys["permission_mode"] != "" || keys["model"] != "" {
		t.Errorf("own from empty: %v", keys)
	}
}

// TestNamePolicyKeys covers the keys of a name policy. They win over the
// keys that the shared entry copies from the user file, and each build
// reads the policy again.
func TestNamePolicyKeys(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	variants := map[string]string{}
	model := "glm-5.4"
	m := withOptions(t, r, func(o *Options) {
		o.Names, o.Variants = []string{"codex"}, func() map[string]string { return variants }
		o.Policy.Name = func(name string) NamePolicy {
			if name != "codex-alt" {
				return NamePolicy{}
			}
			return NamePolicy{Keys: []agentwire.HomeKey{
				{File: "config.toml", Key: "model", Value: model},
				{File: "config.toml", Key: "model_providers.service.base_url", Value: "https://service.example.test/v1"},
			}}
		}
	})
	ctx := t.Context()
	// The config of the user names no service, so the shared entry copies its model.
	writeFile(t, filepath.Join(r.user, ".codex/config.toml"), "model = \"gpt-5.5\"\n\n[models]\ndefault = \"gpt-5.5\"\n")
	if _, err := m.SetAuthMode(ctx, "codex", AuthSeparate); err != nil {
		t.Fatal(err)
	}
	// A variant made after the start gets its policy.
	if _, err := m.SetAuthMode(ctx, "codex-alt", AuthSeparate); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a variant that the manager does not know: %v", err)
	}
	variants["codex-alt"] = "codex"
	if _, err := m.SetAuthMode(ctx, "codex-alt", AuthSeparate); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(r.home, "harness", "codex-alt", "config.toml")
	if _, err := m.Launch(ctx, "codex-alt"); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"model": `"glm-5.4"`, "models.default": `"gpt-5.5"`,
		"model_providers.service.base_url": `"https://service.example.test/v1"`,
	}
	if got := configKeys(t, home); !reflect.DeepEqual(got, want) {
		t.Fatalf("config.toml: %v", got)
	}
	// Each build reads the policy again.
	model = "glm-5.5"
	if _, err := m.Launch(ctx, "codex-alt"); err != nil {
		t.Fatal(err)
	}
	if got := configKeys(t, home); got["model"] != `"glm-5.5"` {
		t.Fatalf("a new policy: %v", got)
	}
	// The base harness stays on the model of the user.
	if _, err := m.Launch(ctx, "codex"); err != nil {
		t.Fatal(err)
	}
	if got := configKeys(t, filepath.Join(r.home, "harness", "codex", "config.toml")); got["model"] != `"gpt-5.5"` || got["model_providers.service.base_url"] != "" {
		t.Fatalf("the base harness: %v", got)
	}
}

// TestNamePolicyDrop covers the drops of a name policy. A dropped key
// leaves the home file, also when only an earlier build wrote it. Each
// other key stays.
func TestNamePolicyDrop(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	m := withOptions(t, r, func(o *Options) {
		o.Names = []string{"claude", "codex"}
		o.Variants = func() map[string]string { return map[string]string{"claude-alt": "claude", "codex-alt": "codex"} }
		o.Policy.Name = func(name string) NamePolicy {
			switch name {
			case "claude-alt":
				return NamePolicy{Drop: map[string][]string{"settings.json": {"permissions", "env"}}}
			case "codex-alt":
				return NamePolicy{Drop: map[string][]string{"config.toml": {"models.default", "model_providers.openai.base_url"}}}
			}
			return NamePolicy{}
		}
	})
	ctx := t.Context()
	if _, err := m.SetAuthMode(ctx, "codex-alt", AuthSeparate); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(r.user, ".claude/settings.json"), `{"model":"m","permissions":{"allow":["Read"]},"statusLine":"s"}`)
	writeFile(t, filepath.Join(r.user, ".codex/config.toml"), "model = \"gpt-5.5\"\npermission_mode = \"read-only\"\n\n[models]\ndefault = \"gpt-5.5\"\n")
	// The home of an earlier build holds keys that the user file does not have.
	writeFile(t, filepath.Join(r.home, "harness", "claude-alt", "settings.json"), `{"env":{"A":"1"},"stale":true}`)
	writeFile(t, filepath.Join(r.home, "harness", "codex-alt", "config.toml"), "approval_policy = \"on-request\"\n\n[model_providers.openai]\nbase_url = \"https://old.example.test/v1\"\nwire_api = \"responses\"\n")
	for _, name := range []string{"claude-alt", "codex-alt"} {
		if _, err := m.Launch(ctx, name); err != nil {
			t.Fatal(err)
		}
	}
	home := filepath.Join(r.home, "harness", "claude-alt", "settings.json")
	want := map[string]any{"model": "m", "statusLine": "s", "stale": true}
	if got := readJSON(t, home); !reflect.DeepEqual(got, want) {
		t.Fatalf("settings.json: %v", got)
	}
	home = filepath.Join(r.home, "harness", "codex-alt", "config.toml")
	wantTOML := map[string]string{
		"model": `"gpt-5.5"`, "permission_mode": `"read-only"`, "approval_policy": `"on-request"`,
		"model_providers.openai.wire_api": `"responses"`,
	}
	if got := configKeys(t, home); !reflect.DeepEqual(got, wantTOML) {
		t.Fatalf("config.toml: %v", got)
	}
}

// TestNamePolicyShare covers the share of a name policy. A pi variant that
// does not share models.json loses the link of an earlier build. The visor
// makes no copy of a file that is not shared: the real file comes from the
// product files.
func TestNamePolicyShare(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	var unshared, product atomic.Bool
	m := withOptions(t, r, func(o *Options) {
		o.Names = []string{"pi"}
		o.Variants = func() map[string]string { return map[string]string{"pi-alt": "pi"} }
		o.Policy.Name = func(name string) NamePolicy {
			if name == "pi-alt" && unshared.Load() {
				return NamePolicy{Share: map[string]bool{"models": false}}
			}
			return NamePolicy{}
		}
		o.Policy.Files = func(name, _ string) map[string][]byte {
			if name == "pi-alt" && product.Load() {
				return map[string][]byte{"models.json": []byte(`{"variant":1}`)}
			}
			return nil
		}
	})
	ctx := t.Context()
	user := filepath.Join(r.user, ".pi/agent/models.json")
	writeFile(t, user, `{"user":1}`)
	models := filepath.Join(r.home, "harness", "pi-alt", "models.json")
	if _, err := m.Launch(ctx, "pi-alt"); err != nil {
		t.Fatal(err)
	}
	if got := linkTarget(t, models); got != user {
		t.Fatalf("the first build does not share the user file: %q", got)
	}

	// The policy of the name ends the share. The link of the earlier build goes.
	unshared.Store(true)
	if _, err := m.Launch(ctx, "pi-alt"); err != nil {
		t.Fatal(err)
	}
	if got := linkTarget(t, models); got != "" {
		t.Fatalf("the link stays: %q", got)
	}
	rows, err := m.Files(ctx, "pi-alt")
	if err != nil {
		t.Fatal(err)
	}
	shared := true
	for _, f := range rows {
		if f.Key == "models" {
			shared = f.Shared
		}
	}
	c, err := m.ReadFile(ctx, "pi-alt", "models", "")
	if shared || err != nil || c.Side != SideHome || c.Content != "" {
		t.Fatalf("models after the policy of the name: shared %v, read %+v %v", shared, c, err)
	}

	// The product gives the variant its own models.json. It is a real file.
	product.Store(true)
	if _, err := m.Launch(ctx, "pi-alt"); err != nil {
		t.Fatal(err)
	}
	if got := linkTarget(t, models); got != "" {
		t.Fatalf("a link, not a real file: %q", got)
	}
	if b, err := os.ReadFile(models); err != nil || string(b) != `{"variant":1}` {
		t.Fatalf("models.json: %q %v", b, err)
	}
	// The base harness keeps the share of the user file.
	if _, err := m.Launch(ctx, "pi"); err != nil {
		t.Fatal(err)
	}
	if got := linkTarget(t, filepath.Join(r.home, "harness", "pi", "models.json")); got != user {
		t.Fatalf("the base harness: %q", got)
	}
}

// TestNamePolicyShareOrder covers the order of the share rules. The auth
// mode and the hooks policy fix their share first. Then the own copy of
// the user wins, then the policy of the name, then the share policy by
// name and by base, then the default of the file.
func TestNamePolicyShareOrder(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	m := withOptions(t, r, func(o *Options) {
		o.Names = []string{"pi", "claude"}
		o.Variants = func() map[string]string { return map[string]string{"pi-alt": "pi", "claude-alt": "claude"} }
		o.Policy.Share = map[string]map[string]bool{"pi": {"skills": false}, "pi-alt": {"prompts": false, "themes": false}}
		o.Policy.Name = func(name string) NamePolicy {
			switch name {
			case "pi-alt":
				return NamePolicy{Share: map[string]bool{"themes": true, "models": true, "login": false}}
			case "claude-alt":
				return NamePolicy{Share: map[string]bool{"hooks": true}}
			}
			return NamePolicy{}
		}
	})
	ctx := t.Context()
	for _, p := range []string{"skills/a", "prompts/b", "themes/c"} {
		writeFile(t, filepath.Join(r.user, ".pi/agent", p), "x")
	}
	writeFile(t, filepath.Join(r.user, ".pi/agent/models.json"), `{"user":1}`)
	writeFile(t, filepath.Join(r.user, ".pi/agent/auth.json"), `{"t":1}`)
	writeFile(t, filepath.Join(r.user, ".claude/settings.json"), `{"model":"m","hooks":{"Stop":[]}}`)
	launch := func(name string) map[string]HomeFile {
		l, err := m.Launch(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		if l.Home != m.separateHome(name) {
			t.Fatalf("%s: home %q", name, l.Home)
		}
		rows, err := m.Files(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		byKey := map[string]HomeFile{}
		for _, f := range rows {
			byKey[f.Key] = f
		}
		return byKey
	}
	byKey := launch("pi-alt")
	for key, want := range map[string]bool{"skills": false, "prompts": false, "themes": true, "models": true, "login": true} {
		if byKey[key].Shared != want {
			t.Errorf("%s of pi-alt shared %v, want %v", key, byKey[key].Shared, want)
		}
	}
	home := filepath.Join(r.home, "harness", "pi-alt")
	if linkTarget(t, filepath.Join(home, "themes")) == "" || linkTarget(t, filepath.Join(home, "auth.json")) == "" {
		t.Error("the policy of the name and the shared login make no link")
	}

	// The own copy of the user wins over the policy of the name.
	if _, err := m.OwnFile(ctx, "pi-alt", "models", OwnFromUser); err != nil {
		t.Fatal(err)
	}
	byKey = launch("pi-alt")
	if byKey["models"].Shared || linkTarget(t, filepath.Join(home, "models.json")) != "" {
		t.Errorf("models after an own copy: %+v", byKey["models"])
	}

	// The hooks policy fixes the share of the hooks.
	byKey = launch("claude-alt")
	if byKey["hooks"].Shared || !byKey["hooks"].Locked {
		t.Errorf("hooks of claude-alt: %+v", byKey["hooks"])
	}
	if s := readJSON(t, filepath.Join(r.home, "harness", "claude-alt", "settings.json")); s["hooks"] != nil || s["model"] != "m" {
		t.Errorf("settings.json of claude-alt: %v", s)
	}

	// The base harness stays on the share policy only.
	byKey = launch("pi")
	for key, want := range map[string]bool{"skills": false, "prompts": true, "themes": true} {
		if byKey[key].Shared != want {
			t.Errorf("%s of pi shared %v, want %v", key, byKey[key].Shared, want)
		}
	}
}

// TestHomeShareOff covers the end of a share. The links and the keys of an
// earlier build go. The own copy of the user and the login stay.
func TestHomeShareOff(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	var off atomic.Bool
	m := withOptions(t, r, func(o *Options) {
		o.Policy.MCPServers = nil
		o.Policy.Name = func(string) NamePolicy {
			if !off.Load() {
				return NamePolicy{}
			}
			return NamePolicy{Share: map[string]bool{"skills": false, "user_memory": false, "settings_prefs": false, "status_line": false, "mcp_servers": false, "plugin_enablement": false}}
		}
	})
	ctx := t.Context()
	writeFile(t, filepath.Join(r.user, ".claude/skills/a/SKILL.md"), "a")
	writeFile(t, filepath.Join(r.user, ".claude/CLAUDE.md"), "memory")
	writeFile(t, filepath.Join(r.user, ".claude/settings.json"), `{"model":"m","statusLine":"s","enabledPlugins":{"p":true}}`)
	writeFile(t, filepath.Join(r.user, ".claude.json"), `{"oauthAccount":{"id":"x"},"theme":"dark","mcpServers":{"s":{"command":"c"}}}`)
	home := filepath.Join(r.home, "harness", "claude")
	if _, err := m.Launch(ctx, "claude"); err != nil {
		t.Fatal(err)
	}
	if s := readJSON(t, filepath.Join(home, "settings.json")); s["model"] != "m" || s["enabledPlugins"] == nil {
		t.Fatalf("settings.json of the first build: %v", s)
	}
	if _, err := m.OwnFile(ctx, "claude", "status_line", OwnFromUser); err != nil {
		t.Fatal(err)
	}

	off.Store(true)
	if _, err := m.Launch(ctx, "claude"); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"skills", "CLAUDE.md"} {
		if _, err := os.Lstat(filepath.Join(home, rel)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s stays: %v", rel, err)
		}
	}
	if got, want := readJSON(t, filepath.Join(home, "settings.json")), map[string]any{"statusLine": "s"}; !reflect.DeepEqual(got, want) {
		t.Errorf("settings.json: %v, want %v", got, want)
	}
	if cj := readJSON(t, filepath.Join(home, ".claude.json")); cj["mcpServers"] != nil || cj["theme"] != "dark" || cj["oauthAccount"] == nil {
		t.Errorf(".claude.json: %v", cj)
	}
}

// TestHomeOldSkillLinks covers the skill folder of an earlier build. Its
// links go, a real folder stays, and a folder that is a link is not
// followed.
func TestHomeOldSkillLinks(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		share  bool
		linked bool // the folder is a link to the old skills
		system bool // the folder holds a real skill
		want   string
	}{
		{name: "links", want: "none"},
		{name: "links, shared", share: true, want: "user"},
		{name: "real skill", system: true, want: "real"},
		{name: "linked folder", linked: true, want: "none"},
		{name: "linked folder, shared", share: true, linked: true, want: "user"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			m := withOptions(t, r, func(o *Options) {
				o.Policy.Name = func(string) NamePolicy { return NamePolicy{Share: map[string]bool{"skills": tc.share}} }
			})
			user := filepath.Join(r.user, ".claude/skills")
			writeFile(t, filepath.Join(user, "u/SKILL.md"), "u")
			old := t.TempDir()
			writeFile(t, filepath.Join(old, "one/SKILL.md"), "one")
			if err := os.Symlink(filepath.Join(old, "one"), filepath.Join(old, "two")); err != nil {
				t.Fatal(err)
			}
			home := filepath.Join(r.home, "harness", "claude")
			skills := filepath.Join(home, "skills")
			links := map[string]string{filepath.Join(skills, "one"): filepath.Join(old, "one"), filepath.Join(home, "skill", "one"): filepath.Join(old, "one")}
			if tc.linked {
				links = map[string]string{skills: old}
			}
			for p, target := range links {
				if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, p); err != nil {
					t.Fatal(err)
				}
			}
			if tc.system {
				writeFile(t, filepath.Join(skills, ".system/s/SKILL.md"), "s")
			}

			if _, err := m.Launch(t.Context(), "claude"); err != nil {
				t.Fatal(err)
			}
			got := "none"
			if target := linkTarget(t, skills); target == user {
				got = "user"
			} else if entries, err := os.ReadDir(skills); err == nil && len(entries) == 1 && entries[0].Name() == ".system" {
				got = "real"
			} else if !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("skills: link %q, entries %v, %v", target, entries, err)
			}
			if got != tc.want {
				t.Errorf("skills: %s, want %s", got, tc.want)
			}
			if _, err := os.Lstat(filepath.Join(home, "skill")); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the skill folder stays: %v", err)
			}
			for _, p := range []string{filepath.Join(old, "one/SKILL.md"), filepath.Join(old, "two/SKILL.md"), filepath.Join(user, "u/SKILL.md")} {
				if _, err := os.Stat(p); err != nil {
					t.Errorf("the target of a link: %v", err)
				}
			}
		})
	}
}

// TestHomeUserHooks covers the user hooks of one name under a policy that
// keeps them out of the homes.
func TestHomeUserHooks(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	var on atomic.Bool
	m := withOptions(t, r, func(o *Options) {
		o.Variants = func() map[string]string { return map[string]string{"claude-alt": "claude"} }
		o.Policy.Name = func(name string) NamePolicy { return NamePolicy{UserHooks: name == "claude-alt" && on.Load()} }
	})
	writeFile(t, filepath.Join(r.user, ".claude/settings.json"), `{"model":"m","hooks":{"Stop":[]}}`)
	for _, step := range []struct {
		on   bool
		want map[string]bool
	}{
		{false, map[string]bool{"claude": false, "claude-alt": false}},
		{true, map[string]bool{"claude": false, "claude-alt": true}},
		{false, map[string]bool{"claude": false, "claude-alt": false}},
	} {
		on.Store(step.on)
		for name, want := range step.want {
			if _, err := m.Launch(t.Context(), name); err != nil {
				t.Fatal(err)
			}
			if s := readJSON(t, filepath.Join(r.home, "harness", name, "settings.json")); (s["hooks"] != nil) != want || s["model"] != "m" {
				t.Errorf("on %v, %s: %v", step.on, name, s)
			}
			rows, err := m.Files(t.Context(), name)
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range rows {
				if f.Key == "hooks" && (f.Shared != want || f.Locked == want) {
					t.Errorf("on %v, %s: %+v", step.on, name, f)
				}
			}
		}
	}
}

// TestNamePolicyNil covers a nil Name and a Name that gives no policy.
// Both give the same home.
func TestNamePolicyNil(t *testing.T) {
	t.Parallel()
	plain, empty := newRig(t), newRig(t)
	names := []string{"claude", "codex", "pi"}
	variants := func() map[string]string {
		return map[string]string{"claude-alt": "claude", "codex-alt": "codex", "pi-alt": "pi"}
	}
	a := withOptions(t, plain, func(o *Options) { o.Names, o.Variants = names, variants })
	b := withOptions(t, empty, func(o *Options) {
		o.Names, o.Variants = names, variants
		o.Policy.Name = func(string) NamePolicy { return NamePolicy{} }
	})
	ctx := t.Context()
	for _, r := range []*rig{plain, empty} {
		writeFile(t, filepath.Join(r.user, ".claude.json"), `{"oauthAccount":{"id":"x"},"theme":"dark","projects":{"p":1}}`)
		writeFile(t, filepath.Join(r.user, ".claude/settings.json"), `{"model":"m","hooks":{"Stop":[]},"statusLine":"s"}`)
		writeFile(t, filepath.Join(r.user, ".pi/agent/models.json"), `{"user":1}`)
		writeFile(t, filepath.Join(r.user, ".codex/config.toml"), "model = \"gpt-5.5\"\n")
	}
	for _, m := range []*Manager{a, b} {
		for _, name := range []string{"codex", "codex-alt"} {
			if _, err := m.SetAuthMode(ctx, name, AuthSeparate); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, name := range []string{"claude", "claude-alt", "pi", "pi-alt", "codex", "codex-alt"} {
		la, err := a.Launch(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		lb, err := b.Launch(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		if la.Home != a.separateHome(name) || lb.Home != b.separateHome(name) {
			t.Fatalf("%s: the homes are %+v and %+v", name, la.Home, lb.Home)
		}
		if ga, gb := homeSnapshot(t, plain, la), homeSnapshot(t, empty, lb); !maps.Equal(ga, gb) {
			t.Fatalf("%s: the homes differ\n%v\n%v", name, ga, gb)
		}
	}
}

// configKeys gives the raw value of each "key = value" line of a TOML file,
// by "table.key".
func configKeys(t *testing.T, path string) map[string]string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	out, table := map[string]string{}, ""
	for line := range strings.SplitSeq(string(b), "\n") {
		trim := strings.TrimSpace(line)
		if h, ok := strings.CutPrefix(trim, "["); ok && strings.HasSuffix(h, "]") {
			table = strings.TrimSuffix(h, "]")
			continue
		}
		k, v, ok := strings.Cut(trim, "=")
		if !ok {
			continue
		}
		if table != "" {
			k = table + "." + k
		}
		out[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return out
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return m
}

func linkTarget(t *testing.T, path string) string {
	t.Helper()
	got, err := os.Readlink(path)
	if err != nil {
		return ""
	}
	return got
}

// withOptions makes a second manager over the rig, with the changes that
// edit gives to the options of the first.
func withOptions(t *testing.T, r *rig, edit func(o *Options)) *Manager {
	t.Helper()
	o := r.m.o
	edit(&o)
	m := New(r.home, r.m.st, r.wire, o)
	t.Cleanup(func() { _ = m.Close(context.Background()) }) // test cleanup
	return m
}

// homeSnapshot gives the home of a launch with the home of the rig cut from
// each path: the home, its env, and each file with its content or its link
// target.
func homeSnapshot(t *testing.T, r *rig, l Launch) map[string]string {
	t.Helper()
	cut := func(s string) string { return strings.ReplaceAll(s, r.home, "") }
	out := map[string]string{"home": cut(l.Home)}
	for k, v := range l.Env {
		out["env "+k] = cut(v)
	}
	err := filepath.WalkDir(l.Home, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == l.Home {
			return err
		}
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			out[cut(path)] = "link " + cut(target)
		case !d.IsDir():
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			out[cut(path)] = string(b)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

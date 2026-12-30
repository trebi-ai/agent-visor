# Changelog

## v0.20.1 (2026-12-30)

- Fixed: the wire holder closed a session during a turn that the vendor started by itself. This occurred when a turn ended before the vendor read a prompt that joined it, for example after an interrupt. The session became `suspended` in the middle of the work. Now the holder waits 5 seconds after such a result and closes only when no turn starts.

## v0.20.0 (2026-12-24)

- Added: `StartSpec.OwnSetup` (`own_setup`) gives a wire session no skills, MCP servers or global instructions of the user. `agentwire.OwnSetupSupport` tells what each harness holds back. The socket protocol stays `agent-visor/2`: the field is additive. A visor of an older build ignores it.
- Added: `HarnessNamePolicy.UserHooks` lets the user hooks into the home of one name, also with `HarnessPolicy.NoUserHooks`. The default is off.
- Changed: a home file with JSON or TOML keys loses the keys of an entry that the policy does not share. Before, the keys of an earlier copy stayed. An own copy of the user and a separate login keep their keys.
- Changed: a home build removes the links that an earlier build put in the skill folders of the home. A session now gets its skills from agent-wire in a folder of its own. A real folder stays.
- Changed: Codex and OpenCode 2 with a shared login now run in the home of the visor, with a link to the login or the data folder of the user. A Codex session that started in the home of the user cannot resume there.
- Changed: an empty file in a home gives way to the link of a shared file.
- Requires agent-wire v0.31.0.

## v0.19.0 (2026-12-19)

- Added: `HarnessPolicy.Name` gives the policy of one harness by name, as a `HarnessNamePolicy`. The visor reads it at each home build, so a variant made after the start gets its policy. The policy sits on top of the policy of the base harness. A nil `Name` gives the home of before.
- Added: `HarnessNamePolicy` has `Keys`, `Drop`, and `Share`. `Keys` are values that the home files of the name must hold, and they win over the keys that a shared file copies from the user file. `Drop` removes keys from a JSON or TOML home file. `Share` changes the share of a home file by key: the fixed share of a login file and of the hooks stays first, and an own copy of the user wins.

## v0.18.0 (2026-12-19)

- Fixed: a separate Codex home and the home of a Codex variant copied `model` and `models.default` from the config of the user. They did this also when `model_provider` named a service other than OpenAI. The vendor then asked OpenAI for a model of that service. Now the home copies the two keys only when the config names OpenAI or no service. A rebuild also removes the copy of an earlier build.
- Requires agent-wire v0.27.0.

## v0.17.0 (2026-12-17)

- Added: usage and time spans of observed sessions from their transcript. When a stop or session end hook arrives, and when a client asks for usage or spans, the visor imports the model and tool calls from the stored vendor transcript through agent-wire, with their real start and end times. Imported events are deduplicated and never open or close live spans.
- Added: `Event.Start` and `Event.Source` (`SourceTranscript`). The socket protocol stays `agent-visor/2`: the fields are additive.
- Requires agent-wire v0.24.0.

## v0.16.0 (2026-12-17)

- Added: `hooks.Option` and `hooks.WithEvents(names ...string)`. `hooks.NewInstaller` takes options, so a client can install a chosen subset of the hook events of a harness with its own tag. `Install` removes the entries of that tag from events outside the set, and `Status` compares only the chosen events. An event that the harness recipe does not have gives `ErrUnsupported`, with the harness and the event in the message. The socket protocol stays `agent-visor/2`. The hook command shape stays at version 1.

## v0.15.0 (2026-12-14)

- Added: `Visor.SessionSpans` and `Client.SessionSpans` give the time spans of a session: model, tool and request, folded from the event log. The route is `GET /v1/sessions/{id}/spans?after=<seq>`. The CLI command is `session spans <id> [--after N]`. A span of a request ends at its `request.closed` event, which is the time of the answer. A span has no input, output, or text.
- Changed (breaking): `cli.Visor` has `SessionSpans`. A custom `Options.Dial` must return a type with it. `Visor` and `Client` already have it.
- The socket protocol stays `agent-visor/2`. A visor of an older build answers the new route with 404.

## v0.14.0 (2026-12-14)

- Added: `Usage` carries `CacheCreation5m`, `CacheCreation1h`, `Reasoning`, `MessageID`, and `ParentToolUseID` from agent-wire. `Result.Models` carries the usage of a turn for each model. `Event.Wire` gives all of them back.
- Added: `Visor.SessionUsage` and `Client.SessionUsage` give the token totals of a session: `Total` (the sum of the turn usage), `Models` (the total for each model), `Tools` (the usage of each sub-agent tool call), and `Pending` (the usage since the last result). The visor folds them from the event log, so they survive a restart. The route is `GET /v1/sessions/{id}/usage`. The CLI command is `session usage <id>`.
- Changed (breaking): `cli.Visor` has `SessionUsage`. A custom `Options.Dial` must return a type with it. `Visor` and `Client` already have it.
- Fixed: a usage field that agent-wire added did not reach the event log. Now each field of the agent-wire usage has a field in the visor usage, and a test checks it.
- Requires agent-wire v0.22.0. The socket protocol stays `agent-visor/2`.

## v0.13.0 (2026-12-13)

- Added: `Visor.HarnessAccount` and `Client.HarnessAccount` read the account of a harness login: a stable `ID`, the `Login` type, the `Plan`, and the plan `Limits`. The `ID` is a hash of the vendor account id or of the login token. The route is `GET /v1/harnesses/{name}/account`. The CLI command is `harness account <name>`. A live session on the harness login reads the account with no new process. Else a short-lived child reads it. A login with no limit numbers gives an account with nil `Limits` and no error.
- Added: `Session.Account`. A wire or pty session of a harness gets an account at start. A session on the harness login has the `ID`, `Login`, and `Plan` of the harness account. A session with a login token in its own env has the `ID` of that token, the `Login` `token` or `api_key`, and its own limits. When the `ID` of the harness account changes, the visor sets it on the live sessions on the harness login. An observed session has no account. At boot, the visor fills the account of an old session from its start spec.
- Added: `Visor.SessionAccount` and `Client.SessionAccount` read the account of a session. A live session reads it through its process. Else the visor gives the stored account. The route is `GET /v1/sessions/{id}/account`. The CLI command is `session account <id>`.
- Added: the holder op `account` with `Reply.Account`. The holder protocol stays at 2. A holder of an older build answers an unknown op. The visor then uses a child for a harness, or the stored account for a session.
- Changed (breaking): `Harness.Account` replaces `Harness.Limits`. `Limits` has no `Plan`; the plan is on `Account`. The `limits` event has no `plan`.
- Changed (breaking): `harness.Wire` has `Account` in place of `Limits`. A fake of `Wire` in a test needs it. `*agentwire.Runtime` satisfies it. `harness.Manager` has `Account`, `SavedAccount`, and `SetAccount` in place of `Limits`.
- Changed (breaking): `cli.Visor` has `HarnessAccount` and `SessionAccount` in place of `HarnessLimits`. A custom `Options.Dial` must return a type with them. `Visor` and `Client` already have them.
- Changed (breaking): the socket protocol is `agent-visor/2`. A client of version 1 does not dial a visor of version 2. A quiet upgrade to the new major waits 10 minutes at most.
- Removed (breaking): `HarnessLimits`, `ErrLimitsUnavailable`, the socket code `limits_unavailable`, the route `GET /v1/harnesses/{name}/limits`, the CLI command `harness limits`, `holder.OpLimits`, and `holder.CodeLimitsUnavailable`.
- Fixed: a session with its own login token wrote its pushed limits onto the harness. A session on another account then changed the limits of the harness. Now the limits of such a session stay on `Session.Account`, and the harness account does not change.
- Migration: the visor drops the stored `limits` key of a harness. `Harness.Account` is nil until the first account read or the first pushed limits.
- Requires agent-wire v0.21.0. The visor no longer uses the deprecated limits API of agent-wire.

## v0.12.0 (2026-12-11)

- Fixed: `Harness.Latest` came from the release feed of the recipe, also when the installed copy came from npm. An npm copy then showed a newer version than npm had, and the check tried to update to it. Now the newest version follows the source of the installed copy. An npm copy reads npm. Other copies read the release feed. The visor keeps the answer for each source, so a move between npm and a native program never uses the old answer. A real visor copy and the install of a copy read the release feed.
- Changed: `harness.Wire` has `LatestVersionFor(ctx, h, program)` in place of `LatestVersion(ctx, h)`. A fake of `Wire` in a test needs it. `*agentwire.Runtime` satisfies it.
- Requires agent-wire v0.20.0. The socket contract does not change.

## v0.11.1 (2026-12-07)

- Fixed: the wire holder closed the vendor process at the first idle result, also when the vendor had a background task. The close stopped the task, for example a long Claude shell command that runs in the background. Now the holder stays while the count of background tasks is above 0. When the last task ends, the holder waits for the next result, because the vendor can start a turn by itself to report the task. A vendor that starts no such turn keeps its holder until the next send or the close of the session.

## v0.11.0 (2026-12-07)

- Added: `Event.Background` carries the count of open background tasks of a session from agent-wire (`background` in the event schema). `Event.Wire` gives it back, so a product tracker gets the count. Requires agent-wire v0.19.0.

## v0.10.0 (2026-12-04)

- Added: `Visor.HarnessLimits` and `Client.HarnessLimits` read the plan limits of a harness. The route is `GET /v1/harnesses/{name}/limits`. The CLI command is `harness limits <name>`.
- Added: a live session of the harness reads the limits with no new process, when the session uses the same account. A session with its own login token in `EnvKeys` does not count. Without such a session, or when the read fails, a short-lived child with the home and the env of the harness reads them. The visor keeps the result in `Harness.Limits`.
- Added: the error `ErrLimitsUnavailable` and the socket code `limits_unavailable` (HTTP 409). They mean that the harness reads limits, but this login gets no numbers, for example a saved key. A harness that reads no limits gives `ErrUnsupported`.
- Added: the holder op `limits` with `Reply.Limits`, and the reply codes `unsupported` and `limits_unavailable`. The holder protocol stays at 2. A holder of an older build answers an unknown op, and the visor then uses a child.
- Added: `LimitWindow.Below` is an upper bound. When it is above 0, the use is below that percent. The limits event and the schema carry it.
- Changed: `harness.Wire` has the method `Limits`. A fake of `Wire` in a test needs it.
- Requires agent-wire v0.18.0.

## v0.9.0 (2026-12-01)

- Fixed: a Claude terminal login could still keep a short `setup-token` token, and the login then reported done. Each run then failed with 401. Now a login terminal is 500 columns wide, so the token stays on one line.
- Fixed: a harness with a login token showed `AuthOK` when the vendor rejected the token. Now the visor asks the vendor with `agentwire.CheckToken`, and a rejected token gives `AuthExpired`. The visor keeps the answer for 10 minutes. With no clear answer, the token counts as a login for one minute. A login that ends with a rejected token fails with an error. Requires agent-wire v0.16.0.
- Added: `StartSpec.Cols` and `StartSpec.Rows` set the start size of a pty session. Zero is 80 by 24.
- Added: `HarnessFacts.CheckToken`. Nil uses agent-wire.

## v0.8.3 (2026-11-30)

- Fixed: `Send` to a terminal session wrote the text and the return in one write. A TUI can take that write as a paste, and then the return does not submit the turn. Now the text goes as typed keys, or as a paste when it is longer than 4096 bytes or has a line break. The return goes as a write of its own. Trailing line breaks in the text do not go to the terminal.
- Fixed: the visor kept the raw terminal output of a harness login in `sessions/<id>/pty.log` after the login ended. A login can print a long-lived token, so the token stayed on disk. Now the visor removes the output log of a login session when the login ends. The sweep, at start and each hour, removes the output log of each older login session that ended.
- Changed: a terminal login calls `harness.Terminal.Stop` also when its session ended by itself, after its last read. `Output` of a login session gives an error after the login ends.

## v0.8.2 (2026-11-30)

- Fixed: a Claude terminal login still kept a short `setup-token` token when the login read the raw output after Claude exited. Requires agent-wire v0.15.3.

## v0.8.1 (2026-11-30)

- Fixed: a Claude terminal login kept only the first line of the `setup-token` token. Claude prints the token in two lines at 80 columns, and Claude then rejected the short token with 401. Requires agent-wire v0.15.2.

## v0.8.0 (2026-11-30)

- Fixed: a terminal login of Claude Code stayed in `verifying` after the user gave the code. `LoginCode` wrote the code and the return in one write, and the TUI took the return as part of a paste. Now it pastes the code and sends the return as a key of its own.
- Fixed: a variant read the login screen with its own name, not with its base harness. A Claude variant did not keep the token of `setup-token`, and the token stayed in `Login.Screen`.
- Changed (breaking): `harness.Terminal` has `Paste`. The visor terminal already has it.
- Changed: requires agent-wire v0.15.1. A rejected Claude login code now ends the login with the vendor error.

## v0.7.0 (2026-11-21)

- Changed (breaking): `cli.Visor` has `Hook`. A custom `Options.Dial` must return a type with `Hook`. `Visor` and `Client` already have it.
- Removed (breaking): the holder protocol version 1 and `holder.MinProtocol`. `holder.Dial` and both holders speak only version 2. No tagged release made a version 1 holder. A version 1 holder that still runs is not recovered: its session becomes lost or suspended, and the holder runs until its process ends.
- Added: `holder.Ring`, the buffer that keeps the last bytes of the terminal output.
- Changed: less allocation for terminal output and event subscribers. The holder replies to the last open call without a poll step.
- Changed: the hook facts of the vendor CLIs come from agent-wire (`agentwire.Hooks`). The installed hooks do not change.
- Changed (breaking): `holder.WireConfig` embeds `agentwire.StartRequest`. The JSON form of the holder config does not change. The Go fields `FrameLog` and `FragmentLog` are now `LogPath` and `FragmentLogPath`.
- Changed: requires agent-wire v0.15.0.

## v0.6.1 (2026-11-14)

- Accept a sha512 digest for a download (`sha512:<hex>`), next to sha256. agent-wire v0.14.0 installs Codex and OpenCode from the npm registry, which gives sha512. The GitHub API allowed only 60 calls per hour for each address with no token.

## v0.6.0 (2026-11-14)

- Install Claude Code, Codex, and OpenCode from the vendor download, with no npm and no Node (agent-wire v0.13.0). `Install` and `Update` fetch the release file, check its size and sha256, unpack it with a safe unpacker, and run the `--version` check before the switch. A failed install leaves no files behind.
- Add `harness.ErrDownload` and `agentvisor.ErrDownload` for a failed download: the network, an HTTP status of 400 or more, a wrong size, or a wrong checksum. The socket code is `download` with HTTP status 502.
- Add the private Node runtime. An npm install with no npm on the install path downloads Node (default 24.22.2) to `<home>/runtime/node/v<version>`, checks it against `SHASUMS256.txt`, runs npm from it, and writes a `bin/<name>` wrapper that starts the package with that Node. `harness.Options.Node` (`harness.NodeOptions`, alias `HarnessNodeOptions`) sets the version and the download site, or turns the download off.
- Add `harness.Options.HTTPClient`. The visor also gives it to agent-wire. A download ignores its total timeout.
- `Harness.Installable` is true for a binary recipe on a listed platform, and for an npm recipe when npm or the private Node is available and the other required programs are on the path.
- The program of a visor copy sits at `Recipe.ProgramPath()`. The copy of a system install uses the same path.
- Breaking for `harness.Wire`: it needs the new `Asset` method. `*agentwire.Runtime` has it.

## v0.5.2 (2026-11-09)

- Fix the lint error in the tests of v0.5.1. The code does not change.

## v0.5.1 (2026-11-09)

- `Event.Kind` keeps the kind of the input of a user event. `StartSpec.PromptKind` gives the kind of the first prompt. The restart prompt has the kind `restart` (`InputKindRestart`).

## v0.5.0 (2026-11-07)

- Add harness variants. `harness.Options.Variants` gives each variant name with the name of its base harness. A variant runs the program and the driver of its base, with its own home (`<home>/harness/<variant>`), auth mode, login, and env. `Install`, `Update`, and `SetUpdates` refuse a variant with `ErrUnsupported`; a variant uses the install and the updates of its base.
- `Harness.Base` names the base of a variant. `List` gives the variants after the base harnesses.
- `Launch.Kind` names the harness whose program and driver run. A backend uses it in place of `Spec.Harness`. `Manager.Base` gives it for a name.

## v0.4.2 (2026-11-01)

- Fix: a Claude session in the separate harness home showed the folder trust dialog. Before each launch, the visor marks the working dir (and its real path) as trusted in the home `.claude.json` (agent-wire v0.12.0). The start of a session in a folder is the approval.

## v0.4.1 (2026-11-01)

- `Purge` removes the vendor files only when the spec names `Harness` and `VendorID`. It no longer takes them from the session, because a product can resume the same vendor session in a later session.

## v0.4.0 (2026-11-01)

- Add `Purge` (`POST /v1/purge`) on `Visor` and `Client`. It removes an ended session, its events, its files, and the files that the vendor keeps for it in the harness home of the visor (agent-wire `SessionFiles`). With `Harness` and `VendorID` and no `Session`, it removes only the vendor files. It refuses a live session, and a vendor session that a live session uses.
- The frame log of a wire session leaves out the stream fragments (agent-wire v0.11.0). When the stream fails, the fragments go to `fragments/<id>.ndjson`. `StartSpec.LogFragments` writes every fragment to the frame log.
- `Options.KeepFragments` (default 30 days) is how long the visor keeps a fragment file.
- The visor forgets an exited session after `KeepExited` each hour, not only at start.

## v0.3.3 (2026-11-01)

- Fix: two state changes of one session at the same time could give their events in the wrong order. The last state event then did not agree with the state of the session.

## v0.3.2 (2026-11-01)

- Fix a test of the Orca backend that failed when the poll came late.

## v0.3.1 (2026-11-01)

- Add `orca.Backend.Snapshot` and `orca.Options.OnPoll`. A product can read the Orca state of the last poll in place of a second poll of Orca.
- Fix: a hook call with labels for an observed session that the visor knows already gives the labels to that session.

## v0.3.0 (2026-10-31)

- Add the optional backend `backend/orca`. It runs sessions in the terminals of the Orca app, follows the Orca agent cards, answers prompts through the screen, keeps its sessions across a visor restart, and can adopt the agent panes that it did not start.
- Add the optional backend interfaces `TextTerminal`, `Labeler`, `Discoverer` (with `Found`), and `Catalog`. `Screen`, `Keys`, `Paste`, and `Output` work on a `TextTerminal` session.
- Add `HookCall.Labels`. A hook call with labels joins the newest session with the same labels. An observed session joins a session that a backend adopts later.
- Fix: a `Send` after the end of the handle gave a state event for a session with no process.
- Fix the Windows build. CI vets the module for Windows.

## v0.2.1 (2026-10-31)

- Add `HarnessFacts.Binary`. It finds the program of a harness that agent-wire does not find, such as a test harness of the product. The inventory shows it as a system install, and a login and a logout run it.

## v0.2.0 (2026-10-31)

Breaking: `LoginHarness` takes a `LoginSpec`, and `cli.Visor` has more methods.

- The visor builds the harness home in `harness/<harness>/` from the agent-wire file map. In shared mode the home links the login of the user. Each other file is shared (a link, or a copy of its keys) or an own copy. `Options.Harness.UserHome` sets the user home for tests.
- Add `HarnessPolicy` in `HarnessOptions.Policy`: the MCP servers of each home, no user hooks, the default share of a file, fixed keys, and product files.
- Add the files API: `HarnessFiles`, `ShareHarnessFile`, `OwnHarnessFile`, `ReadHarnessFile`, and `WriteHarnessFile`. An own copy keeps a backup for 30 days after a share. A write with an old etag gives `ErrStale` (code `stale`, status 412).
- Add update modes: `auto` updates to the newest release, and `keep` holds one version and keeps a copy of a system binary. `SetHarnessUpdates` sets the mode. `Harness` has `Updates`, `KeptAt`, `Pending`, `Updating`, and `History`.
- The visor looks for new releases each `CheckEvery` (default 6 h) and applies the update modes. `HarnessOptions.Enabled` selects the harnesses; nil checks only the visor copies. An update waits while a live session uses the harness, checks the new version and the login, and rolls back when the check fails. A version change from outside the visor goes into the history. `CheckHarnesses` checks now.
- `InstallHarness` runs the vendor install for a recipe that is not npm.
- A login runs in a PTY session with the label `visor.login`, so a client can attach to it. `Login` has `Phase`, `Session`, `Screen`, and `EndedAt`. Add `HarnessLogin`, `HarnessLoginCode`, `HarnessLoginToken`, and `CancelHarnessLogin`. A login stays readable for a minute after its end. A separate login of Claude Code uses its token command, and a token goes into the harness env.
- Add the routes `PUT /v1/harnesses/{name}/updates`, `POST /v1/harnesses/check`, `GET` and `DELETE /v1/harnesses/{name}/login`, `POST .../login/code`, `POST .../login/token`, and `/v1/harnesses/{name}/files/...`, with their fixtures.
- Add the CLI commands `harness updates`, `harness check`, `harness code`, `harness files`, `harness share`, and `harness own`, and `harness login --provider`.
- Require agent-wire v0.9.0.

## v0.1.2 (2026-10-30)

- Fix: a wire holder sends the reply of an open call before its exit. Before, a send that ended the vendor process could lose its reply, and the visor reported "has no process".

## v0.1.1 (2026-10-30)

The first release. v0.1.0 has the same API, but its workdir code fails with git before 2.31. Use v0.1.1.


- Add the library core: `Visor`, `StartSpec`, `Session`, `Event`, `Filter`, and the `Backend` and `Handle` interfaces.
- Add the built-in `wire` backend over agent-wire.
- Add the event log in SQLite with a global sequence. A replay after a sequence has no gaps and no duplicates.
- Add the session states, the restart policy, suspend at close, and lost at boot.
- Add the `workdir` package: projects from paths, the main checkout, git worktrees by key, plain folders, setup and teardown scripts, and port ranges.
- Keep the start spec with env in `sessions/<id>/spec.json` with mode 0600. The API returns only the env keys.
- Add the socket server (`Serve`, `Listen`, `NewServer`) and `Client` (`Dial`). `Client` has the same method set as `Visor`, and its event stream connects again after a drop and continues after the last seq.
- Add `Hello` and `ErrProtocol`. `Dial` refuses a visor with another protocol major.
- Add the `contract/` folder: the routes, the JSON schema, and fixtures, checked by `TestContract`.
- Add the `service` package: install the visor as a LaunchAgent or a systemd user unit, and `Ensure`.
- Add JSON types for permissions, MCP servers, skills, and attachments in `StartSpec` and `Input`.
- Add the `harness` package and the `Visor` harness methods: `Harnesses`, `Harness`, `InstallHarness`, `UpdateHarness`, `SetHarnessAuth`, `LoginHarness`, `LogoutHarness`, `HarnessModels`, and `SetHarnessEnv`.
- Install a visor copy of a harness from the agent-wire recipe in `bin/<harness>/<version>/` and move the `current` link. A failed install keeps the current version. An install or an update gives `ErrBusy` while a live session uses the harness.
- Add the auth modes `shared` (the user login) and `separate` (`harness/<harness>/` in the visor home), and a login in a pipe that gives the URL or the device code.
- Keep the harness env in `harness/<harness>.env.json` with mode 0600. A session gets the env layers visor, harness, and session. The API returns only the env keys.
- Set `Launch.Binary`, `Launch.Home`, and the harness env when a session starts. Emit `harness.changed` on each harness change.
- Move `Limits` and `LimitWindow` to the `harness` package. The root types are aliases.
- Add the `cli` package: `Command(Options)` gives the command tree, so a product mounts it under its own binary with its own home. It talks to the visor through the `cli.Visor` interface, and `Options.Dial` and `Options.Configure` let a product or a test replace the connection and the `serve` options.
- Add the `agent-visor` binary with `serve`, `status`, `version`, `ls`, `project`, `workdir`, `session`, and `harness`, and the global flags `--home`, `--socket`, and `--json`.
- Add the `holder` package: `holder.Run` owns the PTY of one session, writes `sessions/<id>/pty.log` with mode 0600, keeps a ring for snapshots, and serves `holders/<id>.sock` with mode 0600. Its protocol is small and has a version in the hello.
- Add the built-in `pty` backend. A session runs in a holder (`Options.HolderCommand`, default this program with `hold`) and survives a visor restart; `Recover` finds it again. A shell runs `$SHELL` or the spec command. An agent runs the harness program with `ExtraArgs`, or `Options.TerminalCommand`.
- Add `Visor.Attach` and `AttachStream` (`Recv`, `Handle`, `Input`, `Close`), and the exported attach frames. Many clients attach, and one holds the size lease. A slow client gets a new snapshot. The chat view gives the turns of a wire session from the event log.
- Add `Visor.Handover`: wire to pty at the end of the turn, with the resume command of `Options.TerminalCommand` (else `ErrUnsupported`), and pty to wire when the terminal program exits. The session id stays, and one process at a time writes to the vendor session.
- `Visor.Close` detaches a session of a backend with `Caps.Survives` and does not stop it. Backends close before the visor waits for its pumps.
- Add hooks intake and observed sessions. The `hooks` package reads the hook payloads of Claude Code and Codex and edits their hook configs. `Visor.Hook` takes one `HookCall`: with a session id it updates that session, else it makes or updates an `observed` session in the workdir of its folder. `Hooks`, `InstallHooks`, and `RemoveHooks` read and change the hook entries of the visor (`HookSpec`, `HookStatus`), and `Options.HookCommand` sets the hook command. `HookSpool` keeps the calls that do not reach the visor, and the visor applies them at boot. The `hook` command sends the payload on stdin, or keeps it in the spool. Routes: `POST /v1/hooks/{harness}`, `GET`, `PUT`, and `DELETE /v1/hooks`.
- Add the socket routes and the `Client` methods for harnesses (`/v1/harnesses/...`), attach (`GET /v1/sessions/{id}/attach`, a WebSocket), and handover (`POST /v1/sessions/{id}/handover`). The attached frame now has `view`. An attach error frame uses the same codes as the error body.
- Add the CLI commands `hold`, `session attach`, `session shell`, and `session handover`. Ctrl-] detaches.
- Require agent-wire v0.8.0.
- `Visor.Send`, `Client.Send`, and `Handle.Send` return a `Delivery`: `prompted`, `steered`, or `held`. The send route answers 200 with `{"delivery": "..."}`.
- Mark the user event that the visor writes for a send or a first prompt with `input: true`. A vendor echo has no mark.
- Add `StartSpec.Binary`: the harness program. It wins over the visor install in `Launch.Binary`.
- The wire backend writes the agent-wire frame log to `sessions/<id>/frames.ndjson` with mode 0600.
- Run each wire session in a wire holder (`hold` reads the mode from its config), so a turn lives through a visor restart, a crash, or an upgrade. The holder owns the stdio pipes, the open permission requests, and the agent-wire ledger (`sessions/<id>/ledger.json`). It numbers its events. The visor acks each event after it stores it, and a holder sends the events after the last ack again, so no event is lost or stored twice. `Caps.Survives` is true for the wire backend.
- The wire holder ends when its session is idle, and the session becomes `suspended`. The next send starts a holder of the current build, which resumes the vendor session. A holder that ends with no visor keeps the events that the visor did not store in `wire/<id>.spool`, and the next visor reads them.
- A harness with a driver in `Options.Drivers` runs its wire sessions in the visor process, as before.
- The holder protocol is version 2. It adds the wire mode and the event, ack, call, and reply messages. `holder.Dial` takes a `holder.Cursor` and speaks to holders of version 1 and 2.
- The store schema is version 2. An event keeps the holder run and sequence that it came from.
- Add the quiet upgrade: `Visor.Upgrade`, `Client.Upgrade`, `UpgradeSpec`, and `POST /v1/upgrade`. A `Hello` with a `Binary` of a newer build also schedules it. `Info.Upgrade` gives the pending build. The visor waits until no session in a turn needs its process, no attach client is open, and no harness login, install, or update runs. A session in a holder does not stop the upgrade.
- An upgrade waits `Options.UpgradeWait` (default 24 hours), or 10 minutes at most when the protocol major changes. Then a session in a turn that is not in a holder becomes `lost`, and its restart policy applies in the next visor.
- Add `ServeListener`. `Serve` and the `serve` command use it. Only a visor that it serves upgrades. When an upgrade is ready, it writes `visor.restarting` with the new build in `data`, closes the socket, closes the visor, and runs the new binary with the same arguments and env (`Options.Exec`, default `syscall.Exec`). `Options.Now` sets the clock of the deadline.
- `Start` gives `ErrBusy` while the visor restarts for an upgrade.
- The `upgrade` command asks the running visor to upgrade to this binary. `status` shows a pending upgrade.
- Add `harness.Manager.Busy`.
- Fix: an answer that returns after the end of the turn no longer moves an idle session back to running.
- Fix: a PTY session that ends while the holder has dropped the visor gets its last output from `pty.log`.
- Add `Visor.Screen`, `Client.Screen`, `Visor.Keys`, and `Client.Keys`, with the routes `GET /v1/sessions/{id}/screen` and `POST /v1/sessions/{id}/keys`. A terminal emulator in the visor renders the PTY output as text. While no client holds the size lease, the emulator answers the terminal queries of the program, for example the cursor position.
- Add the CLI command `session screen`.
- Add `Visor.Output` and `Client.Output`, with the route `GET /v1/sessions/{id}/output`: the recent output of a PTY session as plain text, also after the session ends.
- The terminal emulator reads the output only when a client asks for the screen, or when the program asks a status query.
- When the home path is too long for a Unix socket path, the holder sockets go to `/tmp/agent-visor-<uid>/<hash of home>/`. The visor checks that this folder belongs to the user and has mode 0700. `holder.MaxSocketPath` is exported.
- Add `Visor.Paste` and `Client.Paste`, with the route `POST /v1/sessions/{id}/paste`. When the program asks for bracketed paste, the text goes in the paste markers.

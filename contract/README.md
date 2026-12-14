# Socket contract

This folder is the contract of the socket protocol `agent-visor/2`: HTTP over a Unix socket, with WebSocket for the event stream and attach.

- `routes.json` lists the routes.
- `schema.json` is the JSON schema of each message. The Go types make it.
- `fixtures/` holds one example of each message.

The Go types are the source. `TestContract` checks that the Go types encode to these files. After a change to a type, run `go test -run TestContract -update .` and commit the files with the change.

A client in another language vendors these files byte-identical. A break bumps the protocol version that `GET /v1/info` returns.

`POST /v1/sessions/{id}/send` answers 200 with `{"delivery": "prompted" | "steered" | "held"}` (`fixtures/send_reply.json`). A user event that the visor writes for a send or a first prompt has `"input": true`; a vendor echo has no mark. An input event has the `kind` of its input. The restart prompt has the kind `restart`.

`POST /v1/upgrade` takes an upgrade spec (`fixtures/upgrade_spec.json`) and answers with `info`. `info.upgrade` gives the build of a pending upgrade. A hello with a `binary` of a newer build schedules the same upgrade. The visor waits until no session in a turn needs its process, no attach client is open, and no harness login, install, or update runs, for 24 hours at most, or 10 minutes when the protocol major changes. Then it writes the event `visor.restarting`, closes the socket, and runs the binary. A client connects again and reads the events after its last seq.

`GET /v1/harnesses/{name}/account` answers with the account of the harness login (`fixtures/harness_account.json`): the `id`, the `login` type (`subscription`, `api_key`, `token`, or `unknown`), the `plan`, and the plan `limits`. The `id` is a hash of the vendor account id or of the login token. It never holds the email or the token. Two machines on one login give the same `id`. A login with no limit numbers gives an account with no `limits`. The error `unsupported` means that the harness reads no account. A window with `below` above 0 is an upper bound: the use is below that percent, and `used_percent` is 0.

`GET /v1/sessions/{id}/account` answers with the account of a session (`fixtures/session_account.json`). A wire or pty session of a harness has an account. A session on the harness login has the `id`, the `login`, and the `plan` of the harness account. A session with a login token in its own env has the `id` of that token and the `login` `token` or `api_key`. Pushed limits of such a session stay on the session and do not change the harness account. A live session reads the account through its process. Else the visor gives the stored account. The `account` of `session` holds the same value. An observed session has no account, and the route answers `unsupported`.

`GET /v1/sessions/{id}/usage` answers with the token totals of a session (`fixtures/session_usage.json`). The visor folds them from the event log, so they survive a restart. `total` is the sum of the `usage` of all results. `models` gives `total` for each model. `tools` gives the usage of each sub-agent tool call, by `parent_tool_use_id`. `pending` gives the usage events since the last result, with the last count of each `message_id`. `tools` is a part of `total`, not in addition to it. `pending` goes into the next result, not in addition to it. A usage event with no `message_id` is not in the totals. A session with no usage gives zero totals. A visor of an older build answers 404 with no error body.

Errors have the body `{"error": {"code": "...", "message": "..."}}`. The codes are `not_found`, `invalid`, `state`, `busy`, `closed`, `unsupported`, `protocol`, `stale`, `download`, and `internal`.

The event stream `GET /v1/events?after=<seq>` sends one JSON event in each text frame: first the events after `after` from the log, then the live events, with no gaps and no duplicates. Close code 4001 means that the visor stops; 4002 means that the stream failed. A client connects again with the last seq that it got.

Attach `GET /v1/sessions/{id}/attach` is a WebSocket. The client sends an `attach` frame first (`fixtures/attach_client_frames.json`). The visor answers with `attached`, or with one `error` frame and close code 4002. Then the visor sends the frames in `fixtures/attach_frames.json`, and the client sends `ack`, `control`, `release`, `send`, and `interrupt`. Terminal bytes go in binary frames: op (1 byte) | seq (8 bytes, big endian) | data. The ops are 1 snapshot, 2 output, and 3 input. Only input goes from the client to the visor. The seq of an output frame counts the binary bytes that the visor sent, and an `ack` gives it back. A normal close (1000) follows `ended`; 4001 means that the visor stops.

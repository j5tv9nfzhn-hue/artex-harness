# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What this is

artex-harness is a single-process Go service for authorized security testing: an HTTP JSON API, an LLM agent runtime, and an embedded React 19 console in one binary. PostgreSQL holds tasks/conversations/activity/graph data; transcripts and task files go to a data directory. Derived from upstream ARTEX; AGPL-3.0, so a network deployment must expose corresponding source.

The Go module path is `github.com/Autumn-27/artex` (not `artex-harness`). Entry point: `./cmd/artex`. Go 1.26.3+; Node 20.19+/22.12+ only for the console.

Norma is now the independently maintained Harness core: `github.com/j5tv9nfzhn-hue/norma` at https://github.com/j5tv9nfzhn-hue/norma (ADR-0016). Do not restore the original author's module path or synchronize with the original repository. `third_party/norma/` is the pinned source snapshot used by `replace`; its version/commit live in `third_party/norma.lock.json`. Update the independent release, snapshot and lock together. The nested module needs its own `go -C third_party/norma vet ./...` and `go -C third_party/norma test ./... -count=1 -timeout=10m`; root `./...` excludes it. Preserve AGPL-3.0 and the original Apache-2.0 attribution/notice.

## Commands

```bash
make help                 # list targets
make web                  # npm ci + vite build → server/console-app/ (committed artifact)
make build                # backend only, embeds the committed console
make build-all            # console + backend
make vet                  # go vet ./... (the lint gate; CI runs it)
make test                 # safe unit subset: agent/harness/config/guard (no DB)
make run                  # foreground on 127.0.0.1:8899, data in ./data-harness
```

Single Go test: `go test ./agent/ -run 'TestFilterConversationToolsDropsDualGraph' -count=1 -v`. Use the package directory plus `-run`.

Full non-DB pass: `go test ./... -count=1 -timeout=10m` (DB suites skip themselves when unconfigured — a skip is not a pass).

**Test scope discipline (time cost matters).** A full `./db ./server ./agent` sweep is ~3 minutes per package set; do not run it for every small change:

- Localized change (one handler, one UI file, one helper): the affected package, targeted with `-run 'TestA|TestB'`. Frontend: `npm --prefix web test` (fast).
- Shared/contract change (schema or migrations, public DTO, `norma`, `agentcore`, wire format, routing table): run the whole affected packages (`go test ./db ./server ./agent -p 1`), because callers live everywhere.
- Full `go vet ./...` + full suites: before handing off a multi-step batch or declaring done; CI always runs them.

DB integration tests (destructive; rebuilds the schema):

```bash
HARNESS_TEST_DB=artex_ci HARNESS_PG_DSN='<isolated test DB DSN>' \
  go test -p 1 ./db ./server ./agent -count=1 -timeout=10m
```

`HARNESS_TEST_DB` must equal the DSN's database name and must point at an isolated database — never a dev/prod DB. The `TestMain` guards in `db/`, `server/`, `agent/` check the name **before** wiping the schema.

Frontend: `(cd web && npm ci --no-audit --no-fund)` once, then `bash dev.sh` (API 8797, traffic proxy 8798, Vite 3020/app/). Tests: `npm --prefix web test` (Node built-in `node --test`, no extra deps). Any frontend change requires `make web` and committing the regenerated `server/console-app/` — CI fails if the committed artifact disagrees with source.

Docker: `bash install.sh docker` / `bash update.sh docker` (host-side cross-compile via `bash build.sh --target linux/amd64`; the image never builds code). Scripts use `GOTOOLCHAIN=local`.

CI skip: a commit message containing `[skip build]` (non-release) makes `gate` emit `build=false`, skipping the cross-compile and `finalize`; `frontend`/`backend` checks still run. Explicit-tag releases never skip. See `.github/CI.md`.

Runtime config: `HARNESS_PG_DSN` or `artex-harness.json` (not `.env`; `.env` is Compose-only). Flags: `-addr` (default `:8797`), `-proxy` (`127.0.0.1:8798`, traffic-recording MITM; `-proxy ""` disables), `-data`, `-open-browser`. `ARTEX_DEV_NO_AUTH=1` skips backend auth for local dev only. There is **no per-turn wall-clock budget**: conversations and subagents run until completion, an explicit stop, or shutdown (ADR-0014 removed `agents.run_seconds` enforcement and `HARNESS_SUBAGENT_TIMEOUT`; the old `HARNESS_RUN_BUDGET` is not read). Deployment is single-instance, single-account — multiple instances must not share one database. Back up PostgreSQL and the data directory together; restart continuity needs both.

## Architecture

### Process shape

`cmd/artex/main.go` parses flags, runs the self-update bootstrap (exit code 75 is the "restart me" protocol the supervisor scripts act on), opens stores, then serves. Shutdown drains in-flight conversation turns and delegations for `HARNESS_SHUTDOWN_DRAIN` (default 30s) before cancelling; detached subagents are killed after the window. `server.Handler()` registers everything: `/api/*` behind CORS + JWT, `/app/` serving the embedded SPA, old paths 302 to `/app/`.

Auth is Bearer token or cookie; CORS is same-origin plus the `ARTEX_CORS_ORIGINS` allowlist (no `*`). Changing the admin password rotates `harness-jwt.key`, invalidating sessions.

### One product line: the conversation is the task

- **Conversation**: `POST /api/conversations`, no goal; the UI launches the run on a background context and the client polls `GET .../messages?since=N`. This is the ONLY execution surface since ADR-0007: `ChatAgent` (`agent/chat.go`) with all verbs, subagent delegation, and the HARNESS observation APIs keyed by conversation.
- **Task (ARTEX, removed)**: the task runtime (`Engine`/`harnessLoop`/`HarnessAgent`/`Manager.tasks`), all `/api/tasks*` routes, AG-UI, and task-scoped `/api/harness/*` variants were deleted in ADR-0007 — they are a different definition from the HARNESS conversation and must not be conflated again. The `tasks`/`explorations`/`activity` tables and the db layer stay as dormant history: findings keep their `task_id` attribution (panel filter/stats/groups read via LEFT JOINs), archived aggregates still count, and retest snapshots still join. There is no live-task concept left in settings either (`harness_runtime`, `constraints_inject_*`, `workers`, `task_concurrency_*`, plan heartbeat all removed); `subagent_max_parallel` and `agent_traffic_binding` are shared settings, not task settings.

Restart continuation (ADR-0006, conversation side): after a hard kill, conversations with a user activity but no following `result` row are re-driven at startup (`resumeInterruptedConversations` — original text if the turn never started, continuation instruction if it crashed mid-flight); background delegations journaled `running` restore as `interrupted` and are relaunched on the same record/workdir (`agent/delegation_resume.go`), and undelivered completion notifications are reconstructed from the journal (outbox ack). A graceful drain still finishes in-flight work first. Mid-generation token streams are never resumable (deltas are not persisted) — do not promise otherwise.

The console exposes **only conversations** — "the conversation is the task": model and reasoning depth are columns on `conversations` (`llm_profile_id`, `thinking_type`, `reasoning_effort`) and are applied per turn by the server. The workspace auto-opens a conversation on load so the welcome page is immediately chat-ready.

Console behavior worth preserving: the conversation list is polled while the page is mounted, so deletes, switches and background run state update in place (never require a reload); tool calls and thinking use the Codex-Nex-style **borderless process rows** — one hairline-separated line (name/args/status or the latest streamed thought), no card or box border, details expand on click into plain text (a fold, not a truncation). A live thinking row shows only the latest streamed line with a breathing dot but is click-to-expand too (full current reasoning grows in place); finished rows collapse to one line (default folded; Settings → 外观 can default them open). **Process grouping is two layers above the row:** consecutive thinking + tool rows fold into one `过程` statistics line (running groups show the latest action; expanded groups cap their inner scroll and follow the bottom only until the operator scrolls up), and each human turn has a worklog that folds after completion into `已工作 N 秒 · M 步`, while the last assistant text stays outside the fold. Expanded state is keyed by conversation/row and survives virtual unmount; do not replace it with component-local `useState`. Compaction is **visible**: the SDK's `OnCompact` (only fires after history actually changed) emits a centered `kind='compaction'` process notice with the trigger token count (micro = stale tool results cleared, auto = head summarized) — never inferred from a token drop. After a real compaction the host also re-injects a bounded **working set** via `compaction.Config.PostCompact`: the current TodoWrite plan plus up to 5 recently Read/Write/Edited session files (6KB/file, 24KB total, restricted to the session directory). The vendored compactor already carries the structured pentest summary prompt (incl. S–W sections), skill reinjection, PTL retry and the 3-failure circuit breaker; only the host working set was missing. The transcript releases sticky-bottom immediately on wheel/touch-up, ignores layout/measurement scroll echoes, suspends following during a rail/panel width reflow, remembers a per-conversation reading position (bottom-lock restores the newest bottom), and "jump to bottom" pins across frames until the virtual list stops growing. Conversation-scoped workbench/search/context-meter use `/api/conversations/{id}/files|file|exec|search|budget` on the session workspace, so those topbar panels stay usable without a task.

Conversations can delegate: `ChatAgent` exposes the same `Agent` tool (`general` / `explore` / `verify`) as HARNESS tasks, with foreground or `run_in_background`. Background runs live in the shared delegation registry keyed `conv-<id>` (output under `delegations/conv-<id>/`) and are detached from the parent turn. Completion is delivered **while the parent may still be running**: the block lands in the conversation note queue, the console card is written immediately (`appendDelegationNotice`), and the SDK loop polls the queue at every tool-turn boundary via `Options.PendingNotes` → `ChatAgent.SetPendingNotes` → `s.convPendingNotes`, injecting it as a user message and taking another turn. Only when no turn is running does `drainConvNotifications` start the follow-up turn. Never wait for the parent turn to end before surfacing a child result — that wasted the parent's remaining work (PROVENANCE 3.36). The Subagents panel / stop / detail endpoints are conversation-keyed only (task registries died with ADR-0007); background sidechains get `transcript.WithSessionID(ctx, "conv-<id>")` so the detail view can find them. Never make a subagent's completion block the parent turn.

Mid-turn insertion (ADR-0013) is a first-class input, not a pause: sending with `insert:"steer"` while a turn runs persists the user bubble immediately and queues the instruction for the running turn's next tool boundary (or the moment it tries to finish), delivered through the same `PendingNotes` path as completion notes with a "new user requirement, highest priority" preamble; if the turn ends first, the post-turn `drainConvSteers` starts a new turn with it. `insert:"interrupt"` first cancels the current generation (stop semantics) and then runs the instruction as a fresh turn — it is never folded into the aborted turn. An interrupt is **downgraded to a steer** when any currently running tool is not read-only (`ChatAgent.InterruptSafe`, from the live tool ledger updated by `noteToolActivity`; tool metadata via `IsReadOnly`): a side-effecting tool (Bash/Write/Edit/Agent/MCP) is never killed silently. The response then reports `mode:"steer", downgraded:true, running_tools`, the user bubble records the effective mode, and a `steer_ack` line explains the downgrade. Delivery writes a `steer_ack` activity stamped with the turn revision (`tool-boundary` / `new-turn`); the composer exposes both actions while generating, with an explicit confirm dialog for interrupt. Subagents get the same primitive: `subagent.Config.PendingNotes` feeds the child's `QueryInput`, the delegation registry holds a drain-once per-child queue, and `POST /api/harness/delegations/{id}/{did}/insert` feeds it; undelivered child instructions are redirected to the parent with a "未送达" label. Never preempt a tool for a steer — only the explicit interrupt path aborts the turn.

Subagents are **unbounded** — no wall clock ever kills them; the model observes its own progress, and only an explicit stop or process shutdown cancels a child (ADR-0014). Live progress: `subagent.Config.OnEvent`/`OnAgentID` tap the child's stream into `delegation.Registry` (`LiveDelta`/`LiveTool`/`ResetLive`); the workers and subagent-detail endpoints return `live`/`live_tool`/`live_kind`, and the panel polls the running detail every 1.5 s so no refresh is needed. Live preview is ephemeral (not journaled); the sidechain transcript stays the durable record.

Subagent concurrency is capped per conversation by `subagent_max_parallel` (Settings → 运行开关; 0 = unlimited). Opening dispatch policy `subagent_opening_mode` (same page; ADR-0008): `auto` (default, model decides by rubric) | `confirm` (first task-like message pops an allow/deny dialog before sending; deny withholds the Agent tool that turn) | `off` (Agent tool withheld every turn). Enforcement is by tool absence in `ChatStream`, not prompt wording. The cap is enforced in `delegation.Registry.TryStart`; when hit, the Agent tool returns an error telling the model to wait. Settings → 运行开关 exposes traffic capture, traffic binding, body recording, AI title, the subagent cap and the opening mode; web search, IM push and the task-concurrency cap were removed from this page. LLM routing/failover was removed outright (ADR-0015): there is one active model per conversation, no chain, rotation or breaker. Settings → 供应商与模型 has **providers as persistent connection containers**: models can be added/deleted freely, deleting a model never deletes its provider, deleting the active model promotes a survivor (or leaves the app unconfigured when it was the last one), and a provider can only be deleted once it is empty. The 会话日志 panel reads `/api/llm/usage` (the always-on `llm_usage` ledger), not `llm_records`, which is empty unless body recording is enabled.

Conversations can also report findings: `ChatAgent` gets a `report_finding` tool backed by `db.RecordStandaloneFinding` (no task/exploration node; `findings.conversation_id` carries attribution). Subagents inherit it through the parent tool pool. The findings panel shows these rows with "对话 #id"; the unassigned-task filter includes them.

Conversations get the HARNESS observation surface too: `openConversationTurn` allocates a revision (`conversation_revisions`, `conversations.revision`) and snapshots the session workspace per turn; every activity is stamped via `AppendConvActivityRev`. Turn rollback (ADR-0011) merges message and file undo: `POST /api/conversations/{id}/rollback` always deletes the last human turn + later activities/revisions, truncates the transcript, and returns the message as a draft; `restore_files=true` additionally restores that turn's pre-turn checkpoint. There is **no standalone checkpoint endpoint or tab** — the checkpoint snapshot is only the file half of turn rollback. `GET /api/conversations/{id}/trajectory|replay` reuse `replay.Build` + `trajectory.Build` — same code paths as tasks, keyed by conversation. The topbar tabs are 对话/用量/发现/轨迹.

Chat attachments (ADR-0012): `POST /api/conversations/{id}/upload` stores files under the session `uploads/`, and the user message carries an absolute-path manifest the agent reads with Read/Bash. There is no vision/multimodal path (owner decision 2026-12-09): images are ordinary files (the UI shows a thumbnail), never `image` blocks — no model capability flag and no image serialization in the Norma model interface.

Storage management (Settings → 存储管理, `server/storage.go`): lists `<data>` entries with size + mtime and per-category occupancy, and offers batch permanent-delete / trash / copy / move. Trash lives under `<data>/trash/<unix>-<category>-<name>` and is restorable — restore tolerates an empty placeholder dir recreated by a live viewer. Paths are validated against the category root (no separators, `..`, or escapes). This is FILE-level only: deleting here never removes the DB conversation/task record. **Traffic entries are special**: the embedded recorder keeps `<data>/traffic/_index/index.sqlite` open (WAL), so any delete/trash/copy/move/restore touching a `traffic` entry pauses the recorder first (`Manager.PauseTraffic` stops the proxy listener and closes the SQLite index), performs the filesystem operation, then recreates and restarts it. A restart failure is logged and returned as a `warning` in the response (the UI shows it) — capture must never be left silently off. The usage panel's HeatGrid (`GET /api/tokens/daily`) merges task `activity` and `conversation_activities` result rows.

Layout: the left rail and right panel are user-resizable drag handles (`--w-sidebar` / `--w-panel` inline vars, persisted as `artex.railW` / `artex.panelW`, clamped so the main column stays usable). Subagent detail reuses the main transcript idioms: tool calls folded by default, assistant text rendered as Markdown.

Context sizing: the budget endpoint and the runner must resolve the window the same way (pin/agent binding → global active profile → default). The usage panel deliberately hides the raw window number; The HARNESS runner (`ChatAgent`) compacts at **80%** of the resolved window via `TuneHarnessCompaction` and continues silently.

Meter semantics (important — two bugs already fixed here): usage counters are cumulative per run and the terminal `result` row DUPLICATES the last `usage` row, so `LatestConvUsage` picks the previous *distinct* sample (else delta=0 → tok/s always 0 and a frozen %). The provider only reports usage at the END of each model turn, so the composer ALSO derives a live tok/s estimate from the streaming draft (~3.5 chars/token, smoothed) and shows it as `≈N tok/s` until a measured value lands. Subagents are independent contexts: their LLM calls are tagged `worker="subagent"` via `llmrec.WithWorker` (`subagentWrapContext`) and must NOT be folded into the parent conversation's meter. Conversation turns tag every call with `task_id=conv-<id>` in the always-on `llm_usage` ledger (subagents inherit the context), and cancellations are recorded as `canceled` rather than `error`, so per-conversation cost and clean shutdowns stay attributable.

LLM streams are **idle-bounded**: `http.Transport.ResponseHeaderTimeout` stops at the response headers, so a gateway that answers `200` then stops emitting bytes used to hang the turn indefinitely (observed as 0-token 4–12 minute calls). The provider wraps the response body with an idle timeout (`HARNESS_LLM_IDLE_TIMEOUT`, default `180s` for remote endpoints; local endpoints stay unbounded unless set explicitly; `0`/`off` disables; malformed values keep the default), turning the hang into a normal stream error that the per-profile retry ladder can act on.

On Windows the tool executor is Git Bash by default — Settings → 运行环境 detects it first, and `git_bash_path` lets the operator save any existing shell (native Explorer picker `POST /api/settings/git-bash/pick`, plus a restricted in-app browser). Path resolution lives in `third_party/norma/tool/shell.go`. The same section exposes `global_proxy`: target traffic, LLM and web search (when no per-profile/search proxy is set) fall back to it, and saving applies without a process restart. LLM calls never proxy loopback/private/single-label hosts (`agent.ProxyFuncFor` bypass — a remote proxy would dial its own loopback, the classic "local model configured but unreachable" failure); profile `base_url`/`proxy` are scheme-normalized at save time (`agent.ConfigFrom`), and local endpoints may omit the API key (`LocalNoKeySentinel`). `POST /api/llm/test` is the real-completion connection test; `/api/llm/models` only lists models and must never be presented as proof a profile can chat.

### Layer map

| Path | Responsibility |
|---|---|
| `cmd/artex/` | process entry, flags, signals, self-update, drain |
| `server/` | routes, JWT auth, DTOs, SSE log tail (`streamLogs`, 20s heartbeat), conversation scheduling (trigger queue), HARNESS observation APIs (files, budget, browser status, subagents, replay — all conversation-keyed since ADR-0007; checkpoint snapshots live inside rollback, not as an API) |
| `agent/` | provider construction (Anthropic/OpenAI/Responses directly through the independently maintained `norma/llm`), prompts (`promptcatalog.go`), tool assembly, compaction, ChatAgent; there is no host SDK mirror or conversion adapter (ADR-0017) |
| `harness/refusal/` | host-owned conservative refusal detection used by delegation status and offline evaluation; it does not switch models |
| `guard/` + `intercept/` | the PreToolUse veto chain: mechanical hard-deny, RoE scope, user intercept rules, LLM-judge fallback for pending approvals |
| `harness/` | runtime packages: `protocol` (Turn/Item/envelope with `revision`), `delegation` (registry + journal), `checkpoint`, `permission` (policy, not a second gate), `replay`, `trajectory`, `capability`. The task-era `browser` and `diff` packages were deleted with the old runtime (ADR-0007); browser status now comes from the browser MCP via `server/harness_browser.go` |
| `db/` | `schema.sql` (applied and migrated at startup) + domain stores; SQL belongs here only |
| `third_party/norma/` | pinned source snapshot of the independent `j5tv9nfzhn-hue/norma` Harness core, `replace`d in `go.mod`; tracked by `third_party/norma.lock.json`, never synchronized from the original author |
| `web/` | React console; `tokens.css` is the only visual source, `ui.jsx` is the primitive layer |

Agent turns flow: provider stream → `agent/capture.go` emits `db.Activity` → `server/conversations.go` persists it to `conversation_activities` → the client polls `GET .../messages?since=N`. A completed delegation notification re-enters as the next user message (`drainConvNotifications`), so the following turn resumes the work.

Disk: `<data>/sessions/conv-<id>/` session workspace (checkpoints under its `.harness-checkpoints/`), `transcripts/`, `delegations/conv-<id>/` (isolated dirs + `delegations.jsonl` journal), `evidence/blobs/`, `traffic/`. Historical task data stays at `tasks/<id>/` and `baselines/`.

## Invariants and traps

1. **The approval gate has one veto point.** It is the `HookRunner` installed on the conversational runner (`ChatAgent` guard hooks). Subagents must inherit the same hooks or they run ungated; without `CanUseTool`, every subagent Bash call is denied. `harness/permission` only decides ask/deny/allow policy for replay — it is not the gate.
2. **`activity.summary` is only a first-line index (cut at 200/400 chars); the full body is in `detail`.** Any UI that shows content must read `detail`. List endpoints omit `detail` deliberately; fetch it lazily.
3. **Failures must be visible.** No silent `catch {}`. A failed `AppendConvActivityRev` is logged explicitly (never swallowed); a failed delegation-notice write is logged too (the in-turn/next-turn injection still delivers the block). Frontend non-2xx responses go through `web/src/lib/auth.js` (`assertOk`/`errorText`) and render a reason plus retry.
4. **No fake controls.** If the backend lacks a capability, disable/annotate the control instead of faking it.
5. **One visual source.** New UI reads `web/src/tokens.css` and builds on `web/src/ui.jsx`. Don't add a library that brings its own palette/radii/shadows (Radix, sonner, cmdk, recharts were removed for this reason).
6. **In-process state is journaled or documented as lost.** Shutdown must drain conversations and delegations; after the timeout, kill detached subagents. Delegation journal entries left `running` across a restart restore as `interrupted` and are relaunched on the same record at startup (ADR-0006/0007); foreground ones are sealed failed.
7. **Schema migrations go at the tail of `db/schema.sql`** as `ALTER TABLE ... ADD COLUMN IF NOT EXISTS`; never edit historical statements.
8. **`TestMain` order:** validate `HARNESS_TEST_DB` first, then `ResetTestSchema`. Reversed, a `go test` wipes the dev database.
9. **Cursor compatibility:** keep the `since` cursor on both the conversation messages poll and the `/api/logs/stream` SSE (with its heartbeat). Clients expect no replays/losses. (AG-UI was removed with the task runtime in ADR-0007.)
10. **`server/console-app/` is intentionally committed** because `go:embed` needs it. Rebuild and commit it with any frontend change; never commit `web/node_modules/`, `data-harness/`, `harness-jwt.key`, `.env`, `*.log`, or built binaries.

## Adding things

New API endpoint: store method in `db/` → handler + `mux.HandleFunc` in `server/` → DTO in `server/dto.go` (never leak db structs) → test empty-result and permission-denied branches. New UI surface: confirm a real endpoint first, virtualize long lists with `@tanstack/react-virtual`, and give every failure a reason + retry.

Commit format: `<type>(<scope>): <what>`, body explains **why** (not what the diff shows). A bugfix commit must state the triggering input/state. Comments explain why, especially thresholds, ordering, and concurrency assumptions.

## Docs

- `README.md` — install/run (Chinese; current operational source of truth)
- `ARCHITECTURE.md`, `docs/16-ARCHITECTURE-DETAIL.md`, `docs/07-HARNESS-RUNTIME.md` — architecture and HARNESS runtime
- `docs/adr/` — accepted decisions, including why ARTEX is the execution base and why planner/worker was dropped
- `docs/RELEASE-ACCEPTANCE.md` — current conversation-only acceptance paths; 2026-12-07 pass is historical, not proof for the current build
- `.github/CI.md` — hard gates and the isolated-PostgreSQL checks

# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What this is

artex-harness is a single-process Go service for authorized security testing: an HTTP JSON API, an LLM agent runtime, and an embedded React 19 console in one binary. PostgreSQL holds tasks/conversations/activity/graph data; transcripts and task files go to a data directory. Derived from upstream ARTEX; AGPL-3.0, so a network deployment must expose corresponding source.

The Go module path is `github.com/Autumn-27/artex` (not `artex-harness`). Entry point: `./cmd/artex`. Go 1.26.3+; Node 20.19+/22.12+ only for the console.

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

DB integration tests (destructive; rebuilds the schema):

```bash
HARNESS_TEST_DB=artex_ci HARNESS_PG_DSN='<isolated test DB DSN>' \
  go test -p 1 ./db ./server ./agent -count=1 -timeout=10m
```

`HARNESS_TEST_DB` must equal the DSN's database name and must point at an isolated database — never a dev/prod DB. The `TestMain` guards in `db/`, `server/`, `agent/` check the name **before** wiping the schema.

Frontend: `(cd web && npm ci --no-audit --no-fund)` once, then `bash dev.sh` (API 8797, traffic proxy 8798, Vite 3020/app/). Tests: `npm --prefix web test` (Node built-in `node --test`, no extra deps). Any frontend change requires `make web` and committing the regenerated `server/console-app/` — CI fails if the committed artifact disagrees with source.

Docker: `bash install.sh docker` / `bash update.sh docker` (host-side cross-compile via `bash build.sh --target linux/amd64`; the image never builds code). Scripts use `GOTOOLCHAIN=local`.

CI skip: a commit message containing `[skip build]` (non-release) makes `gate` emit `build=false`, skipping the cross-compile and `finalize`; `frontend`/`backend` checks still run. Explicit-tag releases never skip. See `.github/CI.md`.

Runtime config: `HARNESS_PG_DSN` or `artex-harness.json` (not `.env`; `.env` is Compose-only). Flags: `-addr` (default `:8797`), `-proxy` (`127.0.0.1:8798`, traffic-recording MITM; `-proxy ""` disables), `-data`, `-open-browser`. `ARTEX_DEV_NO_AUTH=1` skips backend auth for local dev only; `HARNESS_RUN_BUDGET` (default `20m`) is the wall-clock cap per run. Deployment is single-instance, single-account — multiple instances must not share one database. Back up PostgreSQL and the data directory together; restart continuity needs both.

## Architecture

### Process shape

`cmd/artex/main.go` parses flags, runs the self-update bootstrap (exit code 75 is the "restart me" protocol the supervisor scripts act on), opens stores, then serves. Shutdown drains in-flight conversation turns and delegations for `HARNESS_SHUTDOWN_DRAIN` (default 30s) before cancelling; detached subagents are killed after the window. `server.Handler()` registers everything: `/api/*` behind CORS + JWT, `/app/` serving the embedded SPA, old paths 302 to `/app/`.

Auth is Bearer token or cookie; CORS is same-origin plus the `ARTEX_CORS_ORIGINS` allowlist (no `*`). Changing the admin password rotates `harness-jwt.key`, invalidating sessions.

### One product line: the conversation is the task

- **Conversation**: `POST /api/conversations`, no goal; the UI launches the run on a background context and the client polls `GET .../messages?since=N`. This is the ONLY execution surface since ADR-0007: `ChatAgent` (`agent/chat.go`) with all verbs, subagent delegation, and the HARNESS observation APIs keyed by conversation.
- **Task (ARTEX, removed)**: the task runtime (`Engine`/`harnessLoop`/`HarnessAgent`/`Manager.tasks`), all `/api/tasks*` routes, AG-UI, and task-scoped `/api/harness/*` variants were deleted in ADR-0007 — they are a different definition from the HARNESS conversation and must not be conflated again. The `tasks`/`explorations`/`activity` tables and the db layer stay as dormant history: findings keep their `task_id` attribution (panel filter/stats/groups read via LEFT JOINs), archived aggregates still count, and retest snapshots still join. There is no live-task concept left in settings either (`harness_runtime`, `constraints_inject_*`, `workers`, `task_concurrency_*`, plan heartbeat all removed); `subagent_max_parallel` and `agent_traffic_binding` are shared settings, not task settings.

Restart continuation (ADR-0006, conversation side): after a hard kill, conversations with a user activity but no following `result` row are re-driven at startup (`resumeInterruptedConversations` — original text if the turn never started, continuation instruction if it crashed mid-flight); background delegations journaled `running` restore as `interrupted` and are relaunched on the same record/workdir (`agent/delegation_resume.go`), and undelivered completion notifications are reconstructed from the journal (outbox ack). A graceful drain still finishes in-flight work first. Mid-generation token streams are never resumable (deltas are not persisted) — do not promise otherwise.

The console exposes **only conversations** — "the conversation is the task": model and reasoning depth are columns on `conversations` (`llm_profile_id`, `thinking_type`, `reasoning_effort`) and are applied per turn by the server. The workspace auto-opens a conversation on load so the welcome page is immediately chat-ready.

Console behavior worth preserving: the conversation list is polled while the page is mounted, so deletes, switches and background run state update in place (never require a reload); tool calls render collapsed by default (a fold, not a truncation) and expand on click. Thinking blocks are collapsible (default from Settings → 外观). The transcript releases sticky-bottom immediately on wheel-up and "jump to bottom" pins across frames until the virtual list stops growing. Conversation-scoped workbench/search/context-meter use `/api/conversations/{id}/files|file|exec|search|budget` on the session workspace, so those topbar panels stay usable without a task.

Conversations can delegate: `ChatAgent` exposes the same `Agent` tool (`general` / `explore` / `verify`) as HARNESS tasks, with foreground or `run_in_background`. Background runs live in the shared delegation registry keyed `conv-<id>` (output under `delegations/conv-<id>/`), are detached from the parent turn, and deliver a `<task-notification>` as the next user message (`server/conversation_notifications.go` queues it while busy). The Subagents panel / stop / detail endpoints accept either a task or a conversation id; background sidechains get `transcript.WithSessionID(ctx, "conv-<id>")` so the detail view can find them. Never make a subagent's completion block the parent turn.

Subagents are **unbounded by default** — they must not be silently killed by a wall clock; the model observes its own progress. `HARNESS_SUBAGENT_TIMEOUT` (e.g. `30m`; `off`/`0` = unlimited) imposes an optional operator ceiling. Live progress: `subagent.Config.OnEvent`/`OnAgentID` tap the child's stream into `delegation.Registry` (`LiveDelta`/`LiveTool`/`ResetLive`); the workers and subagent-detail endpoints return `live`/`live_tool`/`live_kind`, and the panel polls the running detail every 1.5 s so no refresh is needed. Live preview is ephemeral (not journaled); the sidechain transcript stays the durable record.

Subagent concurrency is capped per conversation by `subagent_max_parallel` (Settings → 运行开关; 0 = unlimited). Opening dispatch policy `subagent_opening_mode` (same page; ADR-0008): `auto` (default, model decides by rubric) | `confirm` (first task-like message pops an allow/deny dialog before sending; deny withholds the Agent tool that turn) | `off` (Agent tool withheld every turn). Enforcement is by tool absence in `ChatStream`, not prompt wording. The cap is enforced in `delegation.Registry.TryStart`; when hit, the Agent tool returns an error telling the model to wait. Settings → 运行开关 only exposes operational toggles (traffic capture, traffic binding, LLM failover, body recording) plus the subagent cap — web search, IM push and the task-concurrency cap were removed from this page. The 会话日志 panel reads `/api/llm/usage` (the always-on `llm_usage` ledger), not `llm_records`, which is empty unless body recording is enabled.

Conversations can also report findings: `ChatAgent` gets a `report_finding` tool backed by `db.RecordStandaloneFinding` (no task/exploration node; `findings.conversation_id` carries attribution). Subagents inherit it through the parent tool pool. The findings panel shows these rows with "对话 #id"; the unassigned-task filter includes them.

Conversations get the HARNESS observation surface too: `openConversationTurn` allocates a revision (`conversation_revisions`, `conversations.revision`) and snapshots the session workspace per turn; every activity is stamped via `AppendConvActivityRev`. `GET /api/conversations/{id}/trajectory|replay|checkpoints` reuse `replay.Build` + `trajectory.Build` and `harness/checkpoint` — same code paths as tasks, keyed by conversation. The 轨迹/检查点 tabs in the topbar are enabled and route to these.

Storage management (Settings → 存储管理, `server/storage.go`): lists `<data>` entries with size + mtime and per-category occupancy, and offers batch permanent-delete / trash / copy / move. Trash lives under `<data>/trash/<unix>-<category>-<name>` and is restorable — restore tolerates an empty placeholder dir recreated by a live viewer. Paths are validated against the category root (no separators, `..`, or escapes). This is FILE-level only: deleting here never removes the DB conversation/task record. The usage panel's HeatGrid (`GET /api/tokens/daily`) merges task `activity` and `conversation_activities` result rows.

Layout: the left rail and right panel are user-resizable drag handles (`--w-sidebar` / `--w-panel` inline vars, persisted as `artex.railW` / `artex.panelW`, clamped so the main column stays usable). Subagent detail reuses the main transcript idioms: tool calls folded by default, assistant text rendered as Markdown.

Context sizing: the budget endpoint and the runner must resolve the window the same way (pin/agent binding → global active profile → default). The usage panel deliberately hides the raw window number; The HARNESS runner (`ChatAgent`) compacts at **80%** of the resolved window via `TuneHarnessCompaction` and continues silently.

Meter semantics (important — two bugs already fixed here): usage counters are cumulative per run and the terminal `result` row DUPLICATES the last `usage` row, so `LatestConvUsage` picks the previous *distinct* sample (else delta=0 → tok/s always 0 and a frozen %). The provider only reports usage at the END of each model turn, so the composer ALSO derives a live tok/s estimate from the streaming draft (~3.5 chars/token, smoothed) and shows it as `≈N tok/s` until a measured value lands. Subagents are independent contexts: their LLM calls are tagged `worker="subagent"` via `llmrec.WithWorker` (`subagentWrapContext`) and must NOT be folded into the parent conversation's meter.

On Windows the tool executor is Git Bash by default — Settings → 运行环境 detects it first, and `git_bash_path` lets the operator save any existing shell (native Explorer picker `POST /api/settings/git-bash/pick`, plus a restricted in-app browser). Path resolution lives in `third_party/norma/tool/shell.go`. The same section exposes `global_proxy`: target traffic, LLM and web search (when no per-profile/search proxy is set) fall back to it, and saving applies without a process restart. LLM calls never proxy loopback/private/single-label hosts (`agent.ProxyFuncFor` bypass — a remote proxy would dial its own loopback, the classic "local model configured but unreachable" failure); profile `base_url`/`proxy` are scheme-normalized at save time (`agent.ConfigFrom`), and local endpoints may omit the API key (`LocalNoKeySentinel`). `POST /api/llm/test` is the real-completion connection test; `/api/llm/models` only lists models and must never be presented as proof a profile can chat.

### Layer map

| Path | Responsibility |
|---|---|
| `cmd/artex/` | process entry, flags, signals, self-update, drain |
| `server/` | routes, JWT auth, DTOs, SSE log tail (`streamLogs`, 15s heartbeat), conversation scheduling (trigger queue), HARNESS observation APIs (files, budget, browser status, subagents, replay, checkpoints — all conversation-keyed since ADR-0007) |
| `agent/` | provider construction (Anthropic or OpenAI wire formats, via the `agentsdk` seam — see below), prompts (`promptcatalog.go`), tool assembly, compaction, ChatAgent |
| `agentsdk/` | host-owned Agent SDK abstraction (message model, Provider interface, stream accumulator, compaction-boundary helpers). `agentsdk/normabackend/` is the adapter that owns `norma/llm` construction/conversion; everything else works in agentsdk types and converts at the remaining norma boundaries (`agentcore.Options.Provider`, `subagent.Config`, `harness.QueryDeps`, transcript records, browser screenshot blocks) |
| `guard/` + `intercept/` | the PreToolUse veto chain: mechanical hard-deny, RoE scope, user intercept rules, LLM-judge fallback for pending approvals |
| `harness/` | runtime packages: `protocol` (Turn/Item/envelope with `revision`), `browser` (per-task MCP sessions), `delegation` (registry + journal), `checkpoint`, `diff`, `permission` (policy, not a second gate), `replay`, `trajectory`, `capability` |
| `db/` | `schema.sql` (applied and migrated at startup) + domain stores; SQL belongs here only |
| `third_party/norma/` | vendored agent SDK, `replace`d in `go.mod`; local patches add Windows shell detection and override hooks |
| `web/` | React console; `tokens.css` is the only visual source, `ui.jsx` is the primitive layer |

Agent turns flow: provider stream → `agent/capture.go` emits `db.Activity` → `server/conversations.go` persists it to `conversation_activities` → the client polls `GET .../messages?since=N`. A completed delegation notification re-enters as the next user message (`drainConvNotifications`), so the following turn resumes the work.

Disk: `<data>/tasks/<id>/` workspace, `baselines/`, `checkpoints/`, `transcripts/`, `delegations/` (isolated dirs + `delegations.jsonl` journal), `browser/<sha256>.png`, `evidence/blobs/`, `traffic/`.

## Invariants and traps

1. **The approval gate has one veto point.** It is the `HookRunner` installed on the conversational runner (`ChatAgent` guard hooks). Subagents must inherit the same hooks or they run ungated; without `CanUseTool`, every subagent Bash call is denied. `harness/permission` only decides ask/deny/allow policy for replay — it is not the gate.
2. **`activity.summary` is only a first-line index (cut at 200/400 chars); the full body is in `detail`.** Any UI that shows content must read `detail`. List endpoints omit `detail` deliberately; fetch it lazily.
3. **Failures must be visible.** No silent `catch {}`. Activity writes retry then log explicitly. Frontend non-2xx responses go through `web/src/lib/auth.js` (`assertOk`/`errorText`) and render a reason plus retry.
4. **No fake controls.** If the backend lacks a capability, disable/annotate the control instead of faking it.
5. **One visual source.** New UI reads `web/src/tokens.css` and builds on `web/src/ui.jsx`. Don't add a library that brings its own palette/radii/shadows (Radix, sonner, cmdk, recharts were removed for this reason).
6. **In-process state is journaled or documented as lost.** Shutdown must drain conversations and delegations; after the timeout, kill detached subagents. Delegation journal entries left `running` across a restart restore as `interrupted` and are relaunched on the same record at startup (ADR-0006/0007); foreground ones are sealed failed.
7. **Schema migrations go at the tail of `db/schema.sql`** as `ALTER TABLE ... ADD COLUMN IF NOT EXISTS`; never edit historical statements.
8. **`TestMain` order:** validate `HARNESS_TEST_DB` first, then `ResetTestSchema`. Reversed, a `go test` wipes the dev database.
9. **AG-UI/SSE compatibility:** keep the `since` cursor, heartbeat, and unknown-kind passthrough. Clients seq-merge by revision and expect no replays/losses.
10. **`server/console-app/` is intentionally committed** because `go:embed` needs it. Rebuild and commit it with any frontend change; never commit `web/node_modules/`, `data-harness/`, `harness-jwt.key`, `.env`, `*.log`, or built binaries.

## Adding things

New API endpoint: store method in `db/` → handler + `mux.HandleFunc` in `server/` → DTO in `server/dto.go` (never leak db structs) → test empty-result and permission-denied branches. New UI surface: confirm a real endpoint first, virtualize long lists with `@tanstack/react-virtual`, and give every failure a reason + retry.

Commit format: `<type>(<scope>): <what>`, body explains **why** (not what the diff shows). A bugfix commit must state the triggering input/state. Comments explain why, especially thresholds, ordering, and concurrency assumptions.

## Docs

- `README.md` — install/run (Chinese; current operational source of truth)
- `ARCHITECTURE.md`, `docs/16-ARCHITECTURE-DETAIL.md`, `docs/07-HARNESS-RUNTIME.md` — architecture and HARNESS runtime
- `docs/adr/` — accepted decisions, including why ARTEX is the execution base and why planner/worker was dropped
- `docs/RELEASE-ACCEPTANCE.md` — six manual acceptance paths (owner-confirmed passed, 2026-12-07)
- `.github/CI.md` — hard gates and the isolated-PostgreSQL checks

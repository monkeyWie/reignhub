# Agent provider design

Reference reviewed: [T3 Code](https://github.com/pingdotgg/t3code/tree/295a0a7332aa1b0cc2f737dae71bd5e607a6ebb9), 2026-11-16. Launch entries for Cursor, Muse, Gemini and Claude were also checked against the [official ACP Registry](https://cdn.agentclientprotocol.com/registry/v1/latest/registry.json).

## What we adopt

| T3 Code design                                     | ReignHub application                                                                                                                                  |
| -------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------- |
| Driver metadata separate from provider instances   | Agent presets plus stable, configurable instance IDs. Each instance has an independent runtime map and event log.                                     |
| Native adapters emit shared domain events          | Codex, ACP and Pi emit the existing Provider sessions, turns, items, approvals and streaming events. Native and Web controllers keep one NSGo UI.     |
| ACP protocol layer shared across compatible agents | Use `coder/acp-go-sdk`, not separate JSON-RPC implementations per brand. Negotiate ACP v1; do not advertise v2 preview support.                       |
| Models and capabilities belong to the live runtime | Read ACP prompt capabilities and per-session config; preserve Pi provider/model identity as a JSON pair. Unsupported steering is disabled.            |
| Native session identity separate from app identity | Random ReignHub IDs for owned conversations; deterministic provider/native ID hashes for imported ACP sessions. Persist the native reference locally. |
| Native discovery is distinct from message loading  | Discover ACP session metadata at most once a minute; only restore history when opened. Existing controller caches remain local-first.                 |
| Long-running work belongs to the host              | Prompt goroutines use host lifetime, not the controller RPC context. A remote disconnect does not cancel the task.                                    |
| Agent-owned permissions are surfaced explicitly    | Exact ACP option IDs; never reinterpret “always” as a one-time grant. Pi non-read-only tool hook uses its extension confirmation API.                 |

Sources: [driver and instances](https://github.com/pingdotgg/t3code/blob/295a0a7332aa1b0cc2f737dae71bd5e607a6ebb9/packages/provider-core/src/server/driver.ts), [provider boundary](https://github.com/pingdotgg/t3code/blob/295a0a7332aa1b0cc2f737dae71bd5e607a6ebb9/packages/provider-core/src/server/ProviderAdapter.ts), [built-in drivers](https://github.com/pingdotgg/t3code/blob/295a0a7332aa1b0cc2f737dae71bd5e607a6ebb9/apps/server/src/provider/builtInDrivers.ts), [ACP behavior](https://github.com/pingdotgg/t3code/blob/295a0a7332aa1b0cc2f737dae71bd5e607a6ebb9/docs/user/providers-acp.md), [Pi RPC framing](https://github.com/pingdotgg/t3code/blob/295a0a7332aa1b0cc2f737dae71bd5e607a6ebb9/packages/provider-pi/src/server/rpc.ts).

Session renaming uses Codex's native `thread/name/set`. Managed Agents persist the
chosen display title in the host's session catalogue and retain it through
native history refreshes and host restarts.

## Project management

The host dispatches project reads, creation, edits and cross-Agent synchronization through `provider.ProjectManager`. Codex uses its app-server project API, and starts the thread with the confirmed native project ID and workspace roots. Managed adapters persist their project definitions per Provider instance and apply the primary directory when starting a session. ZCode and ACP Agents advertising additional directory support receive the other roots on session creation and restore. Pi receives the additional paths in its appended system prompt. ACP Agents without directory negotiation and standalone ZCode receive the paths as context subject to their ordinary tool permissions. Existing execution processes keep their working directory. Edits apply to subsequent session creation and are reconciled with the destination when switching Agents.

For remote delegation with several matched repositories, `provider.WorkspaceCreator`
opens one session using the selected roots in order. The first is the working
directory. Codex confirms the exact `runtimeWorkspaceRoots` without a native
project ID. Managed adapters retain the roots on the session and use their
normal additional-directory support. The session has no native project
assignment and the host creates no project catalogue entry.

## Runtime boundary

```mermaid
flowchart LR
  Desktop[Desktop controller] --> UI[Shared NSGo UI]
  Mobile[Android controller] --> UI
  Web[WebAssembly controller] --> UI
  UI --> Call[Common controller Caller]
  Call --> Local[In-process dispatcher]
  Call --> RPC[Authenticated encrypted device RPC]
  Local --> Providers[Provider API on host]
  RPC --> Providers
  Providers --> Codex[Codex IPC and private app-server]
  Providers --> ACP[Go ACP SDK]
  Providers --> ZCode[ZCode Protocol and native CLI]
  Providers --> Pi[Pi native RPC]
  ACP --> Commands[Configured local ACP executables]
  Pi --> PiCLI[pi --mode rpc]
  Providers --> SQLite[Local session index and lazy history]
```

No change to Worker signaling, pairing, relay or policy interfaces is needed. The private service consumes the same provider metadata through the public transport boundary. Executables, arguments and environment values are local host configuration, never remote session parameters. `host.*` remains blocked by `HandleRemote`.

## Transport coverage

Codex uses one Provider for App, CLI and VS Code sessions, routing writes to the current IPC owner and using a private app-server for reads and new sessions. See the [Codex reference](../../internal/codex/README.md). Claude Code, Cursor, OpenCode, Grok Build, Antigravity, Kiro, Muse Code, DeepSeek Harness and Gemini CLI use ACP launch presets. Pi uses native RPC and an injected local approval extension.

T3 Code uses dedicated SDKs for Cursor and Muse. We use their currently published official ACP entry points (`cursor-agent acp`, `muse acp` with `MUSE_EXPERIMENTAL_ACP=on`) to keep the host free of an additional JavaScript SDK runtime and reuse the same protocol and UI. This covers portable ACP features, not every SDK-specific T3 feature.

Local command configuration takes effect after restarting ReignHub. The dispatcher provider map stays immutable after startup, avoiding concurrent map mutation while paired clients issue requests. Multiple instance IDs do not imply isolated Agent credentials; use the Agent's own home/environment settings for that.

On macOS the host reads PATH from the user's interactive login shell in the
background at startup. Managed Agents use its absolute directories in shell
order for both command discovery and subprocesses, then the inherited PATH
and standard install directories. If shell initialization fails or times out,
the inherited PATH and install directories remain available. An explicit Agent
PATH takes precedence. Installing a CLI in a searched directory is picked up by
the next availability check.

Integrations default enabled. `Status.enabled` reports the host's persisted local
choice independently of installation and readiness; disabled Providers report
`state: "disabled"` and reject new calls. Each installed/configured adapter
initializes independently without sending a prompt. The local-only
`host.agent.enabled` request takes `provider` and `enabled`; disabling cancels
pending setup without interrupting already accepted tasks or deleting history.
Home and settings share a switch per Agent, disabled when unavailable, plus
installation or setup guidance. Readiness does not require a manual Enable flow.
See [lifecycle](../engineering/architecture.md).

This adds endpoint metadata and a local host action, not a public service route.
Both `internal/relay` and `packages/worker-core/src/room.ts` continue forwarding
opaque encrypted frames and need no implementation edit. The Go status and
TypeScript Provider declaration remain aligned.

## Per-session write access

Each Provider owns the decision to write a native session. It can report
`Session.WriteAccess` in the directory and `StreamBatch.WriteAccess` on a
read-only probe. Managed adapters can implement
`provider.SessionWriteAccessReader` for native checks. A write refused because
the session is read-only returns `provider.ErrSessionReadOnly` before sending.
Controllers scope observations by device, Provider and session. The shared
composer keeps the draft and history available while the writer changes.
See the [endpoint contract](protocol.md) for probe and recovery semantics.

## ZCode native conversations

The host discovers local interactive and forked conversations through
`zcode app-server` (ZCode Protocol over stdio) and keeps the original ZCode
session ID. Opening history uses forward pages of `session/messages` and imports
visible user and assistant text only; reasoning, hidden and synthetic messages
stay in ZCode. A directory refresh, at most once a minute, picks up changes made
in ZCode Desktop. macOS runs the bundled CLI through the app's background
`ZCode Helper` when no `zcode` command is installed. This keeps discovery,
model queries and session executors out of the Dock. The preset names the provider table the runtime boots
from, so a table refreshed by Desktop keeps its models.

### Account models

A hosted app-server owns no account overlay. ZCode Desktop pushes one for the
agents it hosts, so subscription models stay missing until a host does the
same. Each app-server process receives `provider/updateAccountConfig` on
startup, and the long-lived reader pushes again after a login or logout. The
overlay is derived from the provider table and the connection information in the provider's private login directory.
Credential values never enter it, so model discovery needs no secret. The push
is best effort: an older runtime without the method or an unknown provider
table leaves personal models usable and only account models missing.

The composer lists models reported for the selected workspace, addresses each
by provider ID and model ID and changes it with `session/setModel`. Each model
offers its own ordered `reasoning.levels`. The active session's `thoughtLevel`
governs its available choices and current effort. Cold reads use a temporary
deferred session for the catalogue and take the selected model and effort from
the original directory row without opening the conversation. An effort change
uses `session/setThoughtLevel` and must confirm the session, model and level.
When a settings reply lists just the current model, the host retains the other
catalogue entries.

### Write access

One function decides whether a conversation may be submitted to. Interactive
and forked conversations are writable only while ZCode reports `idle`,
`completed` or `error`; running, waiting, paused and unrecognized statuses, and
every other session kind, are read-only. Directory rows, the read-only probe,
the send guard, composer settings and the lookup before a resume all read that
decision, so the list, the composer and the send guard cannot disagree.
Before resuming, the host checks the directory again. If the resume response
reports a newly busy conversation, the executor exits before subscribing or
sending.

Desktop can remain open while ReignHub writes. ZCode 4.1.2 can report an active
session as idle to a separate process, and its "already running" refusal is
per process, so the directory cannot arbitrate simultaneous turns across
clients. The interrupt action targets only the turn started by ReignHub.

### Turns and outcomes

Sending a prompt resumes the native conversation in a private executor, which
subscribes to its event stream, submits the turn and closes after the terminal
event. On ZCode runtimes that expose the v4 command gateway (verified at
startup with a read-only `v4/commands/query` clock probe), the host prefers
`v4/command` (`sendText` with `requestedDelivery: "startNow"` for initial
turns, `requestedDelivery: "guide"` for mid-turn steering and `stop` for
cancellation) and advertises `steer: true` alongside `queueInput: true`. When
the runtime does not implement v4 (`-32601` Method not found or an older CLI),
it falls back cleanly to v1 `session/send` and `session/stop` with
`steer: false` and `queueInput: true`. Tool calls appear as activity titled by
an input a reader recognizes; outputs never do, and a nested sub-agent's calls
stay behind the agent card that owns them. A stop is repeated every half
second, at most ten times, until the turn ends.

ZCode accepts session-scoped images and files. The host resolves upload IDs
to local files and passes v4 attachment references (`ref`, `fileName`, `mime`,
`bytes`) to `v4/command` `sendText`, typed `attachments` to v1 `session/send`,
or repeated `--attach` arguments inside the standalone process. Mid-turn steer
does not accept attachments; users can still queue inputs with attachments for
the next turn. A paperclip marks an
attachment-only input for runtimes requiring text. Native history can omit
attachment metadata. Restore only locally recorded references when the session,
turn position and user text match, removing the marker for display.

For managed Agents (`zcode`, `pi`, and `acp`) the host accepts up to 32 pending
inputs per session (512 KiB of text total, 64 attachments per entry) during
ReignHub-owned turns. It persists the ordered inputs in managed session
metadata, publishes queue previews and rechecks write access and upload scope
before each dispatch. The head leaves the queue in the history write that
starts its turn, before the native submission. A successful turn advances
the queue even with no connected controller. Interruption, failure, loss of
the executor or host restart pauses remaining entries until explicit resume.
A submission with an unknown outcome is never queued again.

The outcome of a submission is never guessed. A refusal the runtime delivered
maps to a failure code: `sessionBusy` for "already running", and the existing
model and login codes for recognized errors. A submission with no
acknowledgement, or a response without an acceptance decision, is
`sendUnconfirmed` and is never retried, because the prompt
may already be running. An accepted prompt whose executor then disappears is
`replyDisconnected`; the reply that arrived is kept. Controllers render the
code as the turn's feedback. A terminal result received before disconnect
remains authoritative. A cancellation reported by ZCode ends the turn as
interrupted. Native error text can carry request material and
stays inside the adapter.

Live credential refusals and failed assistant messages imported from ZCode
history share the same error mapping, including replies with no visible text.
An unreachable authorization service reports `agentAuthNetworkError`, a
timeout reports `agentAuthTimeout`, HTTP 5xx reports `agentAuthUnavailable`
and HTTP 429 reports `rateLimitExceeded`. None of these failures establishes
login expiry or triggers another submission.

### Service failures and quota recovery

Adapters translate a definite refusal into a [shared code](../../internal/provider/failure.go)
for the RPC response, failed turn and live events. Only the dedicated error
fields are evidence. Keep prompts, tool output, credentials and native error
bodies out of diagnostics. A transport failure with uncertain delivery retains
its existing no-replay semantics.

- [Codex](https://github.com/openai/codex/blob/main/codex-rs/protocol/src/error.rs)
  groups several billing failures under `usageLimitExceeded`. Fixed messages
  distinguish an unsupported plan, depleted workspace credits, a spend cap
  and an ambiguous billing problem. A session budget is separate.
- [ZCode](https://docs.bigmodel.cn/cn/api/api-code) and
  [Z.AI](https://docs.z.ai/api-reference/api-code) carry numeric business
  codes, including nested provider attribution. Codes 1309 and 1314 identify
  expired plans, 1113 indicates insufficient balance and 1311 identifies a
  model outside the plan.
- ACP uses structured request errors. Claude's rejected rate window can
  supply the first account-bound Usage observation. Google adapters read
  `ErrorInfo.reason` to distinguish quota, throttling and capacity. A bare
  HTTP 429 cannot establish a reset time or plan expiry.
- [Pi](https://github.com/earendil-works/pi/blob/main/packages/coding-agent/docs/rpc.md)
  reports SDK failures in the assistant error field. Wait for `agent_settled`
  to determine the final result across internal retries. Preserve recognized
  causes in imported history. A failure code alone cannot enable Usage.

On reopening an interrupted single-turn session after host restart, check its
original ZCode session without resuming it. Only an explicit completed status
and a single successful turn with a visible assistant reply can replace the
interruption. Idle status, tool activity or partial text alone cannot prove
completion.

### Requests from the runtime

The runtime asks its client before it can proceed:

- Runtime preferences: questions reach the controller instead of being resolved
  server-side, memory follows the Desktop setting and sub-agents stay inside
  the turn that owns them. A runtime that rejects a newer key gets the older
  preference set.
- Permission: only one-time allow and deny reach the controller. Session and
  project grants change what ZCode asks later and stay with the user in ZCode.
- User input: plan approval and questions use the shared question forms.
- Request credentials and the credential cipher: sent before every
  account-model request, see below.
- Official cloud tool authentication: declined, so the tool reports its own
  error.

### Account credentials

The local Agents list offers authorization for an installed ZCode provider with an empty login. Activating the inline link calls `host.agent.authorize` and opens the HTTPS URL returned by `zcode login --no-browser`. One CLI process polls per provider, with a five-minute limit. The local provider status reports `authorizationState` while the CLI waits for browser consent and while the host saves the login. On failure it supplies a fixed category for retry. The Agents list clears the in-progress status after the CLI completes and the host obtains and stores the business token. The login URL lives only in memory. Polling the Agents list observes authorization without starting a login. On Z.AI sign-in the host exchanges the browser grant for a business token and persists it encrypted in the provider's private login directory, bound to that grant. A valid business token can obtain project credentials across process restarts and browser-grant expiry. The next model request reports `agentLoginExpired` when both credentials are unusable and the browser grant has expired. Imported history retains a failed assistant outcome even when the model produced no visible reply text.

Each provider has a private credential file and managed cipher secret in the host data directory. The official CLI writes its browser grant using `ZCODE_CREDENTIALS_FILE` and `ZCODE_CREDENTIAL_SECRET_FILE`. Its personal model configuration also lives in this directory. The native app-server uses these credentials alongside the existing Desktop session directory and original session IDs. Model requests exchange the grant for a short-lived project token, cached in memory. Credential and token failures reach the controller as fixed error codes.

## Project identity across Agents

All session metadata carries `projectDir` (the project used for grouping) and
`cwd` (the actual execution directory). The host normalizes `projectDir` once at
the common API/sync boundary for every provider: an adapter's explicit project
directory wins, followed by its native project root, then the Git repository's
main directory for linked worktrees, and finally the working directory. Git and
symlink resolution use the host filesystem without launching a Git subprocess.

A session explicitly assigned by its Agent to a project with at least two
distinct configured roots groups by device, Provider and native project ID.
Mirrors use the source Provider and project ID on the same host. The host sets `projectAssigned` only for confirmed membership. Directory
containment alone cannot establish it. The controller normalizes host path
syntax when counting roots. Single-root projects and sessions with unknown
membership or roots use the ordinary grouping rule. A matching `projectKey`
groups them across devices and Agents. Without that key, the group is scoped
to the device and normalized `projectDir || cwd`. Display names prefer the
Agent's project name, followed by the directory basename. The sidebar and its
project filter use the same identity.

The same metadata is returned in the first session page, incremental catalogue,
new-session response and transcript snapshot, and remains available offline in
the controller's existing cache. No Agent-specific grouping or filesystem
inspection runs on the controller.

The host also computes an optional opaque `projectKey` from a network Git origin
and repository-relative project directory. Equivalent SSH/HTTPS origins merge
across machines; origin credentials, query strings and fragments never leave the
host. Nonstandard ports remain distinct. No network access or Git process is used.
Unversioned/local-only origins fall back to device-scoped paths. Explicit separate
worktree roots outside the main repository retain device-local identity.

Optional `project.roots` retains an Agent's complete configured directory list;
`project.root` remains its primary directory. Optional `gitInfo` describes
the session's actual `cwd`: `branch` is a local branch name, `commit` is a full
detached-HEAD object ID, and `repository` is a credential-free host/path display
name. The shared workspace resolver reads bounded Git metadata files once per
checkout per request, using a linked worktree's own HEAD and its common config.
It performs no Git subprocess, network request, write or hover-triggered polling.
Missing/unreadable data is omitted; no default branch is invented. A later
catalogue request picks up branch changes without changing conversation timing.
First pages, deltas and transcript responses use the same host enrichment;
controllers keep the received metadata in their existing caches. Remote hosts
must be updated to supply these optional fields. Go/Worker relays still forward
opaque ciphertext and need no service changes.

`createdAt` and `updatedAt` are Unix milliseconds. Codex app-server seconds are
normalized; IPC dates are decoded before normalization. ReignHub-owned ACP/Pi
sessions record creation when created. Imported Agents that do not supply creation
time use zero (unknown); controllers sort them last with stable identity order,
never by last update. Metadata flows through the same local and remote boundaries.

Pi reply items carry the native message timestamp in live events and saved
history. For live streams that omit it, record the time of the first text
delta and accept a native timestamp arriving at message end. For older cached
replies, a unique text match in the original Pi session can restore the
recorded time.

`recencyAt` is a separate fixed conversation boundary: the later of a user
submission and successful reply completion. ReignHub-owned ACP/Pi sessions
record these events and persist the same value in summaries and turns. Imported
history without recorded boundaries remains unknown; neither native metadata
`updatedAt` nor synchronization time is a substitute. Controllers fall back to
creation time and a stable identity tie-breaker.

Activity summaries must reflect the executor that actually owns the session.
Codex directory reads combine persisted metadata with bounded read-only IPC
owner state; the private reader's `notLoaded` does not describe another executor.
Unknown state remains unknown. The [Codex adapter reference](../../internal/codex/README.md)
owns lock probing, subscription bounds and runtime-state normalization. Local
and remote controllers consume the same `status`/`activeTurnId` fields.

## Persistence and recovery

Managed Providers store session metadata and dirty turn and message rows in the application database. A transaction commits those rows and their stream checkpoint together. Directory restoration reads summaries, and transcript requests read bounded pages. A completed idle session releases its in-memory turns.

ReignHub-owned sessions resume with the stored native session ID or Pi session file. ACP `session/load` replay becomes canonical history; for the verified prefix of unchanged user inputs (ignoring synthetic attachment/context markers and handling merged or dropped unreplied turns), ReignHub retains persisted turn IDs, user timestamps and non-completed terminal turn statuses (`failed` / `interrupted`), and when the replayed assistant text matches, also retains recorded turn durations, assistant reply timestamps and tool activity omitted by replay. Even after an earlier prefix drift, matching `(user, assistant)` pairs recover their recorded timestamps and durations without crossing turn ID boundaries, and an uncompleted final turn keeps its persisted `failed` / `interrupted` outcome. Managed Adapters record assistant reply timestamps and turn elapsed durations (`durationMs`) on live turns and publish them in completed turn events. ACP native discovery requires both listing and loading support. Pi discovers JSONL session headers across the native per-project directories or its configured flat session directory. The sidebar uses the saved name or first user text and the project recorded in the header. Opening an external Pi conversation replays a private temporary snapshot through Pi RPC because the runtime can append metadata during startup. An explicit send or configuration change resumes the original file. Detaching a session retains its native file. SDK/tool reasoning and raw tool output are not exposed as user-facing messages.

## Composer resources

The `$` picker reads [resource identities](../../internal/provider/resources.go)
from the selected Agent. Listing them never opens or resumes a conversation.
The host verifies each choice against the current inventory before submission.
The inventory excludes tool schemas, server endpoints, credentials and native
error messages.

- [Codex](../../internal/codex/resources.go) requests enabled skills for the
  working directory with `skills/list` and pages `mcpServerStatus/list` for
  servers and tools. Threads loaded on the private reader provide their own
  MCP scope. Drafts and externally owned threads use the reader's default MCP
  inventory. Either list can remain usable while the other is unavailable.
  Selected skills accompany send and steer as native `skill` inputs, including
  when the App owns the thread. The managed ReignHub skill is added at most
  once. Server and tool names remain visible in the prompt. Execution follows
  normal Agent permissions.
- [Pi](../../internal/agents/resources.go) exposes skills reported by
  `get_commands` with source `skill`. An active session can include project
  skills. The shared probe supplies only user-wide skills for drafts and
  unloaded sessions. Pi receives references in the prompt.
- ZCode reads enabled workspace skills from `skills/referenceCatalog`.
  The read-only `mcp/list` status mode reports connected server names and
  omits tool names. Opening the picker does not request connections or trust.
  Selected names remain in the prompt.
- ACP's generic commands have no standardized skill source. ACP instances
  currently return an empty inventory.

## Composer settings

Permission and reasoning choices belong to the selected session and pass through
the shared canonical mapping layer (`internal/provider/composer.go`) in both
directions (`agent -> intermediate layer -> agent`). Permission controls use
`kind: "permission"`, an optional `selectedPermission` and per-choice
`permissionMode`. The shared inheritable permission modes are `read-only`, `ask`,
`accept-edits`, `auto` (automatic review) and `full`; non-inheritable workflow
modes `plan` and `guarded` also map for consistent localization without
participating in Agent Swarm permission inheritance. Reasoning controls use
`kind: "effort"`, an optional `selectedEffort` and per-choice `effortLevel`
across the shared canonical levels (`off`, `on`, `auto`, `adaptive`, `minimal`,
`low`, `medium`, `high`, `xhigh`, `max`, `ultra`, `persistent`). Codex exposes
`ultra` for maximum reasoning with automatic task delegation and `persistent`
for sustained work on long-running tasks. Keep them distinct from `max` and
preserve the selected model's advertised order. Controllers localize canonical
permission labels, descriptions and effort levels into the active UI language,
falling back to native labels only for genuinely custom vendor choices. Native
choice and control IDs remain the write contract, while `ResolveComposerChange`
also translates canonical permission modes and effort levels back into each
Provider's unique native choice ID. Only controls that advertise `duringTurn`
may be changed during execution. Older hosts retain their existing Codex live
permission behavior.
Codex offers
the built-in read-only, workspace approval, automatic review and full-access
presets permitted by its permission profiles and managed policy. Reasoning
choices come from the selected model. The selected effort comes from the owning session’s settings or the host’s saved model and effort for that thread. An unknown effort has no selected level. Writes follow the current IPC owner or
the private app-server for a thread it owns or can resume. The permission control shows the active session preset
or custom profile reported by its owner, including when managed policy
restricts the available choices. IPC snapshots and private backend settings refresh the control. Until the host reports a policy, the
control shows that its permission has yet to sync.

ACP uses session configuration options and legacy session modes reported by the
Agent. The option IDs and selections come from the native session. Pi exposes the
current model’s thinking levels. The Pi tool hook acknowledges startup
before the host permits prompts. For each ReignHub session its host stores
one of three tool policies. Built-in read, grep, find and ls proceed directly.
Other tools are blocked in read-only mode, ask the user by default, or
proceed in full-access mode. Independent Pi extension dialogs still ask the
user. This policy covers Pi tool calls within the ReignHub executor.
ZCode Protocol v1 reports live permissions in `settings.permission.mode` on
create, resume and `session/setMode`, and in the permission patch on
`state.updated`. A deferred session can inherit a workspace mode while the
directory summary still says `build`. Confirm writes against the requested
session ID and live permission. A missing permission or a conflicting
`settings.mode.current` leaves the change unconfirmed.
Build, edit and yolo map to ask, accept-edits and full.
Guarded and plan retain their native meanings. For new Pi sessions, the host derives each model’s supported levels from its reasoning flag and thinking level map. Creation applies the chosen model before the controller configures effort for the first message.
The controller reads choices again after a change and hides controls that the
Agent or selected model does not offer. The permission picker confirms a switch to full
access for the current session and device. [Agent Swarm](../engineering/architecture.md#agent-swarm-and-device-link)
uses the originating session's verified mode or the closest supported
lower mode before sending the first prompt. ACP adapters mark recognized native permission-bypass choices in mode and permission selectors. ACP permission selectors share semantic aliases across Agents while retaining native IDs for writes. Only map ambiguous workflow values with known Agent semantics. Antigravity exposes default (ask), accept-edits, auto (automatic review) and plan (localized as plan mode with no inheritance guarantee). The host reads both output streams of `agy acp --help`. A draft previews the standard modes without opening a session, and the host validates the choice against live controls before submission. When the standard `agy acp` CLI advertises `--dangerously-skip-permissions`, the ACP adapter bridges `full` (`reignhub:full-access`) into the session's permission control by respawning the session subprocess with or without that launch flag while preserving the session, model and effort. ACP sessions persist confirmed model, effort, permission and full-access flag state in session metadata and restore them when a fresh ACP process reopens the session through `session/load`. ACP reasoning controls carry the semantic kind `effort` and canonical `effortLevel` alongside their native write ID. The model catalogue marks image input only when the individual model advertises that modality.

Completed ReignHub-owned Pi turns retain their persisted turn and item IDs when the executor reopens the native file. Managed history pages mark a split first turn with `partialTurn` so a reconnect can join the continuation at the correct item.

## Session removal

The optional `provider.SessionRemover` handles two explicit mutations on the execution device. `capabilities.sessionDetach` enables `session.detach`, which records a Provider-scoped exclusion in `removed_sessions` and keeps the original history in the Agent. Every confirmation starts in this mode. The additional `capabilities.sessionDelete` enables `session.delete` after explicit opt-in. The host checks both capabilities and rejects busy sessions. A failed native deletion must leave the entry available. Never retry a write whose outcome is uncertain.

Codex filters detached IDs on each page of `thread/list` while preserving the native cursor. It checks identity and activity with `thread/read`. Only a deletion request may issue `thread/delete` with the exact `threadId`, respecting the writer lock. ReignHub never takes ownership to delete a thread or edits the original history files directly.

ACP advertises deletion only when the initialized Agent supplies `sessionCapabilities.delete`. The host uses the saved native session ID for `session/delete`. After acknowledgment it excludes the managed entry and closes the idle runtime. Pi, ZCode and ACP Agents without deletion support offer directory removal only. Removing an unsent project draft is entirely controller-local.

Removal uses normal mutation ordering and durable receipts. A lost deletion acknowledgment is `WRITE_OUTCOME_UNKNOWN`. Controller-local cache fences survive restart until a
complete directory has observed the entry's absence. Successful removal updates
all sidebar sections and clears its pin without changing another conversation
or draft. After an uncertain result, a fresh complete directory confirming absence
also closes the removed conversation and its pending confirmation; partial reads
or an entry that remains present never authorize replay. Service pairing/relay contracts are unchanged; Go and Worker continue
to forward encrypted frames without understanding Agent operations.

## Validation and scope

Subprocess fixtures exercise actual ACP JSON-RPC and Pi JSONL framing, fragmented writes, Unicode text offsets, per-session model options, exact permission choices, cancellation, native history replay, process exit, lazy discovery and persistence. Tests also verify that ending a controller request does not end an Agent prompt. A ZCode Protocol fixture covers the account overlay, preference negotiation, permission and question routing, tool activity, unconfirmed submissions, repeated stops and the read-only decision; it reads its provider table, settings and key names from a temporary directory. A private CLI login fixture and a fake plan API cover the sign-in exchange and its recovery contract.

Agent packages and authenticated model accounts are not installed by these tests. Each vendor's current authenticated executable still requires live integration testing in its target environment. Client-side ACP filesystem/terminal APIs, ACP v2 preview features, T3-specific checkpoints/worktrees/MCP delegation and vendor-specific SDK features are outside this implementation's advertised capabilities.

## Question forms

`Approval.questions` optionally carries a normalized list of opaque `id`,
`question`, optional `header`, `isSecret` and `options` (label/description) fields.
`allowSkip` permits dismissing or partially answering an optional form. `decide`
uses `decision: "input"` with `answers[id].answers` containing the chosen label or
custom text; `decision: "skip"` carries no answers. The Provider validates the
request and translates it to its native operation. Only Providers that understand
these semantics advertise forms; existing ACP/Pi permissions remain unchanged.

The dispatcher scopes approval reads and decisions to the requested session, and
the controller also filters incoming approvals to the selected session. Local
and remote controllers share the same form and dispatcher. Codex's async metadata
and synchronous requests use different native transports; see its
[owning reference](../../internal/codex/README.md#questions-and-answers).

These are encrypted endpoint payloads, not new public service APIs. Inspected
`internal/relay/relay.go` and `packages/worker-core/src/room.ts` continue forwarding
opaque frames and need no changes. Both host Provider and controller must be
updated to display newly normalized question metadata.

## Model discovery before the first message

Controllers may request `models` with an empty session and `options.cwd` set to the selected host directory. Providers can return the default model and optional per-model `effort` control without starting a conversation. Missing defaults defer to the Agent. Existing sessions continue to report their current settings separately.

The [Antigravity preset](../../internal/agents/antigravity_models.go) checks that
the standard CLI advertises `models` before invoking `agy models`. The ACP
initialization handshake alone does not include model choices. When the CLI
reports a matching effort suffix on both a variant ID and its label, expose
the family and the available thinking levels. On creation, validate the chosen
family against the live ACP options and apply it before any explicit effort.
The native `thought_level` setting maps to the controller's `effort` control.
Discovery never creates a temporary conversation or sends a prompt.

## Reviewing changes within a turn

File review uses typed Agent events. Each edit item can carry `fileChanges`
with the path, optional rename source, unified hunks, and counts of added and
deleted lines. Controllers show successful edits. A Codex `turn/diff/updated`
event becomes a replaceable `turnDiff` item. Its cumulative patch takes
precedence over individual edits, including when its file list becomes empty.
The host retains recent cumulative patches for reconnects. Historical reads
can reconstruct individual changes from Codex `fileChange` items, Pi edit
results, ACP tool-call diffs and ZCode file-diff displays.

When only individual edits are available, each changed path appears once and
counts accumulate across its reported edits. Agents that only identify a
written file can supply its path with an unavailable comparison. The same
state covers binary or oversized patches. Code received through ordinary
chat text, command output, or other changes in the worktree cannot establish
which files the Agent edited. The encrypted transcript and event stream carry
the optional fields through both service deployments.

## Subscription usage

A ready, enabled Provider can advertise `capabilities.usage` and implement
[`UsageReader`](../../internal/provider/usage.go). The encrypted, session-independent
`usage` request returns the executor's optional plan, masked account label,
opaque correlation key, observation time in Unix milliseconds and quota windows.
Windows carry used percent, duration in minutes (zero if unknown), an optional
bucket name and an optional reset instant in Unix seconds. Calendar months
use `monthly: true` with zero minutes. Missing data implies
neither an unused nor an unlimited plan. Keep credentials on the execution host.

- [Codex](../../internal/codex/usage.go) reads the ChatGPT account without
  forcing a token refresh, reads metered buckets from the app-server and
  checks the account again. Partial rate-limit notifications update their own
  windows. An account change invalidates the snapshot and pending reads.
- [Claude Code](../../internal/agents/usage.go) observes the ACP adapter's
  `_auth/status_update` and live `_claude/rateLimit` metadata. Refresh reads
  this observation. A window disappears at reset until measured again.
  ACP session token counts are independent of subscription usage.
- [ZCode](../../internal/agents/zcode_usage.go) reads the active individual
  Coding Plan through the host's existing Z.AI or BigModel authorization.
  Identity discovery stays local. The selected executor obtains the same
  request authorization as the model adapter and sends a single
  `GET /api/monitor/usage/quota/limit` to the plan origin. It reads no
  activity history. Token and credit windows report five-hour and weekly
  usage. The monthly MCP meter is separate. Percentages are used amounts
  and reset timestamps arrive in milliseconds. A login change invalidates
  cached quota. Manual keys without a confirmed account stay separate.
- [Antigravity](../../internal/agents/antigravity_usage.go) supports the
  standard `agy acp` entry point. After checking the installed version, run
  [`agy usage --json`](https://antigravity.google/docs/cli/commands/usage/)
  on CLI 1.5.22 or later. Display the reported five-hour and weekly fractions
  per model group. On 1.5.28 or later, use `agy login --status` to obtain an
  identity when available and recheck it after measuring. Older versions may
  produce separate rows across devices. Never read credential stores or logs,
  contact private quota endpoints, impersonate a client or send a prompt.
  AGY may finish an ACP turn successfully with a five-hour or weekly
  third-party quota notice at the end of the final assistant message.
  The [adapter](../../internal/agents/antigravity_quota.go) recognizes the
  complete warning and countdown at completion and on history reads,
  retaining earlier output. The turn
  and its terminal event carry `usageLimitExceeded` with `quotaGroup` set
  to `thirdParty` for Claude/GPT or `gemini` for Gemini. Use the selected
  model's group for scheduling. Derive the reset time from the account's
  Usage windows. Relative countdowns in history become stale.

The [controller](../../clients/nsgo/hubui/usage_read.go) reads on open, on
manual refresh and when available sources or their `usageRevision` change
while visible. For multiple executors of a Provider, `params.identify`
requests a cached snapshot or an identity with `needsRead`. A completed turn
can mark that identity `changed`. Prefer an applicable cached observation or
a single online executor per known account. A paused or rate-limited account
takes precedence across these sources. Keep uncertain identities separate.
Closing cancels outstanding reads and discards the view. The panel never polls
for quota. Go and Worker relays forward encrypted frames unchanged.

The [in-memory host cache](../../internal/provider/usage_cache.go) coalesces
concurrent reads and normally reuses observations for five minutes.
`params.manual` and completed turns may refresh earlier, subject to a
30-second minimum between active reads. `cooldown` indicates a manual refresh
served from recent data. These intervals are ReignHub policy. The outer
`fresh` flag only excludes offline controller storage.

The `issue` field carries a bounded status. For `rateLimited`, honor the
reported delay or use exponential backoff. `retryAt` is in Unix milliseconds.
For `denied` or `unsupported`, pause automatic reads until manual retry or
invalidation. Denied access clears meters. For an unsupported query the host
can return a previous reading only for the same verified account. The controller
retains its own last reading for this device and Agent unless access is denied
or a different account is identified. Show a warning on cached readings and
exclude unsupported results from quota decisions. Never expose raw command
output in the UI or logs.

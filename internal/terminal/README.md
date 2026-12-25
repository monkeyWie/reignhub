# Device terminals

`terminal.go` owns terminal processes; `conn.go` adapts the endpoint contract to
an `io.ReadWriteCloser`. Neither depends on NSGo. Desktop composition injects
the official NSGo engine from `clients/nsgo/terminalengine` through the native
bridge and embedded runtime. The root service alone does not advertise terminal
support. Web, iOS and Android arm64 (API 29 or later) use the NSGo terminal view with the same remote connection to a paired desktop.

## Ownership and lifetime

A terminal belongs to the authenticated controller that opened it and has a
random 256-bit ID. Local calls have a separate local owner. Reattaching rotates
the receiver token. The encrypted `network` handshake advertises the host's
terminal and profile capabilities independently of its installed Agents.

The controller supplies an absolute directory when opening a shell. The host
checks that the directory exists. The chat panel gets this path from the selected
project or conversation. Opening, attaching and operating the terminal work
without a transcript or an enabled Agent.
Each tab starts an independent interactive shell in that directory. The host owns executable paths, arguments and
environment. Commands inherit the host environment and the variables exported
by the interactive shell. On macOS, both the default shell and selected standard
shells load their login profiles in the requested project directory. Custom
executables receive no additional arguments.

When the host inherits indexed Git configuration with an explicitly
empty value, the terminal passes the affected suffix through Git's quoted
command parameters. This preserves empty values and their order when a GUI
launcher such as VS Code forwards the shell environment to another process.

On Windows the default looks for `pwsh.exe`, `powershell.exe`,
`%COMSPEC%` and `cmd.exe` in order. A controller can also request an installed
profile by ID. The Windows host discovers cmd and Windows PowerShell in the
system directory and uses PowerShell installation records, conventional
directories and absolute PATH entries to find side-by-side pwsh versions.
Product version metadata distinguishes their major versions. Git for Windows
and WSL with a registered default distribution are also supported. macOS and
Linux hosts list the configured shell, executable entries from `/etc/shells`
and common shells found on PATH, with one entry per shell name. Discovery
returns IDs and names. Opening the profile resolves the executable again.

Opening reserves the ID before setup. Repeating open attaches to that process;
failed setup can be retried. Retired IDs are retained, so a delayed open cannot
recreate a terminated process. Setup has a ten-second host context and continues
when the user switches tabs during startup. The controller unmounts the view on
hide or navigation and keeps recent receivers in memory. Closing a
tab or using Kill Terminal ends that shell. The host waits for engine exit before
recording a scoped termination acknowledgement. Accepted cleanup continues if the
request disconnects. If the acknowledgement is lost, the controller checks the
host's close status without replaying the write. The tab stays visible when the
host cannot confirm termination. Host application shutdown closes all shells and
waits under one two-second deadline. Shells and panel state do not survive app
restart. No real Agent process is terminated by this manager.

## Transport and bounds

The host is a headless official Terminal plus Mirror. Never attach an NSGo View
to that same Terminal: View and Mirror consume the engine's drawing changes.
Each controller creates a receiver Terminal with `Options.Conn` and
`ResizeByConn`, and an official View. Mirror sends screen changes, scrollback,
cursor, modes and program colors, not an application-written terminal parser.
Upstream OSC 52 clipboard writes are retained: a command in a trusted terminal
can copy to the controller clipboard. Copy/paste also use the official Ref API.

The controller retains the eight most recently viewed receivers per workspace,
including their attachment, emulator and scrollback. Switching tabs, collapsing
the panel or moving between conversations cancels the outgoing read and pauses
polling until the receiver is visible again. Returning to a cached receiver
renders its current screen and scroll position immediately and resumes from its
last frame sequence. Input already sent can finish while a tab is hidden.
Eviction releases the attachment and receiver. Forgetting a device clears its
cached views and receivers. Revisiting an evicted receiver or reconnecting after a
transport failure requests a fresh host snapshot.

Because upstream has no headless change subscription, a read samples Mirror at
most 30 times/second and returns on a change or after 15 seconds. Terminal
content remains in memory and stays outside transcript caches and mutation receipts.

Output carries an attachment token and sequence. The host retains its last frame
until the receiver acknowledges it; a cancelled/lost response cannot consume
unseen output. Reattachment resets the receiver from the host's current screen.
Input has a per-attachment monotonic sequence, is serialized and never retried.
If a write's result is uncertain, automatic reconnect stops and the UI asks the
user to check execution after reconnecting. Reads and resizing failing during a
pending write retain that same uncertainty. Resize requests coalesce without
blocking the UI thread.

Limits: 16 retained terminals per host, 16 concurrent terminal control calls and
16 concurrent terminal reads per peer (64 per host, isolated from ordinary Agent
reads, watches and attachment transfers), 400 by 160 cells, 4 MiB per frame,
512 KiB engine scrollback, 32 KiB per input RPC and 1 MiB per paste. Terminal
open/attach (small snapshots), input, resize and close use `Interactive`
transport priority; bounded `terminal.read` echo (up to 16 KiB within a 64 KiB
burst / 64 KiB/s per-peer token bucket) uses `Normal` priority, while sustained
floods or oversized frames demote to `Bulk` so `terminal.input` (such as
Ctrl+C), chat and navigation remain responsive. Because NSGo's
asynchronous input queue has no public backpressure hook, total accepted input
is capped at 16 MiB per shell lifetime. Opening a new shell resets that budget.
At most 4,096 terminal IDs are retained during one host lifetime. Exceeding a
limit returns an explicit error. Setup, reads, resizing and cleanup are bounded
and cancellable. Unattended shells count toward the retained-terminal limit.

## Permission and recovery

Local use is available without an account or remote permission. Remote use
requires a valid pairing and grant plus the desktop's
persisted `RemoteTerminalEnabled` setting, which defaults to true when absent. An explicit false persists across restarts. Only local
`host.terminal.enabled` changes it. Permission is checked before dispatch and
again before a successful response, including an in-flight read. Revocation
blocks further interactive access. The PTY remains alive until termination or
application shutdown.

The UI retries transient attachment failures up to five connection attempts with
bounded backoff; it does not automatically repeat creation or input. Definite
permission, missing-terminal, replaced-attachment and expired-grant failures stop
retrying. Reconnect attaches to the existing process. An exited/missing terminal
offers explicit reopen with a new ID after confirming termination. A host without terminal support shows an update hint instead of opening a local shell.

## Device Link

The desktop listener limits direct work to four simultaneous operations.
The host accepts up to four [commands](direct.go) and eight open
[transfers](files.go). Disabling Device Link stops direct work on the host.
The interactive terminal permission is independent. Closing the manager also cancels commands and discards partial files.

Run a program with a separate argument vector and no implicit shell. The
working directory defaults to the host user's home. Commands have two minutes
and capture up to 64 KiB per output stream. A nonzero exit is a command
result. Cancellation can leave side effects and never authorizes a retry.

Paths must be absolute or start with `~/`. Transfer one regular file at a time
through sequential blocks. Check source metadata and SHA-256 before publishing
a destination. Create a private temporary file in the destination directory
and hard-link it to the final name so a concurrent creator always wins.
Filesystems without hard links reject publication. Discard idle handles and
partial files after 90 seconds. A lost finish response requires checking the
destination.

## Verification

- Root `go test -race ./internal/terminal ./internal/clienthub -run TestDirect`
  covers command and transfer limits, consent, ownership, cancellation and
  binary round trips over an isolated encrypted relay.

- Root `go test -race ./internal/terminal ./internal/control ./internal/remote -run TestTerminal`
  covers owner isolation, retained frames, cancellation, limits, duplicate input,
  shutdown, encrypted relay/TCP recovery and permission rejection.
- NSGo `go test ./terminalengine ./hubui -run TestTerminal` exercises a temporary
  non-login shell, Mirror replay and the actual official receiver component with
  a fixture host. `go tool nsgo test -target macos -run TestTerminalPanelLifecycleAndShortcut ./hubui`
  exercises native key dispatch, IME, focus, below-composer geometry and cleanup.
- Test fixtures never access real Agent conversations. Cross-compilation is not
  Windows/Linux runtime acceptance; real ConPTY, full-screen programs, sustained
  output floods and physical lock/resume require separate platform checks.

See the [wire contract](../../docs/platform/protocol.md) and [UI standards](../../docs/engineering/frontend-design.md).

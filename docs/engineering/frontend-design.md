# Frontend design standards

These are required interaction and review criteria, not a claim that every platform has already passed acceptance. Known violations are defects.

## Composer model picker

The composer groups searchable models and model-specific thinking effort in one picker. Phones use a bottom sheet above the keyboard with a fixed search field and effort control around a scrollable model list. Search, selection, scrolling and slider gestures keep the sheet open. A backdrop press or a back action dismisses it. The Agent rail and the model choices put available entries first and retain catalogue order within each group. Model rows keep a trailing selection check and show a vision badge when the model advertises image input. The trigger reads “Choose model” throughout the open popover. When closed, it shows the model name and its confirmed effort level separated by a space, including during an active turn. Render the effort in secondary text. Models without a reported level show their name alone. While a phone waits for the selected model’s settings, reserve the effort row with a disabled track and no selected level. Enable it in place when choices arrive. Reclaim the space when the model reports no effort control. The current effort sits above a full-width stepped slider with a translucent brand-colored fill and a white thumb. A hovered stop gently pulses while its hit area stays fixed. Reduced motion uses a static enlargement. Dragging previews the level and releasing applies one change. Desktop users can also use arrow keys on the slider or cycle levels with Control + T while the picker is open. Keep permission controls separate and preserve the message draft when searching or changing either setting.

Model labels in the picker and session details show the model name, or the model ID when a name is unavailable. Selection uses the complete Agent-provided identity, including the channel for Pi and ZCode.

On session entry, show the last synchronized permission for that device, Agent and session from local storage while refreshing it from the owner. A failed refresh keeps the last synchronized value.

Align permission option icons in a leading column and keep the selection check on the trailing edge. The permission trigger uses an upright outlined triangle with an exclamation mark. Wide layouts place the selected mode name beside it. Use the theme warning color for the full-access triangle and label in the composer and for its menu title, description and selection check. Apply this distinction even when the current permission is read-only in the controller.

## Conversation terminal panels

Desktop conversations expose a transparent terminal icon button in the upper
right and Control + backtick on every desktop OS, including macOS. Opening the
panel focuses the terminal; hiding restores the composer without replacing its
editor or draft. The terminal sits below the composer, separated by a single
resizable divider, without a nested outlined card. Within the panel size limits,
the divider follows the pointer throughout a drag, including direction changes
and returning to the starting point. Workspace updates during a drag preserve
the current height. Keep the chat region usable while resizing.
Follow the shared icon-button, neutral color and tooltip rules;
preserve conventional ANSI colors chosen by terminal applications.

Each conversation retains its tabs, selection, panel visibility and height.
The terminal button uses the selected device’s terminal capability and the
project directory. It is available before the first message and while chat
history is loading. Keep open tabs and their shells when the draft changes
Agent or becomes a native session.
Each tab owns one shell. Switching tabs or conversations and collapsing the
panel preserve those shells. Only the visible tab receives input and output.
The plus button after the scrollable tabs opens a new tab with the host's
default shell immediately. When the host reports multiple shell profiles, show
an adjacent chevron that opens its list. Selecting a profile starts a new tab
with that shell. Discovery runs for the visible panel independently of add.
The close button on each tab ends that shell. The two right-hand actions end
the selected shell and collapse the panel. Closing the last tab returns focus
to the composer. Show connecting, error, reconnect and exited states within
the selected tab. Center the status and its available recovery action together
horizontally and vertically in the empty terminal area below the tab bar. Allow
long messages to wrap on phones. If a shell screen is still available, center
the status row above its output. Reconnect attaches to the existing shell. Reopening an
exited or missing shell requires an explicit action.
Never silently replace a remote terminal with a local one. Web, iOS and Android arm64 (API 29 or later) provide the same terminal panel for paired desktops through the compact More menu. Remote permission belongs to the owning desktop's
Connection settings and must explain that paired devices can run commands.
On phones the terminal grid and its shortcut row fill the panel above the
keyboard. The conversation accounts for the keyboard inset once, including
when opening the terminal moves the panel without changing its height.

NSGo owns terminal key encoding. Reserve the application shortcut with
`PassKeys` and scope overrides to the focused terminal. Ordinary shell control
keys must continue reaching the PTY. Use the terminal context menu or
Command+Shift+Up/Down (Control+Shift+Up/Down on other keyboards) to jump
between OSC 133 command prompts. Shells supply these marks. Keep navigation
unavailable in the menu when there are no marks.
With a Mac desktop keyboard, Option–Left and Option–Right send Meta-b and Meta-f
to the focused terminal for word navigation in local and paired shells.
See [terminal ownership and verification](../../internal/terminal/README.md).

## Shared system and visual language

Controller UI lives in `clients/nsgo/hubui`; native and Web APIs provide platform access. The official website lives in `apps/site`. Reuse the pinned NSGo components and existing semantic tokens instead of creating another chat UI. Follow the site's directory instructions for Next.js changes.

Avoid unnecessary secondary labels and descriptions. Let the layout do the
explaining. Use labels for choices, meaningful status and next steps; do not
repeat the same state in a subtitle, badge and button. Product surfaces describe
what the user can do. Protocol names, endpoints and implementation details belong
in explicitly opened diagnostics unless needed to make a decision.

Use shadcn zinc neutrals as the default interaction language, with a restrained green brand accent. Support light, dark and system appearance. Source controller colors from [appearance.go](../../clients/nsgo/hubui/appearance.go); do not hardcode page-specific palettes.

| Role                             | Light                 | Dark                  |
| -------------------------------- | --------------------- | --------------------- |
| Page / foreground                | `#ffffff` / `#09090b` | `#09090b` / `#fafafa` |
| Sidebar text / metadata          | `#50525a` / `#696b74` | `#bfc1c4` / `#969699` |
| Selected session / message body  | `#35363c`             | `#dddfe2`             |
| Muted surface / border           | `#f4f4f5` / `#e4e4e7` | `#27272a` / `#27272a` |
| Secondary text                   | `#71717a`             | `#a1a1aa`             |
| Brand accent / accent foreground | `#79c476` / `#102610` | `#79c476` / `#09090b` |

The website keeps its own semantic CSS roles within the same neutral/green identity. Reuse spacing, typography and radius tokens; the current base radius is 10. Use Lucide for actions and [shared brand assets](../../internal/brandicons/README.md) for recognizable platform, Agent and browser brands. Preserve attribution and licenses. Ordinary offline status is not an error alarm.

Use one Provider-to-brand mapping across Agent lists, session metadata and tree
nodes. Known Agents use locally embedded brand silhouettes in neutral
foreground colors. Keep the text label to distinguish interfaces sharing a brand,
such as Codex sessions originating from App, CLI or VS Code. Missing artwork uses the generic Agent icon; never
infer a brand from a user's title, an arbitrary name substring or the model.

Support multiple languages without assuming a fixed language set or pair. Locale configuration defines the supported languages; keep product content, navigation and interactions consistent across them. Layouts must accommodate translated text and locale-aware formatting.

## Neutral interaction colors and selective emphasis

Routine surfaces, loading indicators, text carets, focus rings, navigation
backgrounds and ordinary primary actions use neutral colors. Establish hierarchy
through luminance, typography, spacing, shape and restrained motion.

Use the brand theme color where color communicates an actionable link or an
explicit choice: message hyperlinks, inline highlights, checked checkboxes,
selected radio options, enabled switches and selected options. Retain a shape,
checkmark or underline as well as color. Text selection can use a translucent
brand fill. Input carets and app-supplied IME composition colors follow the text foreground.
Text editors disable automatic capitalization and preserve the case the user types. Completed unread markers also use the brand
color. Avoid coloring every navigation row, spinner or toolbar icon.

In the controller, NSGo `Accent` and `accentFill` express selected controls and
links. Explicit foreground/background roles keep ordinary filled action buttons
neutral. `brand` / `brandText` supply the same theme colors for custom controls.
Use the centralized light/dark palette rather than hardcoded widget colors.

Preserve semantic error, warning and success colors where they communicate an
outcome or urgency, with a label or recognizable symbol. Neutral controls still
need visible hover, pressed, selected and keyboard-focus states. Keep links
recognizable through underlines and preserve adequate contrast in both themes;
do not depend on hue alone. Check focused inputs and selections as well as
resting, loading and completed states. Theme changes must update colors in place
without restarting animations or replacing the focused editor; respect reduced
motion. Native system-owned controls retain platform conventions.

Filled action buttons keep the same foreground/background contrast polarity
through hover and press. Use a small background luminance change on hover and a
slightly stronger change on press, keeping the icon/text fully opaque. Do not
reuse muted row-hover fills for solid buttons: that can turn a light button dark
while leaving its dark icon unreadable. The opaque composer action and ordinary filled primary buttons
share this treatment in both themes. Reserve reduced whole-button opacity for
disabled states; hover must not resemble a disabled control.

## Progressive disclosure and contextual actions

Keep the resting interface focused on content, navigation and essential status.
Use progressive disclosure for secondary actions and configuration instead of
showing every possible control at once. Choose what is essential by task and
frequency, not by available space alone.

- On pointer devices, reveal secondary row actions and disclosure indicators on
  hover or keyboard focus within the row. Use stable hit areas and reserved or
  overlaid space so titles and neighboring rows do not jump. Reveal controls
  immediately; moving from content to its actions must keep them available.
- A secondary click opens the same action set. On touch, replace hover actions
  with a long-press context menu; holding or dismissing it must not also activate
  the row. Do not make any operation depend exclusively on hover. Preserve
  keyboard traversal, visible focus and accessible action names.
- Put optional filters, grouping and display settings behind one clearly named
  icon that opens a compact menu. Present dimensions as icon-and-label rows
  with a trailing submenu arrow, and choices with a trailing checkmark. Avoid
  dialog headings, explanatory paragraphs and a full form of always-visible
  controls for these quick settings. Use cascading submenus where space allows;
  touch and narrow windows use a bounded sheet with one level and a Back row.
  Preserve multi-select choices without closing the menu. Show active filters,
  result/empty feedback and an easy reset without remounting the working content.
- Suppress empty optional collections when they have no useful content. Keep
  essential navigation discoverable. Collapsible headings expose their expanded
  state and work across their entire hit area. Collapsed headings retain a visible
  disclosure cue; expanded headings may reveal it on hover/focus. Touch retains
  the cue in both states. Section headings stay unfilled on hover; reveal their
  disclosure and trailing action icons instead of applying a selected-row
  background. Retain pressed feedback and visible keyboard focus. Filter actions
  use a funnel icon with foreground emphasis and a separate active-filter marker.
- Tree branches use one leading icon, without a separate disclosure arrow beside
  the object icon. When an object has recognizable open/closed variants, use
  them to show expansion, such as an open or closed folder. Keep the entire row
  clickable and expose its expanded state to assistive technology. Move optional
  aggregate counts and paths into a bounded information panel on hover or keyboard
  focus; secondary click and touch hold expose the same information without
  toggling the branch.
- Persistent collections need a concise empty state beneath their expanded
  heading. Distinguish no results, initial loading and unavailable data instead
  of leaving unexplained blank space. Optional empty collections may stay hidden.
  When the entire collection is empty, replace its empty subdivisions with one
  compact, aligned state and a relevant next action. Do not repeat “no items”
  under multiple vacant headings or add a bordered onboarding card inside a
  sidebar. Restore normal sections when data arrives. Background polling must
  not repeatedly replace a settled empty state with a loading indicator.
- A row's trailing area can show activity or unread status at rest and contextual
  actions on demand. Center the rightmost desktop sidebar glyph in the same
  column as the device connection indicator, section filter and new-session button beside the session search field. Reveal the contextual
  actions on hover or keyboard focus. Replace passive status with the actions at the far right during hover or focus.
  Restore the status indicator when both leave the row. Reserve space to keep the title stable. Use transparent icon buttons with
  foreground emphasis on hover, visible keyboard focus and individual tooltips;
  avoid adding separate filled tiles inside the row's hover surface.
- A session reported read-only by any Provider keeps its ordinary sidebar row. While writer access is unconfirmed, keep its editor and draft available with submission disabled. Enable submission as soon as the selected session confirms its writer, even during a slow directory sync. A confirmed lock takes precedence. Only a current host confirmation may replace its message editor with a lock icon, a short explanation that messages still sync, and a read-only retry. Offer a chat branch when the host advertises forking. Keep the source draft and switch back to the editor when writing becomes available. Stack the actions below the text in narrow panes.
- Align the visible glyphs of content actions with the content's text edge,
  not just their padded button bounds. Keep comfortable hit areas by extending
  them into available gutters rather than shrinking the controls.
- Use recognizable icon-only controls for contextual navigation when the icon
  communicates the action. Reveal them only when useful; provide a tooltip and
  accessible name instead of a persistent text label. For example, returning
  to the latest message uses a small circular down-arrow centered above the
  composer only while reading earlier messages. Its overlay must pass through
  input outside the button and retain a comfortable touch target.
  On native iPhone and Mac systems from version 26, the return-to-latest button
  and the composer action use regular Liquid Glass. Send, Stop and the loading
  spinner use the theme foreground on glass. The disabled arrow is muted.
  The compact iPhone header uses a glass capsule for each of its three groups
  (menu, conversation title with project name, and trailing actions). Increased
  contrast uses opaque controls. Other compact headers use a translucent tinted surface and a subtle edge on each group.
- Contextual controls still provide immediate pressed/pending feedback. Confirm
  destructive or provider-dependent removal with the actual scope and outcome.
  Keep the confirmation dismissible and failures recoverable; uncertain writes
  must not become retry buttons. Never overload the content's primary click.
- Hints use themed surfaces, borders, padding and bounded wrapping, positioned
  inside the viewport. They must not obscure or compete with menus or row actions.
  Information panels use aligned icon-and-text rows with one consistent icon
  column, a stronger title and subtle dividers between meaningful groups. Wrapped
  values align with the text column. Use neutral icons, not colored tiles or
  repeated field labels; omit unavailable metadata rather than inventing it.

Icon-button tooltips share one placement policy: centered above the trigger
first; flip below when the top cannot fit and the bottom fits or has more room;
if neither fits, use the roomier vertical side and constrain the hint inside the
safe viewport. Clamp horizontally rather than switching to a side-facing hint.
Use the shared tooltip helper and NSGo overlay placement, including after window
resizing; individual buttons must not choose arbitrary sides. Rich information
panels may deliberately open toward the content area (for example, sidebar
session/project details), but action hints keep the same top/bottom policy.

Terminal tab hints show the shell type and full path as separate icon-and-text
rows. Keep the last path reported in the terminal title and fall back to the
session's launch directory. Add the current program-supplied title as a third
row when it contains additional information, such as a tool name. The title is
display metadata. Wrap long values inside the hint and update them in place.

Validate the resting, hovered, focused, expanded, empty, pending and failed states,
and the equivalent touch workflow, in light/dark and narrow/wide layouts. These
rules apply to lists, trees, cards and toolbars throughout the product.

## Surface hierarchy and section grouping

Use one enclosing surface for a coherent task. Inside a dialog, panel or card,
group related content with whitespace, aligned headings and, when needed, a
single subtle divider. Do not nest rounded, outlined containers merely to mark
another level of hierarchy: dialog → outlined page → outlined cards repeats the
same boundary, consumes space and obscures the content hierarchy.

Compose embedded content without page-level backgrounds, borders, corner radii
or duplicate title/padding layers. Use the shared `contentSection` for sections
within an existing surface. Reserve another enclosed surface for an independently
meaningful object or interaction, such as an input, code preview or selectable
item, rather than every information group. Controls retain their appropriate
boundaries and focus indicators. Prefer restrained background contrast or a
divider over stacking borders, shadows and backgrounds at successive levels.

## Every action provides feedback

Every clickable control, including icon buttons, list actions, toolbar controls and menus, must acknowledge activation immediately on the UI loop, before network, disk or Agent work. Hover is not click feedback and is absent on touch devices.

- Provide visible pressed/active and keyboard-focus states through shared components. Give icon-only controls accessible names and tooltips where supported.
- For asynchronous work, enter a local busy state immediately, expose it to assistive technology and show a stable spinner, progress indication or pending label at the action. Block duplicate activation when it would repeat work. Do not block unrelated navigation.
- Scope pending state to the operation and affected resource. Conflicting choices for one request share a gate; another request, session or settings action stays usable. A background completion must not clear another operation's pending state.
- Finish busy state on success, failure or cancellation. Show the result or actionable error. A no-op, unavailable action or offline state needs an explanation, not a silent ignored click.
- Keep form values and the initiating dialog available after failure. Prevent conflicting edits while submitting. Dismissing a submitted write does not cancel or replay it; a late result must not close a newer dialog, change a newer selection or erase a different request.
- Center text-only labels and icon-label groups within their buttons. Loading must not introduce asymmetric empty slots. Keep button bounds and component identity stable while pending; do not restart its animation on unrelated updates. Respect reduced motion. Do not add fake delays or fabricated progress to make feedback visible.
- Repeated indeterminate rings in one workspace share a single animation phase.
  A newly mounted or recycled indicator joins the current angle; adding, removing
  or refreshing another indicator must not restart the others. Use a shared
  platform animation, not per-row timers or UI refreshes. Release the animation
  when no indicators remain mounted and show a static indicator under reduced
  motion. This synchronization communicates activity, not equal task progress.
- Manual refresh shows local pending feedback until its request finishes, even when the response contains no changes. Automatic refresh stays visually quiet: it does not animate or disable the manual refresh button or repeatedly announce loading. Preserve existing list content and reading position. A manual refresh supersedes an older background read; stale background results cannot overwrite it.

Use the controller's shared [action controls](../../clients/nsgo/hubui/actions.go) and the website/account [Button](../../packages/account-ui/src/ui.tsx) instead of duplicating pending-state handling. Async button handlers return their operation promise so feedback covers the full request and follow-up refresh. Custom clickable rows also need pressed and focus states; selected appearance does not replace press feedback.

Copy confirmations last two seconds on the scoped UI clock. Repeating a copy
restarts that lifetime; the old timer must not clear the replacement confirmation,
and disposing the workspace cancels its pending timer.

## Refreshing lists

- Define a deterministic order with a stable resource ID as the final tie-breaker. Preserve relative order across equivalent snapshots. Reorder a surviving row only when the selected sort or a field that participates in it changes. Normalize unordered responses before binding them to a list.
- Key rows and their actions by resource identity. Treat equivalent snapshots as a no-op for rendering. Keep row and control instances mounted while changing their labels, icons and availability in place. Bind dynamic branches to the specific values that change their structure.
- Preserve hover, keyboard focus, scroll position and pending feedback during background refresh. Verify those behaviors with repeated equivalent snapshots in different orders and a metadata change, then verify that real membership or action changes still appear.
- Open the session list at the top after a user pairs a device. While the list is at the top, show new leading rows as device catalogues arrive. Once the user scrolls down, keep the visible session in place through subsequent pages and background reconnections.

## Dialogs and notification layers

Email sign-in takes an address first, then a six-digit code. Allow users who
already have a code to enter it without requesting another email. Email codes
and numeric pairing device IDs use six visible cells backed by one accessible
text field. Size the six cells equally across the full form width, with consistent
gaps and both ends aligned to the other fields. Preserve leading zeroes,
whole-code paste and scanned device IDs.
Completing or pasting the sixth email digit submits once. Show verification progress and allow retry, changing the address, or requesting a new code after failure. Device pairing keeps its explicit connect action.

Except for the new-session picker, desktop modal dialogs place an accessible X close control at the top right, reachable in normal, pending, failed and expired states. Keep the footer to at most two decision buttons by default; extra actions need a specific workflow reason. Do not add a third footer button merely to make the dialog dismissible. Informational or expired dialogs may have no footer actions. Use the shared dialog header for forms and confirmation dialogs.

On phones, bottom panels share the downloads sheet's elevated surface, rounded top
corners, centered grabber and safe-area spacing. Size each sheet to its contents.
Use a downward drag, backdrop tap or system Back to dismiss it. On Android,
reserve the drag-to-dismiss gesture for the grabber so the body can scroll
in both directions. Keep explicit
cancellation available for an active pairing attempt.

Touch form sheets keep their header and decision buttons outside the scrollable
body, with at least 44-point action targets. Bound the sheet by the current safe
viewport and move its bottom above the software keyboard; a maximum height alone
does not keep overflowing children clickable. Keyboard and viewport changes must
preserve field values and focus. Keep the scroll offset within the resized
body so the focused field stays visible when its content fits. An enabled form
action receives the first tap while the keyboard is open. Verify coordinate-based taps after typing, with
the keyboard open and on short screens, including Cancel and pending-operation
cancellation. See `modalDialog` in [dialogs.go](../../clients/nsgo/hubui/dialogs.go).

Dismissal never implies consent. Expired or withdrawn requests stop offering invalid actions and explain how to start a fresh request; ordinary failures keep a usable retry and close path. Keyboard, back and backdrop behavior must agree with the visible controls. A dismissed request must not immediately reopen without a new user action or request.

Incoming remote-control authorization opens above any current workspace dialog. Keep the underlying dialog mounted with its draft and return to it when the authorization dialog closes. Only the top dialog handles modal input.

Global errors and notifications render above dialog backdrops using the framework's overlay layer, not a larger page-local z-index. Notification actions remain clickable while a dialog is open. The empty area around a notification passes input through without dismissing or blocking the dialog; opening, updating and closing notifications must preserve dialog state, drafts and focus. Check both stacking order and hit testing with a modal present. Keep notifications within the safe viewport on narrow screens.

Informational notices use the shared [notice lifecycle](../../clients/nsgo/hubui/notices.go): dismiss after five seconds and provide an accessible close icon. A new notice, including the same action repeated, starts a fresh lifetime; unrelated streaming or polling updates must not extend it, and an obsolete timer must not dismiss its replacement. Timers belong to the workspace and stop when it is disposed. Announce notices politely without moving focus. Time-sensitive platform hints may expire earlier (Android's exit confirmation uses two seconds). Actionable errors and ongoing transfers keep their own explicit resolution or cancellation flow; do not time them out as ordinary notices.

## Responsive layout

Choose layout by available viewport width, not OS, device name or a guessed mobile flag. [responsive.go](../../clients/nsgo/hubui/responsive.go) owns the current thresholds:

| Available width      | Navigation                                               |
| -------------------- | -------------------------------------------------------- |
| Below 650 points     | One content pane with a menu-triggered navigation drawer |
| 650 points and above | One resizable unified sidebar beside the conversation    |

The 1000-point threshold only adjusts conversation surface and content spacing.
The sidebar defaults to 300 points, clamped for the available viewport.

Compact layouts are a single workspace, not a directory/conversation page stack.
The upper-left Menu opens the shared device/session sidebar as a left drawer over
the current content. Mobile users dismiss the drawer with the backdrop, Back,
or session selection. Only desktop drawers include a labelled close control. Opening/closing navigation must preserve
the mounted transcript and editor, reading position, draft and ongoing watch.
The menu remains available on the home/empty view and with offline cached history.
Keep account, device, filter and creation actions in the shared sidebar.

Back dismisses the topmost popup, drawer or visible mobile preview before
traversing the workspace history. Track explicit session and home visits
across devices. Opening the same session or refreshing its metadata keeps its
place. Choosing another session after going back starts a new forward branch.
A restored session starts a fresh history. Binding a draft on first send keeps
its position, and removed sessions and devices leave the available destinations.
Switching layout preserves the history, selected session and editor draft.
On Android, Back at the first destination shows a centered status for two seconds.
A second Back within that interval exits. On iOS a header back button returns to
the previous destination. The web console mirrors visits in browser history so
browser Back and Forward work alongside the toolbar. Keep session identifiers and
titles out of browser URLs and history state.

Wide mobile layouts keep the sidebar visible. Desktop layouts group the sidebar
control, Back and Forward at the trailing edge of the sidebar toolbar. Keep unavailable directions dimmed
and disabled. In native desktop windows these controls share the title-bar row
with the platform window controls. Continue sidebar/content surface colors through their
respective title-bar areas. Adjacent workspace panes share top and bottom edges;
do not inset only the conversation into another rounded, bordered card. The
platform owns outer window corners. Reserve the platform's title-bar insets and exclude buttons from window
dragging. After collapse, keep the restore control at the upper left; Web and
full-screen windows provide the equivalent toolbar. Remember the wide-layout
preference without hiding the compact navigation menu. Toggling must preserve
the conversation/editor identity, draft, sidebar filters and reading position.

Desktop layouts show the app icon at the leading edge of the sidebar toolbar. On
macOS the native traffic lights precede the icon. A mobile sidebar displays the ReignHub name in its heading, including at tablet widths. Both themes use the same cat silhouette, padding and
image size. On Windows, both themes use one silver image with a dark outline
and a tighter crop for 1× displays. Other clients darken the silver tones in
the light theme. The icon
retains the workspace home action.
Windows taskbar icons, Linux launcher icons and website favicons carry their
rounded silhouette in the image's alpha channel. macOS uses the padded icon
in its app bundle. iOS masks the full-bleed artwork. The Android host packages
an adaptive launcher icon with the cat inside the central 72 dp of its 108 dp
layer so the user's launcher can apply its own shape.
Browser layouts must not inherit their host OS's native title-bar spacing.
Native toolbar stacking must keep
caption hit testing reachable above transformed/animated workspace content;
ordinary controls remain client hit targets. Verify native caption hits as well
as layout assertions; a drag property alone does not prove that the OS receives it.

On desktop, put the selected conversation's title and contextual actions into
that same single toolbar row, alongside the native window controls. Do not add
another two-line header below the title bar. Show a folder/title disclosure on
the left and compact icon actions on the right. Toolbar action icons share the muted text color at rest and use the foreground color on hover or keyboard focus. Cap the title disclosure at 360
logical points and let its single-line label shrink sooner when space is tight. Put device, Agent identity, project and working directory into
a bounded details popover. Its trigger and actions must opt out of window dragging,
while unused toolbar space remains draggable. Polling and streaming must preserve
an open details panel, the transcript and editor; changing sessions dismisses
stale details. Web and full screen use the same toolbar composition. Compact navigation retains its touch-sized floating header and leading Menu control. Its background fades to transparent at the bottom of the controls so transcript text stays sharp as it scrolls underneath.
Compact headers show the remote connection indicator immediately before More. More opens a trailing-edge popup aligned with the top of the header capsule. Its title occupies the original More row while the central title is hidden. Below the title, show available terminal and port controls and downloads. Wide headers also show remote connection status directly. Local Agent execution has no remote transport; show the
host's service connectivity in the device overview instead.

Use shared breakpoints; do not introduce per-page alternatives without updating affected layouts and tests. Check just below, at and above each threshold, resizing and orientation changes. Preserve selected device/session, drafts, focus and reading position when switching layouts. Avoid horizontal page overflow, clipped actions and dialogs wider than the viewport. Content may shrink or wrap; primary actions and back navigation remain reachable.

Card collections such as network metrics use container-driven grids: a preferred minimum card width, automatic column repetition and equal flexible tracks, equivalent to `repeat(auto-fill, minmax(minimum, 1fr))`. Column count follows the collection's available width rather than OS or page breakpoints. Choose the minimum and gap for the content using shared spacing; example dimensions are not universal tokens. Clamp the minimum to the container width on very narrow surfaces, set card/text minimum widths to zero and truncate long labels without hiding actions. Preserve source order and stable resource keys as columns change; resizing must not remount cards, restart images or reset pending actions. Use `auto-fill` to retain empty column slots; choose `auto-fit` only when sparse collections should stretch into them. Verify column transitions, sparse and dense lists, long labels and containers narrower than the preferred minimum. Compact inline chips do not need to become full card grids.

Respect safe areas, text scaling and the soft keyboard. Touch targets need enough hit area even when their icon is small. Check keyboard navigation, contrast, accessible names and non-color status cues. Platform window controls keep their platform style inside the custom title bar. Desktop close hides to tray and explicit quit exits. On macOS, opening a minimized workspace from the application icon or menu bar uses the native Dock restore animation and returns keyboard focus to the workspace. At the mobile root, back requires the existing second-action confirmation.

Keep the mobile display awake while a conversation is visible, including offline cached history. Release the display hold while the navigation drawer covers it, on returning home, inactivity, backgrounding or disposal; restore it when the conversation is visible again. This is separate from background connection lifetime. Mobile browsers use Screen Wake Lock where supported in a secure context; denial must not block navigation or start an automatic retry loop.

## Scrollbars and scroll behavior

Conversation messages and Markdown file previews render fenced Mermaid blocks inline using the native diagram renderer, local data and the current theme. Fit diagrams to their column and allow horizontal scrolling for larger diagrams. The file reader keeps each diagram intact when paginating large documents. Its source pane displays the original Markdown. While a reply streams, show its diagram source and lay it out when the message completes. Invalid or unsupported syntax keeps its source visible. Copying a message retains the original Markdown.

Scrollable lists and panels show their scrollbar while scrolling and fade it at rest. Within message bodies, horizontally overflowing Markdown tables and code blocks keep their draggable thumb visible so readers can discover clipped content before a first swipe. Content that fits has no visible thumb. Use one shared thin overlay style without reserving layout width; do not expose a second native indicator. Apply it to device/session/message lists, settings, dialogs and other scrollable regions. Hover alone does not reveal a persistent bar. Preserve keyboard scrolling and accessible navigation.

[scrollbars.go](../../clients/nsgo/hubui/scrollbars.go) owns controller scrollbar policy. Do not copy its timing or sizing into individual pages. Scroll indicators are distinct from download/progress indicators, which stay visible while their operation is active.

A new touch interrupts inertia immediately in both session and message lists. Conversations open at the latest message and follow new content while at the bottom, allowing one logical point for layout rounding. Scrolling up or jumping to an earlier message pauses following and reveals the return-to-latest action. Keep the visible text in place as a reply grows, messages arrive or older history loads. Editing a draft preserves the reading position. Scrolling back to the bottom, activating return-to-latest or submitting a new message resumes following immediately.

On a cached session switch, prepare enough compact message rows for the
destination viewport before publishing its heading, editor and history
together. Fold tool activity when estimating coverage. Use the existing local
handoff time and page budgets. If older pages are slow, present the ready tail
and continue filling from the mounted list.
Measure the rendered history after tool groups fold. When the opening page
leaves room above the first row, prepend older pages while keeping the latest
reply visible. Stop once the viewport fills or history ends. Limit automatic
reads by the retained page and payload budgets. Preserve scroll travel when
dense tool groups fit inside a single viewport. Approaching either end of the
reading window prefetches in the direction of travel, anchored to the visible
row and its inset. Preserve the visible live replies when adjacent tool calls fold into a summary across the page boundary. A change in list geometry during a drag starts a new offset baseline for detecting its direction. Keep the current messages mounted while seeking across
hidden provider output. A sparse page continues the same scroll until readable
content fills the edge or history ends. Reversing a gesture supersedes the obsolete read. Reaching
the newest records rejoins the live timeline. If a page change leaves a resting scroll surface beyond its bounds, restore its measured row and inset once for that reading window and viewport. On entry, align the first measured rows to the latest message. While following, correct a resting offset past the end even when the last row is partly visible. A drag or momentum takes priority until it ends. A new drag or explicit navigation can rearm the correction. A fresh scroll or an inline retry
can repeat a failed read. The return-to-latest action remains a shortcut.

Render the native list in conversation order with end alignment. Let it anchor rows during content measurement. The conversation reserves the keyboard overlap above the workspace bottom safe area once for both the composer and transcript. The final message stays above the composer as the keyboard opens and closes. Preserve the visible reading position when the user has scrolled up. Keep the current scroll intent through keyboard and terminal-divider resizes. If a resize leaves the viewport behind, align it after two quiet layout frames while the user is still following. Ignore pre-layout and stale scroll reports. An upward wheel step at stable dimensions can interrupt latest alignment without a drag-start event. Use the first applied offset after a reading-position jump as the starting point for measuring subsequent scroll direction.

## Unified session directory

The controller stores the desktop sidebar width and compact density alongside grouping preferences. Compact rows retain device and project context. On desktop and Web, Mod+K opens the command and session picker. Up and Down move its selection, Enter invokes it and Escape closes it. Mod+Alt+Up and Mod+Alt+Down navigate visible conversations. The connection panel folds unavailable routes and uses separate address tabs on narrow screens.

The session search sits below the sidebar heading. Its icon shares the left edge of the project folder icons in flat view and the top-level icons in grouped views. New session and Filters share their icon size, color, interaction states and target dimensions. The rightmost filter aligns with the Remote access button at the far right of the footer.

Clearing a session search restores the previously visible row and its offset in both the session list and the Working section, including after a search with no results. If the row has disappeared, return to its previous place in the list.

Each scrollable session list fades into the sidebar background only at edges with more content beyond the viewport. The fade grows with the hidden distance up to 12 points and allows pointer and touch input to reach the rows beneath it.

Remote access opens a panel with the host name, copyable connection code and inline pairing QR above the remote control list. The QR follows the current host registration. Controller-only clients open directly to the list. The plus icon opens the pairing code form directly. Native phones place a scan icon beside it to open the QR scanner. When signed out, show an account icon for sign-in at the far right of the row. The phone sheet reserves space for a short list. When empty, center a single hint pointing to the plus icon. Selecting a device opens management. Each remote row provides access to connection status.
For a paired remote device, show its name, connection state and active route together.
Offer the connection action appropriate to its state, diagnostics and a separately labeled removal action with confirmation.
Use the shared platform logos for the local host and identified remote hosts,
including the four-pane Windows mark. Remember the host platform for offline
rows. Show a generic computer for an unknown platform.
Desktop starts with the local environment plus saved remote environments. Browser
and mobile aggregate remote environments. Cached sessions remain readable while
connections and live directories load independently. New conversation explicitly
chooses an execution device, a ready create-capable Agent and its working path.

Wide desktop layouts center the workspace home composer. Mobile and narrow layouts
anchor both home and new project composers above the bottom safe area or keyboard.
Center the heading in the remaining space and hide it while the keyboard is open.
Fit whole lines between the header and actions, allowing up to five lines at home
and seven in a compact conversation. Scroll longer drafts inside the editor.
The sidebar brand opens
home on every platform. Home text and each conversation’s draft are independent.
With a connected device and a create-capable Agent, show the execution device
beside the folder action. Prefer a ready Agent on the local host, then the first
available remote device in sidebar order. Select that device’s first create-capable
Agent and display the model and reasoning effort reported for its default workspace.
The home picker edits the selection in place. First send uses the chosen settings
in the host’s `~/.reignhub/workspace` directory. The folder action lets the user
choose another device and project before sending. Fresh sidebar project drafts
use the same placement rules, with the project name in the
heading. A conversation with messages uses the transcript and bottom composer.
Dismissing project selection preserves the text. With no available Agent, the
model action offers device setup on controller-only clients and Agent settings on
local hosts. Permission controls require choices from the owning Agent.

An empty session directory centers “No sessions yet” between the search row and
footer. Initial loading, a failed directory read and an empty filtered result
each retain their own feedback. Remote access provides local device management,
connection codes, QR sharing and Agent enablement. Authorized controllers and
revocation are under access management.

The left side of the sidebar footer opens account, settings and help. Show the authenticated account’s first grapheme in a circular avatar. Hover reveals the full display name, which also labels the account control for assistive technology. Its menu includes sign-out for the current device. Theme and manual refresh controls belong inside that panel/settings,
not in the resting footer. Account lookup must be bounded and optional: an
unavailable account service cannot block local or self-hosted navigation.

The default Flat list shows each session's project icon and name above its title.
Status and contextual actions align with the project line, leaving the title its full width.
Pinned sessions and all sessions in Working use this flat card in every view. The main list places pinned sessions first in manual order with a subdued pin immediately before the session title.
A small gap separates them from the remaining rows. The list starts directly with
its content. Project, device and Agent branches retain their own disclosures.

Working is a separate, bottom-anchored list directly above the sidebar footer.
Mount it only when a connected host confirms a matching session is executing. Cached activity
alone cannot open Working. A running session's row moves out of Projects until
it settles or waits for approval or input. Its project stays visible and its
activity still contributes to the project's order. A running pin appears once in Working and returns to its saved rank when it settles.
Order Working by the latest message activity. Place the total immediately
before a trailing chevron aligned with the session rows' Agent icons. Point it
down in preview and right when expanded. The heading keeps its resting appearance on pointer hover and shows a focus outline for keyboard navigation. The heading toggles as soon as one
session is working. When collapsed, show only the session with the latest message activity. In expanded mode, grow upward
with the number of working sessions, capped at the full session-list area. Retain
the user's choice for the lifetime of the workspace, including when the list empties, the mobile drawer reopens or the user switches conversations. Scroll additional
rows within Working. Keep search and the footer outside this area.
When the last task leaves, Projects regains the whole area.

Session pin/unpin and remove actions appear on desktop hover/focus and in the
secondary-click or touch-hold menu. New pins enter at the top.
Users can drag pinned rows on desktop with an insertion marker. Persist the order
on drop. The same menu offers Up/Down for keyboard and touch. Disable moves past
either end. Preserve ranks across disconnects.
Keep pin ordering independent of filters and project sorting.

At rest, session rows show a stable neutral spinning ring for running work, a waiting
indicator for input/approval, and a small brand-colored dot for completed unread work, following light/dark appearance.
Hover/focus replaces this status with pin/remove actions. Keep spinner identity
stable through unrelated updates and preserve the accessible status label.
Idle titles use the full row width inside its padding. Reserve trailing title
space only while a status indicator or contextual actions are visible.
A stable list key alone is insufficient: row construction must subscribe only
to identity, while labels, indentation, status and tooltip contents update in
place. Directory polling must not remount rows, reset animation progress or
close/reopen a hovered hint. Verify repeated metadata refreshes during an open
tooltip and across a full spinner revolution.
Completion dots are controller-local: a fresh observed running → completed/idle
transition marks a conversation unread unless it is currently being viewed.
Opening that conversation clears its dot across duplicate appearances; unread
markers survive restart. Collapsing a tree branch carries descendant
unread state to a single theme-colored dot on that visible parent. Expanded
parents leave the indicator on their visible descendants; expanding is not a
read acknowledgement. Apply the list filters and pinned membership before
aggregation, and propagate through project, Agent and device levels. Opening a
conversation clears both its row markers and any affected parent markers.
Initial historical rows, failed/interrupted work,
unknown state and offline cache never fabricate successful completion. Each
Provider route tracks its own transitions so an idle duplicate cannot settle
another Provider's running session. Completion while this controller is absent
is not inferred from a historical update timestamp.
Projects aggregates all matching unpinned sessions, including those shown in Working. The sidebar filter menu
offers three persistent orders for both branches and sessions. Recently updated
is the default and uses the later of message submission and successful Agent
completion (`recencyAt`), falling back to creation time. Polls and streaming
deltas leave the order stable. Newest created and Oldest created use
`createdAt`. Each branch takes the newest member timestamp for the selected
field. Place unknown times last in every order. Break ties by branch name and
identity, or by session identity for leaves.

The three tree views group by project, device → project, or
device → Agent instance → project. Explicitly assigned multi-root projects have a separate group within their device and Agent. For single-root projects and other sessions, matching host-supplied repository project keys merge across environments. The fallback uses device and full canonical project path. Names alone never merge projects. All levels expand/collapse independently, with no five-row
truncation. Project groups use open/closed folder icons with the same foreground color in
both states; device and Agent groups
retain their respective single type icon. Branches do not display inline session
counts. Their information panel contains the name and matching unpinned session
count, plus the active count when nonzero. Active includes running and waiting
sessions on connected devices; offline cached activity is not counted. Project
panels also list distinct host-supplied repositories and associated directories,
including native project roots without a current session. Deduplicate paths per
device and add device names when a group spans devices. Apply the same filters
and membership as the tree. On desktop, hover or keyboard focus opens the complete directory list in a bounded card. The pointer can move into the card to scroll. Session cards show the working directory and each distinct root of their multi-root project.
Project rows expose a trailing New session action on pointer hover or keyboard focus,
using the same SquarePen icon as the sidebar search row and context menu. Keep the same
action's icon consistent across entry points. Use a transparent background,
highlight and tooltip. It replaces a collapsed
project's unread marker in the same reserved space. Secondary click and touch
hold offer the same New session action; activating it must not toggle the tree
or navigate away from the current conversation. Open the shared creation dialog
scoped to that project and its eligible devices and Agents. Global New session
opens a searchable list with one row per device and sidebar project identity.
Combine sessions from all Agents on that device. For a repository with several
checkouts, show the most recently used directory. A native multi-root project
uses its primary directory and includes all roots in its details. Include pinned projects and host-registered
roots even when they have no sessions. Follow the sidebar Projects tree order,
including collapsed branches and the current grouping. Append choices outside
that tree in project-name order. Searching or filtering the picker preserves
the relative order of its remaining rows. Below the project name, place the
device icon beside a wrapping “device name · full host path” caption. Hover or keyboard focus opens project details on desktop. Touch and hold opens the same details on phones.
A filter icon beside the search field opens the same device and Agent multi-select menu as the sidebar. Its selections apply only to the creation dialog. Choosing a row opens a local draft using the first available Agent on that device that matches the active filters. A registered project carries its owning device, Provider and ID into the draft. The pencil beside the project opens its definition for editing.
The project editor stacks the optional name, device and source folders under persistent labels. Give the name and device fields the same width and height (40 points on desktop, 44 on touch). An empty folder list has a single centered chooser. Selected folders share a bordered list with primary and removal controls. Selecting a folder name reveals its full path. The project form keeps a separate name and ordered folder selection per device until submission. The first selected folder is primary. Promoting a folder moves it to the front and removing the primary promotes the next. An empty name uses the final primary folder's basename. The device is fixed during an edit. The folder picker opens at the device’s home. A single row aligns Back, the editable path and Add folder. Typing the last path component immediately filters the parent’s children by a case-insensitive substring. Selecting a row enters that directory and appends the separator. On desktop and Web, Up and Down highlight a result while focus stays in the path field. Return enters the highlighted folder. With no highlight, Return and Add folder accept the current path only after the host has listed it and it ends in a separator. Filtering reaches later pages, and scrolling loads further matches. Creating a folder is a separate action below the results. A confirmed creation opens the first draft. Confirming a change of Agent synchronizes the project on that same host and keeps the first prompt pending until submission.
The model picker shows the device's enabled Agents in a leading icon column for
both drafts and existing sessions. Existing sessions highlight their bound Agent
even while the device catalogue is unavailable. Browsing another Agent previews its
models and effort levels. Closing the picker with a different Agent selected asks
for confirmation once. Returning to the original Agent discards the preview.
The picker stays closed after confirmation or cancellation.
Confirmation opens a branch draft on the same device and in the same working directory.
Read recent user and assistant text across transcript pages. The first submission
quotes this history with the new request. Limit the inherited text to 64 KiB and
256 messages, and identify omitted content. Show the quoted conversation in
a disclosure on the submitted message. Historical attachments, tool state and
permission grants belong to their source session. The source retains its draft.
Within an unbound draft, changing Agents preserves text and attachments and
applies the model and effort chosen in the picker. Untouched choices use the Agent's defaults. The first submission binds the native session.
Agent lists put available entries first and retain their default order within
each availability group.
For a new Codex session, subscribe immediately and start reading history when the
first turn emits activity or submission settles. Briefly retry missing session
metadata on first send. When Codex reports that the first turn is still being
written, show a waiting state and continue retrying history, including on re-entry.
If the native turn list reports `list_turns is not supported yet` (RPC -32601)
on a newly created session, keep the waiting state and retry the read for up to
15 seconds from the first activity or submission result. Reopening the session
uses the same deadline. A persistent read failure exposes the history retry
action. Submission happens once.
A definite creation failure keeps the draft editable. An unconfirmed creation
cannot be submitted again automatically or manually from the same draft.

Below each session title, place the host platform icon and device name on the
left and align the Agent brand icon to the right. Use the localized local-device label for sessions on this controller’s own host. Truncate long device names to
one line. Include the full device and Agent names in the accessible row label.
Session tooltips use icon-and-text rows
for title, device, Agent, model, execution directory and Git branch. The branch
comes from the owning host's execution checkout, not the project group's main
checkout or the controller's filesystem. Detached HEAD shows a short commit ID;
absent Git metadata adds no placeholder. Refresh these values without replacing
the open panel or advancing session recency. Keep the panel bounded and themed,
with a border and shadow. Opening a context menu dismisses the hover tooltip.
Use a frosted session menu with aligned monochrome outline icons, the selected session title color and a row
highlight on hover or keyboard focus. Use short action labels without trailing ellipses. Give touch rows at least 44 points of height.
The session group offers pinning, renaming, forking and removal for the invoked row.
The directory group opens local desktop folders and copies the working path or
the host-provided Git origin. Keep the Git action disabled when the origin is absent.
The fork submenu offers the current Agent or another Agent on the source device.
The Agent picker opens with a search field that filters by name or provider ID and keeps available Agents first.
Both choices use the source session's working directory. A portable fork inherits
recent conversation text and binds its chosen Agent on first send. The underlying
fork operation accepts a separate destination device and project.

### Search results

Center the no-results message horizontally and vertically in the visible results area.
Use one short, localized line in secondary text. Allow wrapping on narrow screens
and announce the state politely to screen readers. Keep the search field, filters
and adjacent controls in place and exclude them from the centering area. The
controller uses `emptySearchResults` for inline lists, pickers and search menus.

Use a borderless search field in the sidebar and in the new-session picker. Both fields have a leading search icon and a subtle rounded fill on pointer hover. While the query contains text, show a trailing clear button. Clearing restores focus to the field and keeps the selected filters. Align the picker icon with the project titles below. Keep filter and folder actions on the right. Escape and a press on the backdrop dismiss the picker. Its accessible dialog name supplies the title to assistive technology. Desktop entry focuses the search field.

Place title search, New session and the filter button in that order above the session list. Search case-insensitively across all sessions and preserve the selected view and ordering. Show matching rows directly. Each filter menu offers device and Agent choices with their respective icons and a
checkmark. Device options follow the Remote access panel order. The sidebar menu places Projects above Devices. Its searchable multi-select lists project groups from the full session directory in sidebar sort order. Keep the search field visible above bounded results and retain selections when the query changes. The sidebar menu also offers List view and sorting. Keep Clear filters in the menu.
Desktop menus support hover, click and keyboard selection; Escape closes one
level at a time. Narrow windows and touch use drill-in sheets with a Back row.
With NSGo `v0.2.0`, programmatic menu focus reaches the native/DOM keyboard
target on macOS and Web. Directional submenu navigation and Return/Space
selection are covered by platform tests, alongside Tab traversal. Keep these
checks on dependency upgrades; headless focus assertions alone do not validate
keyboard delivery.
Each dimension supports multiple selections (OR); dimensions combine with AND. An empty selection means all. Agent filters identify the
Provider across devices. Filter options come from the complete directory so
selections remain reversible. One sidebar selection applies to pinned, browsing and working sessions.
Filters are temporary view
state. List view, pins and tree branch expansion are locally persisted. Filtering does not
change the selected conversation or its execution route.

Grouping and pin changes must preserve the selected conversation,
input identity and draft. Execution always uses the session's own environment
and Provider, never a group's display identity.

## Connection and message behavior

The desktop and Web command palette uses NSGo `ui.Command` for keyboard
navigation and selection. Command+K (Control+K on other keyboards) opens it.
Retain the same session matching as the sidebar and cap results at 100.
Touch session rows reveal Pin or Unpin on a right swipe and Remove on a
left swipe. Preserve the long-press menu and require the existing removal
confirmation. A full swipe alone never commits an action.

Reopen the last visited session from the local or refreshed catalogue on startup,
including when its device is offline. Explicit navigation takes precedence over
late restoration. A removed or unavailable session must not force navigation to
an invalid conversation. Persist unsent text, model choice and attachment bytes
per device/Provider/session, and restore them without depending on the original
file or remote upload lifetime. Keep navigation responsive during restoration;
disable edits until its result is known, and offer retry after a storage failure.
Follow the Agent's current session model. Unchanged metadata must not undo a local
model selection, while a subsequent external model change supersedes it. Persist
the last known Agent model with the draft selection so asynchronous restoration
cannot overwrite newer session settings. Missing model metadata is unknown.
Consume the draft into the existing outgoing-message flow on submission; never
let an older read or send completion overwrite a newer draft. See
[controller persistence](architecture.md#controller-drafts-and-navigation).

Message composers disable spell checking and automatic spelling corrections so code, paths and branch names stay as typed.
Desktop message composers use Enter to submit and Shift+Enter to insert a native
line break at the caret or replace the selected range. Preserve input-method
composition, Unicode selection and undo; committing a composition must not send
the message. On native macOS, initialize the multiline editor's scroll layout on
entry. AppKit can discard marked text if the first soft wrap switches text layout
engines during composition. Mobile software Return inserts a line break and the explicit send
button submits. Keep editor identity and multiline drafts through background
updates and send completion. User message bubbles preserve typed line breaks when displaying both outgoing and stored messages.

In compact layouts the empty, resting composer shares one row between the attachment
button (when supported), a single visible line of the editor and Send or Stop.
Tapping the editor or typing on a hardware keyboard opens a bounded multiline
editor above the action row. A nonempty draft keeps this layout when the keyboard closes, focus moves or the conversation reopens. Long drafts grow up to seven lines within the available height and scroll inside the editor. The compact permission trigger shows the same triangle on a transparent 44-point touch target. Preserve its size alongside long model names and expose the mode name to accessibility.
The menu retains its labels and selection.
Keep the same editor and draft while using the model or permission picker and
when returning to the resting layout. Clip the native editor to its text viewport so a scrolled draft stays inside both the resting line and the expanded field.

Entering a conversation focuses its composer once, after its saved draft has
loaded and editing is enabled. On phones and tablets this focus accepts hardware
keyboard input with the software keyboard closed. Tapping the editor brings up
the system keyboard. Returning to another conversation requests focus
for that entry; streaming, polling and theme changes do not request it again.
Cancel pending focus with the conversation scope, and never let an older draft
restore move focus after navigation or beneath an open dialog. Verify actual
keyboard input without clicking or explicitly focusing the field in the test.

Place the copy icon at the outer edge of each message footer, with the timestamp toward the center. On a failed user message, the retry action sits between the timestamp and copy.

Message text selections use AppKit, the iOS or Android selection menu, or the
browser context menu on Web. Each message has one selection area for its
Markdown, including list items, quotes, table cells and code. While a reply
has selected text, hold its displayed content so incoming updates preserve
the range. Show the latest content when the reader clears the selection.
Keep the Android transcript scrollbar's native
view confined to the edge so readers can long-press either participant's text,
adjust the handles and copy the selected range. On Windows and Linux, secondary-clicking a message
with an active selection offers Copy and Select all. Copy uses the selected
range captured when the menu opened. Select all extends the highlight across
the current message body. Returning to the composer restores its own editing
shortcuts.

Code-block copy actions use transparent icon buttons with hover/focus emphasis,
an accessible name and tooltip. Replace the copy glyph with a check briefly on
activation. Keep their hit area outside selectable code and reserve space so the
button cannot cover the first line. Composer image thumbnails open the shared
large-image preview without sending or downloading the attachment. Removal is
a separate action anchored to the thumbnail's upper-right corner, within its
reserved hit area rather than a detached neighboring column. Hide the remove
icon at rest; reveal it on thumbnail hover or keyboard focus within, keeping it
visible as the pointer moves to the button. Secondary click and touch long press
offer the same removal without opening the preview. Preserve the
preview hit target and image identity while uploads progress or images reorder. In compact layouts, draft attachments and sent user image thumbnails retain their size and source order in a single horizontally scrollable row. A short sent row aligns with the trailing edge of the bubble.
Preview download/close actions follow the same icon-button
rules; downloading local draft images works without a connection.

Device rows show availability, not connection stages or transport paths; failed presence reads are unknown, not confirmed offline. Offline devices remain accessible through cache. Connection status distinguishes connected, connecting and disconnected. A connecting device uses the wireless icon alone, with its state available to screen readers. Host-capable clients show the local pairing QR as soon as the host provides its current connection ID, service and public key. Show native QUIC paths as `P2P · UDP` or `Relay · UDP` in connection summaries and retain the negotiated protocol name in diagnostics. Keep the device identity and current channel metrics fixed above the scrolling diagnostics on desktop and phone. The control service is the first diagnostic below the metrics and groups directory and signaling observations. Keep the force-relay control beside retry or cancel in the fixed footer. Show the selected channel’s response latency, rates, duration, outstanding requests and last data age. The transport list shows each path’s protocol, state and measured verification latency. Every relay uses the same relay title with its transport protocol and its public endpoint underneath. Show assigned relay transports in that list until their connection status is available. Show current-channel metrics immediately for a connected device, using a dash for pending samples. Summarize each P2P protocol in one stable row per device. Show its strongest observed state and the lowest measured latency among attempts in that state. Keep individual dial endpoints in diagnostics. An initially collapsed Candidate addresses section lists the controller and host in independent columns, with each observed transport, address and available mapping source. Group STUN observations by service address within that section. Show UDP and TCP results separately under each address and mark mappings selected by the current direct path. Keep IP families, candidate details and signaling information in the copied diagnostics. The force-relay switch works during pairing, reconnect and connected use. A verified selected path is in use. Other healthy verified paths are standby. Use the current dial race and path pool for these states, and keep retry history in the copied log. Independent paths can carry traffic during a service outage. Keep authorization prompts and recovery actions in the panel.

Keep a submitted bubble mounted as its Provider echo arrives. Delivery feedback and actions share a fixed-height row. The composer’s single action button shows a spinner until the send request settles. An empty draft shows Stop when the current turn can be interrupted. Text or an attachment selects Send, subject to the Agent’s follow-up capability. Enter submits a draft and leaves an empty active turn running.

Send acknowledges immediately and retains a recoverable draft/pending message until acceptance. Explicit failures offer retry next to copy; unknown outcomes display pending confirmation and never offer a replay. Restored in-flight sends are also unconfirmed. Reconcile echoes even after an error response: a write can persist before its acknowledgement or presentation fails. Only a successful complete fresh history read begun after a definitely settled submission may remove an absent failed overlay; partial or paginated history cannot prove absence. Pending and failed overlays retain their original send position using persisted predecessor identities, including when predecessors receive remote IDs or disappear; later replies do not push them to the list end. Long-press copy and selection must survive background updates.

Agent-owned queued follow-ups are separate from delivery overlays and executed
chat history. Show them in order as compact rows immediately above the composer,
with one quiet section label, a single-line text preview and attachment presence.
An empty queue occupies no space. Use spacing rather than another nested bordered
card; bound the queue height and scroll additional entries. Activation by mouse,
keyboard or touch opens selectable full text and attachment names. Reveal the
details affordance on hover/focus, and keep it visible without hover. Preserve
the editor, its draft and an open preview across queue updates. Unknown/offline
state retains the last known list with a synchronization hint; only an explicit
current empty list clears it. Never infer queue consumption from matching text,
because equal prompts can be separate submissions. Queue actions require actual
Provider support; a preview must not pretend to send, edit or remove a message.

During a session switch, present the destination heading, composer and locally
available message page together. If local storage is slow, show the destination
loading state and keep navigation responsive. Initial verification preserves a
readable cached page until the complete response arrives, including when the
cache becomes readable during verification. When the opening page splits folded
work, include the start of that turn within the live window budget so its
disclosure appears alongside the original prompt and follow-ups. A refreshed snapshot
updates the visible messages in place. Keep the same leading message when it
still exists, so additional history before it loads through scrolling or viewport
fill. Recycled reply cells render their current text on the first frame. Directory titles
survive updates with missing names. Localize the unnamed fallback at display time.

Initial and incremental history render received content progressively in conversation order. History catch-up dots float above the composer without changing list height and disappear when caught up, even if the Agent is still generating. Watch and history loading have separate states. Spinners keep their identity across updates; a typewriter effect must not conceal buffered delivery or delay already received text. Back, cancellation and connection details remain responsive throughout synchronization.

Separate process updates from the final answer using Provider message metadata.
While a turn runs, show its incoming commentary and activity. Once the turn is
terminal and a visible answer is available, fold explicitly marked `commentary`
and typed tool activity into one collapsed Work details entry per turn, at the
first process position. A recorded context compaction appears in sequence as a
separate muted icon and label. It separates the process groups on either side.
Subsequent steering messages do not create additional
process disclosures; their process records join the same chronological detail
list. Keep user/steering bubbles, all answer content and attachments in order; never
guess that an unclassified assistant message is disposable process output.
Show a failed turn once, inline after its last message. Use a localized cause
when the host supplies one and a generic execution failure for older history.
A failed response leaves its accepted user message in place. Intermediate
retry notifications and user interruptions have their own lifecycle.

Without an answer, preserve the available commentary, including failed,
interrupted and partially synchronized turns. Expanding details uses a bounded,
virtualized list, retains safe activity metadata and never exposes raw tool
output or private reasoning. Refresh preserves the expanded state and final
answer identity; pending submissions retain their predecessor through folding.
When the Provider supplies the turn's recorded elapsed time, label the single
process disclosure with localized duration text (for example, `Worked for 2m 15s`).
Use seconds, minutes and hours as needed; show less than a second for subsecond
durations. Show the whole-turn duration on a single unsplit disclosure, including turns with steering
messages. Unknown timing keeps the neutral Work details label.
Never time history loading or sum overlapping tools to invent execution time.
Late timing updates change the label without remounting the disclosure or answer.

Message navigation runs in conversation order. Clicking a tick jumps directly to the virtualized target without animated scrolling through intervening history. Hover previews open promptly and show the instruction followed by the beginning of its matching Agent response, truncated to a compact size. Do not borrow a response from a later instruction. Keep navigation targets and open previews stable during streaming updates. Nearby ticks may form a short hover wave; honor reduced motion and retain keyboard access.

Collapsed tool rows show a single-line activity summary. Use the current action’s icon while running and a folder for a completed group of mixed actions. Expanded steps use the icon for each reported action. A running shell command shows an action label, with the full command available on expansion. Historical groups show counts even if a tool record still reports an in-progress status. Tool activity summaries use text emphasis on hover: illuminate the whole label and icon without a full-row background. Preserve the running shimmer's identity, visible press feedback, keyboard focus and expand/collapse behavior. A soft two-second highlight sweeps across the stationary label only while a tool is running at the connected turn’s live tail. Reduced motion shows the static label. A later message or tool group stops the earlier group's shimmer; completion stops all of them. Historical groups must not imply concurrent execution merely because their turn is still running.

On desktop, hovering a message attachment card or image thumbnail shows its full filename in a wrapping tooltip. Reveal the actions on hover or keyboard focus. Let the filename use the card’s full content width at rest. Reserve room for the visible actions on hover or keyboard focus, and give each action its own tooltip. For a message from the native desktop's local device, place Open Containing Folder immediately before Download on the card, in its context menu and in the image preview. Select the original file in the system file manager, using the session's named attachment copy when the original is unavailable. A secondary click shows the full filename above the available actions. Clicking a desktop image moves keyboard focus into the gallery so one Escape closes the preview even after typing a draft. Its context menu and the message thumbnail share Copy Image, Download and the applicable local folder action. Copy Image puts the full-resolution image on the controller clipboard, fetching the original when necessary. Draft thumbnails also offer Copy Image. Choosing Copy Image closes the menu immediately. Only a failed copy shows feedback on the initiating image. Opening the file manager and adding a download already provide direct feedback and need no success notification.
On mobile, tapping a file attachment opens a swipe-dismissable bottom sheet. Group the file icon, full filename and available format and size together, then place a full-width download button below them and above the system gesture area. Wrap long filenames and scroll the name area when needed to keep the actions reachable. Tapping an image card, inline image or sent user thumbnail opens that image directly in the gallery. Center the current filename over the image in the preview toolbar and place file actions on the right. Show the page count on the left and the previous and next buttons beside the image only when the gallery contains multiple images. Long names wrap and scroll within the title area. Swiping a strip scrolls the images. The gallery fits the complete image at its intrinsic aspect ratio. A mouse wheel or pinch zooms around the pointer or fingers, and dragging pans. Desktop full screen fits the complete original to the viewing area. On phones, full screen starts with the complete photo centered against black and immersive system bars. A single tap toggles the floating toolbar and gallery navigation together. Both start hidden. Toggling controls preserves the photo’s position and zoom. Double taps, pinches and drags operate on the photo independently. Pinch out to enlarge around the initial two-finger midpoint, pinch in to see the complete image, and use one finger to pan. Keep toolbar and navigation actions inside the safe area. In a mixed reply, place the images together above the file rows. Message photos, including inline Markdown images, use 88-point square thumbnails with a centered crop. Reply photos wrap from the leading edge with an 8-point gap. File cards wrap with an 8-point gap. Size each card to the filename, file icon and padding, capped at 260 points and the available message width. Hidden actions contribute no width. Keep the original order within each group. Sent user photos use compact square frames above the bubble. File rows and the file sheet share neutral, file-type-specific icons. The sheet uses the greater of its minimum bottom spacing and the system safe inset.
Markdown file links and attachment cards open a selectable, rendered document directly on desktop and touch devices. On a native controller, links and Markdown attachment cards from the local device open the current working file. Resolve relative paths against the session directory. If the file is gone, try its scoped attachment. Downloading from the local preview saves the bytes on screen. Center loading feedback and group a preview error with its retry button in the middle of the reader below the toolbar. Remote previews read the session’s exported attachment, including Markdown references with a source line. The toolbar places the filename beside icon actions for download (for attachments), reveal (on a local desktop), expansion and close. Expansion fills the current application window and preserves the document and scroll position. Markdown opens in Preview. Trailing toolbar icons select Preview, Source, or Split view. Compact layouts use one icon to open the view choices and a separate More menu for secondary file actions, with Close always available. Source is selectable, read-only text. Split view places source on the left and rendered Markdown on the right. Scrolling either pane moves the other to the same relative reading position. Switching views uses the loaded document. The same toolbar serves plain-text previews. Local and remote documents share an inclusive 8 MiB limit. Prepare Markdown outside the UI callback and mount long documents in a virtualized reader.
A link to an exported image on a remote device opens that image in the message gallery. Download starts only when chosen and provides immediate feedback, progress, cancellation and errors. For other formats, a local file hyperlink reveals the file
in the system file manager, while a remote route uses the ordinary attachment
download flow. Keep the theme accent and pointer cursor on message links.
Resolve relative local references against the session working directory for file-manager selection. A remote path never
opens a controller-local file; downloads require an attachment exported by its
Provider. On native clients, pick the destination directory before starting a download. An accepted file shrinks toward the upper-right downloads control over 640 milliseconds. Respect reduced motion. The download icon badges queued, transferring and saving tasks. In a compact conversation, the flight lands on More. Its badge sums the visible menu entries’ counts for workspace downloads, open terminal tabs in the current conversation and active port forwards on the selected device. Show each count on its menu row and hide zero counts. The workspace owns the directory request and transfer across menu dismissal, row replacement and navigation. On a phone, confirming the directory acknowledges the new task immediately. A failed row shows a short failure status and a play icon to resume. Continuing reuses the selected destination and available checkpoints. Android retains the selected SAF tree’s write grant when the provider allows it and starts subsequent pickers in the last authorized directory. If the grant expires, retry opens the picker for that task. Downloading the same attachment from its message also reuses its cached ranges, including after restart. The downloads list uses a swipe-dismissable bottom sheet on touch devices and a toolbar popover on desktop. Each row shows the file type, name, known total file size and status from queueing through completion or retry. Use icon-only actions with accessible names and touch targets. A trash button removes the record and stops a queued or active transfer. Removing a completed row preserves the saved file. Allow the system save to finish before enabling removal. Download rows fill the popover width. A saved row shows the actual filename and its directory on separate lines. Keep the filename and directory as plain text. Place Open File and Open Containing Folder beside each other before Delete. The first opens the saved copy with its system handler and the second selects it in the desktop file manager. Android opens the saved document URI with a temporary read grant. Opening an APK hands off to the system installer, which manages source authorization and installation confirmation. iOS offers the file action. Concurrent files with the same name receive distinct destinations. Web hands a verified Blob to the browser download manager. Missing/unavailable files provide visible feedback. Ordinary inline file attachments still expose their download action in the
attachment collection. Source-location references to other file formats show a code icon, basename and line in the text. Hover reveals the full execution-device path and location. These references have no file action. Preserve filenames and extensions. A corner toast alone is not adequate download feedback. Place uploaded images and files above the user’s message, aligned with the trailing edge of the bubble. In a mixed message, show the image strip first and file cards below it. Agent attachments follow the reply text. A standalone Codex file citation displays the cited filename. Copying the reply preserves this readable reference. Keep preview and download hit targets separate in both layouts.

Desktop and web conversations accept file drops over both the transcript and the composer. Highlight the drop area while files hover. A file released directly over the text caret becomes an attachment and preserves the draft. An ordinary text drag or pasted path stays editable text. Dropped files and picker selections enter the current draft in selection order through the same upload queue. Keep the terminal and sidebar outside this target.

Upload cards enter a queued/pending state immediately. Show actual acknowledged
progress as a centered percentage below the thumbnail, capped at 99% until the
host confirms completion. Do not add a progress bar. A failed upload replaces the
percentage with one transparent retry icon in the same centered footer; explain
the error in its tooltip and expose retry in the context menu. Keep footer bounds
stable across progress, failure and completion, and preserve image identity during
updates. Removal stays at the image corner with hover/focus disclosure; retry and
remove must not open the image preview. Supply accessible labels and the equivalent
touch context menu. Queue excess files behind the shared concurrency limit instead
of rejecting them as busy.

Image preview uses local draft bytes and remains available while a transfer is
queued, uploading or failed. Normalize clipboard BMP data to PNG before rendering
and transmitting it, including matching filename and MIME type. Prepare images off
the UI loop with bounded concurrency, dimensions and output size; cancellation or
navigation must not attach the result to another draft. Failed decoding shows an
explicit placeholder rather than a blank image. Persist normalized bytes under a
new upload identity so an earlier cached draft cannot substitute the old bitmap.
Use the draft image in memory for the submitted message. After a remote image
upload passes digest verification, store its original bytes in the existing
controller preview cache under the destination device, Provider, session and
digest. A cache write failure still allows sending. A sent image keeps its mounted tile and displayed bytes
when the Agent confirms the same content under a new attachment ID. Preview and
download actions use the confirmed metadata. A verified cached original can also
supply a missing thumbnail when reopening the session. The gallery keeps the
displayed thumbnail while it reads the original, supports retry on read failure,
and cancels reads on dismissal or navigation to another image.

Controller disk storage caches verified remote previews on read. Visible images,
explicitly opened UTF-8 text attachments (up to 8 MiB), and inline
visualizations can populate it. File cards and action sheets use metadata until
the user opens a preview or starts a download. Local previews read the scoped
host source directly. Preview keys include device, Provider, session, content digest
and variant. A hit extends the seven-day idle lifetime. Cache operations reclaim
expired entries and can evict the oldest previews under storage pressure. There
is no aggregate preview budget. A failed cache write still delivers the verified
preview. General settings can clear the cache for all source devices on this controller. Each device’s management panel can clear its own partition, including while the source is offline.

A save may reuse a verified preview. A fresh download writes only to its
destination, with temporary ranges for resumption. Successful saves and explicit
cancellation discard those ranges. Idle checkpoints expire after 24 hours.
Clearing previews and checkpoints preserves unsent drafts and saved files.

The copyable connection log includes redacted events, the current route states and passive samples from authenticated traffic, including response latency, transfer rate, pending requests and connection age. Response latency includes host processing and queueing; it is not network RTT. Do not present application errors as network quality or packet loss. The reliable data-channel transport does not supply a portable packet-loss percentage; omit it rather than derive it from RPC outcomes or unrelated audio/video statistics. Omit metrics unavailable for the active implementation; use an unavailable placeholder only for supported metrics awaiting a sample. Do not add probes, traffic or new polling loops solely for this panel.

## Web startup progress

Use one overall bar and percentage, without byte sizes or extra small bars. Within it, display real downloaded ranges at their segment positions so parallel requests are visible. Completed segments join without permanent gaps. Distinguish download, compilation and initialization; downloaded bytes do not mean the application is ready.

## Review and verification

Check light/dark, wide/narrow, touch/keyboard and the changed platform behavior. Exercise delayed, failed, cancelled and unchanged-result actions; verify feedback on the actual control rather than merely checking the request ran. Test breakpoint boundaries, long content, keyboard transitions, scroll anchors and idle/active scrollbar states. Supply relevant screenshots and use the [validation guide](validation.md). Native inertia and system-window behavior still need real-device checks.

## Agent questions

Present Agent questions as an explicit form, not a generic permission prompt or
raw tool JSON. Options remain unselected until chosen, with custom text available.
Activating an option confirms that answer immediately: advance to the next
question, or submit the complete answer set on the last question. Send/Next
belongs only to custom text, even when that text matches an option label.
The custom editor follows the message composer's keyboard rules. Desktop Enter
activates Next or Send for a nonblank answer. In multiline answers, desktop
Shift+Enter and mobile Return insert a line break.
When the software keyboard opens for a phone answer, align the bottom of its
response bar just above the keyboard, including for questions at the start of
history. Give the answer the message composer's space and hide the jump-to-latest
button while editing. Restore the composer with its draft when the keyboard closes.
Multiple questions use a compact step indicator and previous navigation; retain
prior answers when going back. Offer Skip
only when the Provider allows it. Use the theme color for the selected option,
neutral surfaces and a clear busy state on the activated option or custom Send.
Disable the affected form during its
submission, preserve its draft after definite rejection and keep other sessions
navigable. Drafts are scoped to device, Provider, session and request and remain
memory-only. Resolved/expired questions disappear; uncertain writes are not
replayed. A pending form with a source item belongs at that item in the transcript, including when paging history. An older pending read must not restore a confirmed dismissal. The adapter owns vendor IDs and answer encoding.

Keep the form compact: one enclosing surface, a muted icon/header, the question,
closely spaced option rows and one shared response bar. Align option numbers with
the first text line, keep descriptions directly below their label, and show a
check in the numbered badge for selection. Reserve trailing space for hover/focus
feedback without shifting text. Number badges indicate order, not keyboard
shortcuts. Use a subtle row hover and the theme accent for explicit selection.
Do not show a redundant `1 / 1` step counter for one question. Put multi-question
back navigation in the header. Optional forms can expose an accessible close
action that skips all questions without submitting the draft.

Keep the custom editor and Skip/Send controls inside one response bar with a visible focus state. On phones, give the editor its own line and right-align the actions below it. Measure wrapped text at the actual editor width, grow to five lines and scroll longer answers inside the editor. Use one shared
leading column for header glyphs, option badges and the editor glyph. Match their
visual size and alignment, not just invisible wrapper centers; account for
border insets in row padding. Balance an unframed glyph against the badge's inner
symbol, not its outer border; diagonal shapes can look oversized at equal bounds.
Keep the alignment column stable when adjusting the glyph size. Let the editor
shrink or grow vertically for text without pushing actions outside the card.
Use compact pill actions on pointer devices and retain touch-sized targets.
Avoid large empty gaps between options or a separate oversized footer. Keep
the editor, selection and pending state stable while other messages update.

Answered questions use the ordinary user-message bubble and its existing padding.
Show the question as muted context directly above the answer, with a small gap.
Do not add a nested card, check icon, status heading or labels such as “Answered”
and “Your answer”. Multiple question/answer pairs share the same bubble with
consistent spacing; internal request IDs remain hidden.

A submitted draft is consumed immediately into its delivery row. Late native
input echoes must not restore it. Key, paste and input-method actions begin a new
draft, including identical text; completion of the previous send never clears
that draft. Return uses the editor's final submitted value. Keep editor identity
and focus stable rather than remounting the field to clear it.

## Opening development services

The device that opened a native page owns its window identity and web profile.
On macOS 14+, iOS 17+, Windows and Linux, share a named profile across a
device's pages and request its deletion when forgetting the device. Older Apple
systems use ephemeral views. Android uses distinct loopback hostnames per
device and service with mapping-scoped cookies. Arbitrary third-party sites
on Android still use the system WebView's shared profile. Keep visualization
documents sandboxed and separate from device profiles.

The camera action saves a PNG of the visible page through the system file
picker. Use the WebView snapshot API for services. The trusted toolbar captures
only the rendered bounds of an inline or expanded prototype. Preserve the
prototype's access restrictions and handle cancellation without an error.

Clicking a loopback web link in a message opens the service on the device that owns the conversation. Local links open directly and remote links create or reuse a device and origin mapping. Native desktops open HTTP(S) message links, including local and forwarded services, in independent ReignHub WebView windows. Service and expanded prototype windows use the same borderless frame as the main window. One draggable toolbar shares its row with the window controls and preview actions. The WebView fills the width below it. Opening the same destination focuses its existing window. The toolbar opens the current route at the same mapped URL in the system browser. Copying the address in the ports panel makes it available to other local clients for the lifetime of the mapping. On mobile, opening a preview keeps the current conversation visible below it. Drag the divider to resize, expand to full height, or hide the page. Hiding and restoring from the conversation toolbar keep the same WebView and its navigation state. The preview toolbar exposes hide, open in the system browser and close as distinct actions. Show loading and retry feedback inside the preview. The ports panel shows the actual local origin for allowed-origin configuration, supports a preferred local port and lets the controller stop an active mapping. The browser controller directs users to a native client for remote forwarding.

Codex visualization references in assistant messages render at their original position as labeled interactive WebViews. Mobile previews always use a 360 × 640 CSS viewport. Desktop offers that phone layout and a 1024 × 640 desktop layout. Regular references start in phone layout and explicit wide references start in desktop layout on desktop. Fit the selected viewport proportionally in the message or expanded preview. Change layout on the mounted page. Expand into a separate preview window on desktop or the full-height preview on mobile, with drag, hide and restore. The browser action can open the sandboxed document in the system browser. Inline and expanded views share the fragment’s bounded widget state in memory. Keep surrounding Markdown selectable and preserve the native view while adjacent text streams. Read verified, session-scoped HTML attachments from the originating device. Each fragment runs in an opaque sandbox with bounded content height. A missing export shows an unavailable state.

## Reviewing code changes

Float the current turn’s file count over the bottom of the timeline. Keep the list viewport and composer geometry stable. The pill shares the compact toolbar material. A new turn hides the previous review immediately, including while its first message awaits acknowledgment. Show added and deleted line counts when available. Opening the entry shows one collapsible
header per path and a unified diff with line numbers, syntax highlighting
and wrapped code. The code column supports text selection and copying. A file’s
Select code action shows contiguous excerpts from before or after the change.
Each excerpt preserves source indentation and line breaks when copied across
visual wraps. Phones use the tall bottom sheet. An unavailable comparison
keeps its file header. Starting a new turn or switching conversations updates
the composer entry independently of the draft.

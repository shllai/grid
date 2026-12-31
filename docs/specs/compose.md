# Page compose strip and terminal input

[Shell layout](surface-layout.md) · [SHL-155](https://linear.app/shllai/issue/SHL-155) · [SHL-186](https://linear.app/shllai/issue/SHL-186)

Mount one `ComposeStrip` in the shell's bottom bar for the selected Page. Show a target picker chip listing every visible terminal Tab on that Page, defaulting to the last focused visible terminal. Immediately before sending any input (`submit`, `insert`, or `enter`), revalidate against live workspace state that: (1) the active host matches the target host, (2) the selected Page matches the target Page, (3) the target Tab still exists on that Page as a `terminal`, (4) the target Tab remains in `selection.visible_tab_ids`, and (5) the target terminal's reconciled state is `live`. If any check fails (moved, hidden, closed, exited, or host switched), abort before transmitting any bytes, preserve the unsent draft, and display an error toast.

A Plan, webview, or settings Tab can take focus while a terminal remains visible. Keep the last terminal target selected and the strip mounted at stable height without unmounting or triggering a PTY resize. Hide the strip only when the Page has zero visible terminal Tabs. Drafts and sent-history stay scoped per host and target (`grid-v2:<host_id>:<tab_id>`).

## Input contract

| Key | Empty or whitespace-only compose box | Text in compose box |
|---|---|---|
| Enter or Cmd/Ctrl+Enter | Send bare Enter, submitting any input already in the terminal | Bracketed paste at the cursor, verify echo and submit the combined input |
| Shift+Enter | Insert a local newline | Insert a local newline at the caret |
| Alt+Enter | Consume without sending | Stage a bracketed paste and verify echo, leaving it unsubmitted |

Staging then pressing Enter lets a person inspect or edit the draft first. Bracketed paste keeps embedded newlines literal. Interactive appends preserve existing input at the cursor without injecting a separator. Unattended agent sends retain the [draft protection](agent-messaging.md) and must hold when input is present. An ambiguous send must never be replayed automatically.

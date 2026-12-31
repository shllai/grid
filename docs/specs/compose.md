# Page compose strip and terminal input

[Shell layout](surface-layout.md) · [SHL-155](https://linear.app/shllai/issue/SHL-155) · [SHL-186](https://linear.app/shllai/issue/SHL-186)

Mount one `ComposeStrip` in the shell's bottom bar for the selected Page. Show a target chip with a picker containing every visible terminal Tab. Default to the last focused visible terminal. Revalidate the host, Page and target before delivery. Never send to a hidden, moved or closed target using stale focus.

A Plan or webview can take focus while the terminal remains visible. Keep the target visible and the strip mounted. Hide the strip only when the Page has zero visible terminal Tabs. Drafts stay scoped to their host and target.

## Input contract

| Key | Empty or whitespace-only compose box | Text in compose box |
|---|---|---|
| Enter or Cmd/Ctrl+Enter | Send bare Enter, submitting any input already in the terminal | Bracketed paste at the cursor, verify echo and submit the combined input |
| Shift+Enter | Insert a local newline | Insert a local newline at the caret |
| Alt+Enter | Consume without sending | Stage a bracketed paste and verify echo, leaving it unsubmitted |

Staging then pressing Enter lets a person inspect or edit the draft first. Bracketed paste keeps embedded newlines literal. Interactive appends preserve existing input at the cursor without injecting a separator. Unattended agent sends retain the [draft protection](agent-messaging.md) and must hold when input is present. An ambiguous send must never be replayed automatically.

# Sidebar status precedence

[Grid.app layout](surface-layout.md) · [SHL-186](https://linear.app/shllai/issue/SHL-186)

Preserve the information density of the earlier agent row. Overloading one colored dot would hide unread output as soon as the agent starts another turn, or obscure an agent waiting for input behind a green PR.

| Question | Signal |
|---|---|
| Which tool is here? | CLI or kind glyph. Use the terminal glyph for a plain shell. |
| Does the agent need attention? | Execution badge at the glyph's lower right. Waiting takes precedence over working. |
| Is this an Operator? | Headset, independent of activity. |
| What is happening on GitHub? | Inline linked PR chip with its own status. |
| Has this viewer seen the latest output? | Separate right-aligned unread pip. Reading the Tab clears unread without changing execution or PR state. |
| Where will input go? | Distinguish the current focused row from a lit row visible in a sibling split. |

A solo Page uses its Tab's row. For a collapsed multi-Tab group, promote:
1. The highest-priority child agent glyph and lower-right execution badge with strict precedence **`waiting` > `failed` > `working`** (waiting before working; omitted when all children are idle or non-terminal).
2. A linked PR chip if any child owns a PR (preferring fail-ish open PRs, then open PRs, then merged/closed PRs).
3. The Tab count.
4. A right-aligned unread pip if any child Tab is unread.

On expansion, show individual signals on the children and stop repeating the rolled-up agent badge, PR chip, and unread pip on the parent row. Distinguish `current` (focused Tab on the active host's selected Page) from `lit` (visible in a sibling split Pane on the active host's selected Page). Clicking or focusing an unread Tab on the active host clears its unread pip without altering its execution badge or PR chip. These are display hints; the [scheduler](plan-to-plan/spec-plan-machine.md) checks actual attempt evidence.

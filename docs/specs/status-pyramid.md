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

A solo Page uses its Tab's row. For a collapsed group promote the highest-priority child agent glyph and badge, a PR chip, Tab count and unread indication. On expansion show individual signals on the children and stop repeating the rollup on the parent. These are display hints. The [scheduler](plan-to-plan/spec-plan-machine.md) checks actual attempt evidence.

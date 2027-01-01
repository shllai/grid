# Grid specifications

Start with [Grid architecture](architecture.md) for the ownership model and the boundary between the delivered client–server split and the Grid Pages target. These records explain why a design was chosen. Follow the linked Linear issues for implementation status and [memory](../memory/grid/index.md) for implementation history.

## Decisions by concept

| Question | Read |
|---|---|
| What belongs on the Mac and on a VM? Why Electron, a separate server and an independent terminal engine? | [Clients, installation and supervision](client-server.md) |
| How do I link a machine, add a known URL or work on a remote server? Who owns Tailscale and host settings? | [Connecting Grid hosts](hosts.md) |
| How does a client select a host and recover from an uncertain result? | [Host API](api.md) · [API v2 contract](grid-pages/api-v2.md) |
| How do I copy a self-hosted Tab link and open it in Grid.app? | [Public IDs](grid-pages/index.md#public-ids) · [Canonical address and browser handoff](grid-pages/index.md#one-canonical-address) |
| What does a Tab ID identify? Which moves and closes affect live work? | [Workspace, Page and Tab](grid-pages/index.md) |
| How do I drag a solo Tab? What changes when I add a second one? | [Shell and terminal layout](surface-layout.md) · [Sidebar status](status-pyramid.md) · [Compose](compose.md) |
| What follows me to another device? | [Shared layout and viewer preferences](ui-state.md) |
| Who owns execution, what unblocks a task and when can Grid write Done? | [Plan Machine, Operators and evidence](plan-to-plan/spec-plan-machine.md) |

**Interactive examples** · [Grid.app mock](grid-pages/mock.html) · [Grid Pages design study](grid-pages/design-study.html). Open locally in a browser. Both simulate their data. The written decisions take precedence over prototype details.

## Shared feature references

These earlier records retain design details still used by Grid. Their historical command examples and tmux names apply to the original integrations. Use the decisions above for Grid ownership, addresses, navigation and scheduling.

- [Agent state](agent-state.md) and [message delivery](agent-messaging.md)
- [MCP policy](mcp.md) and [OpenAI connector](openai-mcp.md)
- [Cron schedules](cron.md), [editor bridge](code-bridge.md) and [GUI streaming](gui.md)
- [Themes and palettes](themes.md)

The [pre-cleanup snapshot](https://github.com/shllai/grid/tree/8521ff3c3e6855d7a679c7b6b1c7d853377ff46b/docs/specs) preserves the original route tables, tmux layouts, planning drafts and historical mockups.

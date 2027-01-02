# Anonymous usage telemetry

Grid is one of the shll tools (`shll`, `grid`, `gmux`, `fab-kit`, `gig`, `wt`, `idea`, `tu`, `hop`). Each of them reports that it was used on a UTC day, to one collector, under one random install ID per machine that all the tools share. A command-line tool is counted with one small ping on a day it is used: the tool records the use in a local file, and `shll` or `gridd` sends the ping for it. Grid sends its own ping when a client first connects that day. Once the collector has answered for the day, it sends again only when a kind of client connects that it has not reported that day, and each ping carries the whole body. The numbers are public at [telemetry.shll.ai](https://telemetry.shll.ai).

The `gridd` daemon sends through the toolkit's shared [sender](https://github.com/shllai/shll-cli/tree/main/src/telemetry), the same code `shll` sends with. The request body and the collector's answers are fixed by the [telemetry contract](https://github.com/shllai/shll-cli/blob/main/src/telemetry/contract-v1.md).

## What Grid sends

A ping carries the tool name, the Grid version, the operating system and CPU type of the machine the daemon runs on, how Grid was installed, the machine's install ID, and the kinds of client that connected to the daemon that day.

```json
{
  "schema": 1,
  "tool": "grid",
  "install_id": "3f2b8c1e-9a4d-4c7b-8e21-5d6f7a8b9c0d",
  "version": "2.14.0",
  "os": "linux",
  "arch": "amd64",
  "channel": "shll",
  "clients": [
    { "surface": "shell", "os": "macos", "browser": "electron", "form": "desktop" },
    { "surface": "pwa", "os": "ios", "browser": "safari", "form": "mobile" }
  ]
}
```

A client kind is four coarse values:

| Value | Meaning |
|---|---|
| `surface` | `shell` for `Grid.app`, `browser` for a browser tab, `pwa` for an installed web app |
| `os` | The client's operating system: `macos`, `windows`, `linux`, `ios`, `android`, `chromeos` |
| `browser` | The browser family: `chrome`, `safari`, `firefox`, `edge`, `electron` |
| `form` | `desktop` or `mobile`. Tablets count as `mobile` |

Anything Grid does not recognise is sent as `other`. The daemon works these values out from the client's User-Agent and from the page saying whether it runs as an installed app. The User-Agent itself is never sent, stored or logged.

A ping holds no session, tab or host names, no paths, no repository or agent names, no commands and no terminal content. It holds no date or time either: the collector stamps the UTC day when the ping arrives.

`grid telemetry status` prints the body your daemon's ping carries, without `clients`: the command does not know which clients will connect. On a machine that has not sent yet, `install_id` is empty too, because the ID is created with the first ping.

## When it sends

- A UTC day counts when `Grid.app`, a browser, or an installed web app is connected to the daemon. A client that stays connected across UTC midnight counts on both days.
- The first ping of a day goes out about a minute after the first client connects. The wait lets clients that connect together travel in one ping.
- When a kind of client connects that has not been reported that day, the daemon sends again. Each ping carries every kind reported so far that day, up to 12.
- When the collector does not answer, the daemon tries again while a client stays connected, at most once every 15 minutes.
- When the collector answers that this version should stop, the daemon stops sending Grid's ping until Grid is upgraded.

A daemon restarted during the day does not send that day's ping again.

## What the daemon sends for the other tools

The command-line tools (`shll`, `gmux`, `fab-kit`, `gig`, `wt`, `idea`, `tu`, `hop`) make no request themselves. Each records its use in `~/.local/state/shll/telemetry/<tool>.json` and starts `shll telemetry flush` in the background, which sends the ping. On a machine that has Grid but no `shll`, or an `shll` too old to know `flush`, nothing would send those uses, so `gridd` sends them too.

- Once a minute the daemon looks for uses recorded that day and sends one ping for each tool that has one the collector has not answered. No client has to be connected.
- The ping is the tool's own: its name, the version and install channel the tool recorded, the machine's operating system and CPU type, and the machine's install ID. It carries no `clients`.
- A use recorded on an earlier UTC day is dropped, not sent, because the collector stamps the day when the ping arrives.
- When the collector does not answer for a tool, that tool's use waits 15 minutes before the next try.
- A stop the collector asks of one tool's version stops that tool's ping only.

The daemon reads the state directory its own environment names (`$XDG_STATE_HOME/shll/telemetry/` when `XDG_STATE_HOME` is set there). The daemon waits at most five seconds for one round of these pings; a tool it does not reach is tried in a later round. It sends nothing in a round while that directory holds a pipe, a device or a link, and starts no round while a read from an earlier one has still not returned. The daemon sends them whether or not Grid's own in-app notice has been shown: see [the notice](#the-notice-and-the-24-hour-rule) below.

## When it does not send

The daemon sends nothing at all, neither Grid's ping nor another tool's, when any of these is true:

- Grid's own switch is off.
- Telemetry is turned off for every shll tool on the machine.
- `DO_NOT_TRACK` is set to anything but `0`, or `CI` is set, in the daemon's environment.
- The binary is not an official release build. Only the binaries the Grid release workflow publishes send. A binary built from source never does, whatever version it carries: that covers `just dev`, `just build` and a bare `go build`.

Grid's own ping also waits until the in-app telemetry notice has been on screen for 24 hours (see below).

## The notice and the 24-hour rule

Grid shows a telemetry notice in the app. The daemon starts sending Grid's ping 24 hours after that notice first appears, so there is time to turn telemetry off before it is sent.

The other shll tools print the same notice once in a terminal. That printed notice does not start Grid's 24 hours: Grid's own notice has to have been shown. Once it has, the other tools treat the notice as shown too.

A command-line tool records a use only once a notice, printed or in the app, has been shown on the machine for 24 hours. The daemon checks that again before it sends a recorded use, and does not wait for Grid's own notice as well. So on a machine where a tool printed the notice more than 24 hours ago, the daemon can send that tool's pings before Grid's notice has been up for 24 hours.

## The install ID

The ID is random and belongs to the machine, not to Grid. It lives in `~/.config/shll/telemetry.json` and is created when the first shll tool on the machine has a ping to send. Every tool's ping from the machine carries the same ID, which lets the dashboard say how many tools an installation uses. It also means that a machine's activity is linked across the tools under that one random ID.

## Turn it off

There are two switches. `gridd` sends only when both allow it.

**For every shll tool on the machine:**

```sh
shll telemetry disable
```

or set `DO_NOT_TRACK=1` in the environment the tools and the daemon start from. `shll telemetry disable` also removes the install ID and the record of days sent. `shll telemetry enable` turns sending back on with a new ID.

**For Grid only:** open **Settings → General → Anonymous usage telemetry** and switch it off, use the command palette (`Cmd+K`), or run:

```sh
grid telemetry disable
```

A switch-off made in the app or with the command waits for what is being sent to finish, whether that is Grid's ping or the other tools' pings for that minute, and nothing is sent after it. If it cannot get its turn within a few seconds, it changes nothing and says so. To set it by hand instead, put `telemetry.enabled: false` in `~/.config/grid/config.yaml`. The daemon reads the file before Grid's ping and once before each minute's round of the other tools' pings, so a round already under way when the file is saved is finished first. Either way `gridd` then sends nothing: not its own ping, and not the uses the other tools record. It does not change the install ID, which the other tools still use, and it does not turn the other tools off. They keep recording their use, and `shll` still sends it where `shll` is installed.

## Check the state

```console
$ grid telemetry status
off — notice shown 2026-12-06T09:14:02Z; sending starts 2026-12-07T09:14:02Z
Closed gate: notice
This gate holds Grid's own ping only: the daemon can still send the uses the other shll tools record.
Switch (telemetry.enabled): on
Install ID (shared by the shll tools on this machine): 3f2b8c1e-9a4d-4c7b-8e21-5d6f7a8b9c0d
Last day sent: never
A ping would carry:
  {
    "schema": 1,
    "tool": "grid",
    "install_id": "3f2b8c1e-9a4d-4c7b-8e21-5d6f7a8b9c0d",
    "version": "2.14.0",
    "os": "linux",
    "arch": "amd64",
    "channel": "shll"
  }
  plus "clients": the kinds of client connected that day
```

The command describes Grid's own ping. The first line is `on` or `off` with the reason. When it is off, `Closed gate` names what is holding it:

| Gate | Meaning |
|---|---|
| `development_build` | This binary is not an official release build |
| `hexokit_switch` | Grid's own `telemetry.enabled` switch is off, or its settings file cannot be read |
| `do_not_track` | `DO_NOT_TRACK` is set |
| `ci` | `CI` is set |
| `shared_state` | `~/.config/shll/telemetry.json` cannot be used |
| `shared_opt_out` | Telemetry is turned off for every shll tool on the machine |
| `retired` | The collector asked this version to stop |
| `notice` | The in-app notice has not been shown, was shown less than 24 hours ago, or has not been recorded by the daemon yet |

Two gates hold back Grid's own ping only. While `notice` or `retired` is the closed gate, the daemon can still send what the other tools record, and the output says so in a line under `Closed gate`. Whether a tool has a use to send is that tool's matter: it records none until a notice has been shown on the machine for 24 hours. Any other closed gate stops both.

When more than one gate is closed, the command reports the first in that order. It reads `DO_NOT_TRACK` and `CI` from the shell it runs in, which can differ from the environment the daemon was started in.

`grid telemetry status --json` prints the same facts as JSON inside the standard envelope. A binary that is not an official release build does not read the day last sent. The command sends nothing and creates nothing. `shll telemetry status` shows the machine's state for every tool.

## What the collector keeps

The dashboard at [telemetry.shll.ai](https://telemetry.shll.ai) is the public statement of what the collector stores, what it publishes and for how long. In short:

- It stores the fields of the ping and the UTC day. It never stores IP addresses, User-Agents, request headers, hostnames, or any time finer than the day. Cloudflare, which runs the network, handles the IP address in transit, and the collector uses it in memory for rate limiting only.
- It publishes aggregate counts only, never install IDs. A group smaller than 5 installations is folded into "other" or left out.
- It deletes raw pings after 400 days. The published daily aggregates hold no install IDs and are kept.

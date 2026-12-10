---
name: verify-switch-sync
description: Model-check that Trayscale's preference switches on the self, peer, and Mullvad pages end up showing tailscaled's value after user toggles, failed or dropped LocalAPI calls, and changes from other clients, and that a status update never makes a switch handler call the LocalAPI, using a TLA+ model of GtkSwitch, cachedSwitch, the state-set handlers, and the IPN bus whose guards are read from the code. Use when a change touches cachedSwitch in internal/ui/widgets.go, a switch's state-set handler or its set calls in selfpage.go, peerpage.go, or mullvadpage.go, PeerPage.updateIPN's early return, Bus.Run's coalescing, or the GTK version, or when running /verify-switch-sync.
---

# Verify switch sync

The model in `model/SwitchSync.tla` checks one preference switch: `Advertise exit node`, `Allow LAN access`, `Accept routes`, or `Accept DNS` on the self page, `Use as exit node` on a peer page, or a node's switch on the Mullvad page. TLC, the TLA+ model checker, tries every order of user toggles, LocalAPI outcomes, notifies, bus coalescing, and status updates within the bounds.

`cachedSwitch.set` skips a status update when the switch already shows that value. A user toggle leaves the switch out of step with what it last showed, so the handlers clear its `synced` flag and `set` won't skip the next update. The model checks that this is enough.

## Run it

From the repo root:

```bash
.agents/skills/verify-switch-sync/scripts/check-switch-sync
```

It needs Java 11 or newer, `perl`, and `curl`. Without a system Java, `mise exec java@temurin-21 -- <command>` works. The first run downloads `tla2tools.jar` 1.7.4 to `~/.cache/trayscale/` and checks its sha256. Set `TLA2TOOLS_JAR` to use another copy. A run takes about 2 seconds. `--only <property>` checks one property.

Output and counterexamples go to `.agents/skills/verify-switch-sync/out/`.

## What it checks

| Property | Plain meaning | Harm when broken |
|---|---|---|
| `SwitchShowsPref` | Once no notify, published status, queued update, or toggle animation is left, the switch's handle and its checked look both match tailscaled's value. | The switch shows on while the preference is off, or the reverse, until some unrelated change redraws it. |
| `NoCallFromUpdate` | Applying a status to the switch never runs the handler's LocalAPI call. | A status update writes a preference back to tailscaled, or picks or drops an exit node, without the user touching anything. |

## Read the result

- `PASS` lists every property that held in every reachable state.
- `FAIL <property>` means a break. Open the `.out` file it names. Its `State N:` lines are the steps.
- `TOOL ERROR` means TLC did not finish. Read the `.out` file.

Read every result with the `/statechart` skill. It turns a violation into its shortest path in plain words. On a pass it draws how the switch moves between states.

## Real bug or modeling error

The script prints `code facts` first. Each is a model constant read from the code by regexes in `scripts/check-switch-sync`. Each regex must match on all three pages where it names one.

| Constant | TRUE when the code has | Property that fails without it |
|---|---|---|
| `HandlerIgnoresSameState` | each state-set handler starting with `if s == sw.GetState() { return false }` | `NoCallFromUpdate` |
| `HandlerClearsSynced` | each handler setting its `cachedSwitch`'s `synced = false` right after that guard | `SwitchShowsPref` |
| `FailureFlipsBack` | each handler calling `sw.SetActive(!s)` and returning true when the LocalAPI call fails | `SwitchShowsPref` |
| `SetSkipsOnlySynced` | `cachedSwitch.set` skipping only when `c.synced && c.val == v` | `SwitchShowsPref` |
| `SetStateFirst` | `set` calling `c.sw.SetState(v)` before `c.sw.SetActive(v)` | `NoCallFromUpdate` |
| `PeerSkipChecksSynced` | `PeerPage.updateIPN`'s early return requiring `page.exitSwitch.synced` | `SwitchShowsPref` |
| `UpdatesCallSet` | `SelfPage.UpdateIPN` calling `set` on its four switches, `PeerPage.updateIPN` calling `page.exitSwitch.set(exitNode)`, and `MullvadPage.Update` calling `row.sw.set(exitNode)` | `SwitchShowsPref` |

When a check fails:

1. A fact flipped, and the change meant to remove or move that guard. If the guard is gone, the failure is real. Report the counterexample. If it moved or was renamed, update its regex and rerun.
2. A fact flipped by accident, for example after a reformat. Fix the regex so it matches the same guard.
3. No fact changed, but a property fails. The change altered behavior the model describes as fixed. Find the action below, compare it with the code, and update the model. Never loosen a property to make it pass.

A new switch backed by `cachedSwitch`, or a new early return before a `set` call, has no fact. Add a regex for it before trusting a pass.

## Where the model comes from

Each main-thread callback is one step: a GTK input event with its whole state-set emission, including the handler's synchronous LocalAPI call, or one `IdleAdd`ed status update. Comments in the model give the file and line of each step. `ll:` lines are in tailscale.com's `ipn/ipnlocal/local.go` at `MODELED_TAILSCALE` in the script.

| Model action | Code |
|---|---|
| `UserClicks`, `AnimationEnds` | a click or keyboard activation starts GtkSwitch's toggle animation, and its end calls `gtk_switch_set_active(!active)` |
| `UserDrags` | a drag ends with `gtk_switch_set_active` on either side |
| inside both | the state-set handler: the same-state guard, `synced = false`, the LocalAPI call, and `SetActive(!s)` on an error. Returning true keeps GTK's class handler from setting `state` |
| `AppUpdates` | `SelfPage.UpdateIPN`, `PeerPage.updateIPN`, or `MullvadPage.Update` calling `cachedSwitch.set` |
| `OtherClientChanges` | the CLI, the admin console, or another switch changing the value |
| `DaemonNotifies` | a notify about something else, carrying the current prefs |
| `BusReads`, `BusPublishes` | `Bus.Run` overwriting its pending status with each notify and publishing the newest one |

The call has three outcomes. It can succeed, and tailscaled notifies only if the prefs changed. It can fail. Or it can be dropped: tailscaled keeps its value and notifies anyway. That happens when a page picks an exit node while Recommended still holds `auto:any`.

GtkSwitch's side, read from `gtk/gtkswitch.c` at GTK 4.0.0 and 4.18.6 and confirmed at run time on GTK 4.25:

- `set_active` ends the toggle animation, then emits `state-set` only if the handle moves.
- `state-set` runs the handler first. When it returns false, the class handler sets `state` to the new value.
- In GTK 4.0, `set_state` also calls `set_active` with the same value. Later versions don't. Because `set` calls `SetActive` right after, both give the same result.

`updated` is `PeerPage`'s `c.init`: a status has reached `set`. The model uses it only when `PeerSkipChecksSynced` is FALSE. `spurious` is a ghost variable. It records that a status update ran the handler's LocalAPI call.

## Bounds and assumptions

- At most 3 user gestures, 2 changes from other clients, 1 unrelated notify, 1 failed call, and 1 dropped call.
- The switch's preference is a single boolean. On the peer and Mullvad pages, it is whether this node is the exit node in use.
- After `SetActive(!s)` on a failure, the nested `state-set` matches `state` and goes to the class handler. The model shows that as the handle moving back.
- When `SetStateFirst` is FALSE, the model stops tracking what the second call does to the widget. `NoCallFromUpdate` has already failed by then.

## Not covered

- Two switches at once. Turning a peer or Mullvad switch on also turns `Advertise exit node` off, which only reaches the self page's switch through a later status.
- A click whose animation is cut short by a status update. GTK ends the animation, so that click does nothing, which the model allows but no property checks.
- `Bus.SetRunning` holding publishing during `tailscale up` and `down`. The model has no hold.
- Whether the rest of a page shows the right status. `/verify-sidebar` checks the sidebar, and `/verify-page-caches` the self and peer pages.

## Break tests

```bash
.agents/fv/run-breaks verify-switch-sync
```

Each line of `breaks.tsv` changes the real code in a scratch worktree and must make its property fail, which shows that the code facts catch the change:

| Break test | Mutation | Must fail |
|---|---|---|
| `set-active-first` | `cachedSwitch.set` calls `SetActive` before `SetState` | `NoCallFromUpdate` |
| `set-skips-unsynced` | `set` skips whenever the value is unchanged, synced or not | `SwitchShowsPref` |
| `self-handler-same-state` | the self page's handler drops its same-state guard | `NoCallFromUpdate` |

## Coverage

Sync commit: `def02eb`

Move the sync commit forward only after you confirm, at the new commit, that the model and the code facts still describe the code below. The script lists covered files changed since the sync commit. The repo squash merges, so after a PR that moved the sync commit merges, set it to the merge commit on `master`.

- `internal/ui/widgets.go`: `cachedSwitch`, `cachedSwitch.set`
- `internal/ui/selfpage.go`: `connectSwitch`, the `set` calls in `UpdateIPN`
- `internal/ui/peerpage.go`: the `Use as exit node` switch's handler, `updateIPN`
- `internal/ui/mullvadpage.go`: each node's switch handler, the `set` call in `Update`
- `internal/tsutil/bus.go`: `Bus.Run`, `Bus.publish`
- `internal/ui/app.go`: `Bus.New` IdleAdds `App.update`
- `go.mod`: the `tailscale.com` version

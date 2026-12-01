# Codebase cut proof

This file records the master behavior pin and the same checks after the cut. Artifact trees live under `.agents/skills/verify-trayscale/artifacts/` and are gitignored. They can contain peer names and addresses. This file does not.

## How to rerun the size

From the repo root:

```bash
scripts/codebase-size.sh master
scripts/codebase-size.sh
```

The first command counts blobs on `master`. The second counts the working tree of tracked paths. Primary is `primary_go_lines`, physical lines of tracked `*.go` files, including tests. The noise floor is 50 lines. `wc -l` does not vary between runs.

On `master` at `dca5c6c` the script reported `primary_go_lines 14416`. `git ls-files '*.go' | xargs wc -l` reported the same total. Side counts on that commit were `test_go_lines 4964`, `prod_go_lines 9452`, `ui_css_gschema_lines 703`, and `tracked_text_lines_ex_gosum 23925`.

## How the app was run

The host is Ubuntu 24.04. Its GTK is 4.14 and it has no libadwaita. The app needs libadwaita 1.9. Build, test, and UI runs used Go 1.27.4 inside an Ubuntu 26.04 root at `/opt/resolute` (libadwaita 1.9.1, GTK 4.22.4) with `DISPLAY=:1`. No user tailnet was available. Peers came from `.agents/skills/drive-trayscale/scripts/tsharness/run.sh` with `-suggest-exit-nodes -mullvad 2 -receiver`. `check-fake-tailnet` printed a `FAKE` line before any step that changes Tailscale state or sends a file.

`go test ./...` exited 0. `go build ./...` exited 0. Logs are in `.agents/skills/verify-trayscale/artifacts/before/logs/`.

## UI before, passed

Doctor reported `frame 'Trayscale'`, `bus_name_owned` true, and `gsettings_backend` `memory`.

| Check | Result | Tree |
| --- | --- | --- |
| Window title, sidebar sections, private profile | PASS | `artifacts/before/main-window/connected.tree.txt` |
| Show Offline Peers hides the offline section, then shows it again | PASS | `artifacts/before/main-window/offline-hidden.tree.txt`, `offline-shown.tree.txt` |
| Not Connected while the node is logged in and stopped | PASS | `artifacts/before/main-window/not-connected.tree.txt` |
| This machine page, addresses, four option switches, empty files and routes, network check never run | PASS | `artifacts/before/this-machine/page.tree.txt` |
| About dialog, name, developer, `(devel)`, and the four links | PASS | `artifacts/before/about/open.tree.txt` |
| Preferences General and Taildrop, Exit Node combo on Previous | PASS | `artifacts/before/preferences/open.tree.txt` |
| Peer search from the button, a match, an empty query, close, and the shortcut action | PASS | `artifacts/before/peer-search/` |
| Peer search while stopped still opens and leaves Not Connected | PASS | `artifacts/before/peer-search/offline.tree.txt` |
| Online peer, exit-node peer, offline peer, and subnet router pages | PASS | `artifacts/before/peer-page/` |
| Send one file and one directory to the harness receiver | PASS | `artifacts/before/peer-page/send-result.txt` |
| Exit node row with none in use, then with a node in use | PASS | `artifacts/before/exit-node/none.tree.txt`, `row-in-use.tree.txt` |
| Menu off then on restores the previous node and leaves automatic selection unset | PASS | `artifacts/before/exit-node/after-menu-on.prefs.txt` |
| Recommended selection, then menu off and on, sets automatic selection | PASS | `artifacts/before/exit-node/recommended-on.prefs.txt` |
| Exit node row opens that peer page with the switch checked | PASS after the operator alert is closed, on master and on the cut | `artifacts/before/exit-node/peer.tree.txt` |

Screenshot capture wrote `about/open.png.skipped.txt`. The session is XFCE, and the harness screenshot path asks GNOME Shell. The AT-SPI trees are the proof.

## UI before, not driven

These are INCONCLUSIVE. Code that only those paths reach stays.

- Logged-out Not Connected, including the Login Required group. The harness node was stopped while still logged in.
- Tray Switch account. `find` failed on a normal isolated launch and again after `launch --tray` with the status notifier host running. The feature file calls this verified-unreachable from the window tree.
- Mullvad page opened from the exit node row.
- Exit node row after the chosen node leaves the netmap.
- Previous after Recommended, as its own preference change back to Previous followed by another toggle.

## Size after

On the branch tip, `scripts/codebase-size.sh` reports `primary_go_lines 14199`. That includes every tracked Go file. The size script and `.audit/codebase-cut.tsv` are not Go, so the primary count with them excluded is the same 14199. Master was 14416. The cut is 217 lines.

`test_go_lines` went from 4964 to 4889. `prod_go_lines` went from 9452 to 9310. `ui_css_gschema_lines` stayed 703.

Half of 14416 is 7208. The cut stops at 14199. `golang.org/x/tools/cmd/deadcode` on the program, before the deletions, listed nine unreachable functions. Deleted: `autosave.Path`, `gobj.Item`, `listmodels.StringsForward`, and `locale.GetN`. Kept, because tests use them to observe a result the app still produces: `gobj.Lookup`, `Class.live`, `gutil.FreeCallbackSlots`, `locale.dGettext`, and `locale.Language`. A second deadcode run that includes tests found only `Item`, which was deleted. A duplication pass measured tracked Go before any further edit. `scripts/duplication-scan` prints those top clones. The largest exact copies are the GTK test init (20 lines, two packages), the leak-test slot loops (10 lines), two sidebar expectations (10 lines), and the exit-node id write (8 lines). Near duplicates are `pinAutoExitNode` with `keepPreviousExitNode` (14 shared lines), `TestDisconnectClearsEngine` with `TestOfflineIgnoresEngine` (11 shared lines), and the two stream `Close` methods. No copy is long enough that a new helper with two callers drops more than 50 lines. Merging the exit-node functions would change an unresolved automatic node. Merging the stream closes would change a second `Close`. Merging the sidebar expectations would show or hide offline peers. The three removed benchmarks are not the only checks of those results. `TestListSet` covers list updates, `TestMullvadPageLeaks` and `TestCallbackSlotsScale` cover Mullvad pages, and the UI tests drive connected handlers. `go fix -diff ./...` is empty.

## Build and tests after

`go test ./...` exited 0. `go build ./...` exited 0. Logs are in `.agents/skills/verify-trayscale/artifacts/after/logs/`.

The exit node selection model check passes after its code-fact regexes follow `connectUseAsExitNode`. The known finding `PreviousIsLastUsed` with `OffWhileWaiting` is still present. The check warns that the model describes tailscale.com v1.104.4 while `go.mod` requires v1.106.0. This cut does not edit `go.mod`.

## UI after

The same entry points were driven on the cut build. Marker checks against the before trees found no missing end state and no unexpected label. Doctor again reported `frame 'Trayscale'`, `bus_name_owned` true, and `gsettings_backend` `memory`.

| Check | Result | Tree |
| --- | --- | --- |
| Window title, sidebar sections, private profile, this machine page | PASS | `artifacts/after/main-window/connected.tree.txt` |
| Show Offline Peers hide, then show | PASS | `artifacts/after/main-window/offline-hidden.tree.txt`, `offline-shown.tree.txt` |
| Not Connected while logged in and stopped, including search | PASS | `artifacts/after/main-window/not-connected.tree.txt`, `artifacts/after/peer-search/offline.tree.txt` |
| About, Preferences, peer search, four peer pages | PASS | `artifacts/after/about/`, `preferences/`, `peer-search/`, `peer-page/` |
| File and directory send | PASS | `artifacts/after/peer-page/send-result.txt` |
| Previous menu toggle and Recommended automatic selection | PASS | `artifacts/after/exit-node/after-menu-on.prefs.txt`, `recommended-on.prefs.txt` |
| Exit node row shows the node in use and an image | PASS | `artifacts/after/exit-node/row-in-use.tree.txt` |
| Pointer click on that row opens the peer page | PASS after the operator alert is closed | same click on master and on the cut |
| Tray Switch account, with and without `--tray` | unreachable, same as before | `artifacts/after/tray-account/` |

The row click was run again on master (`dca5c6c`) and on the cut. With the alert `User is not Tailscale Operator` up, the click leaves the this-machine page in place on both. After that alert's Close button, the same click opens the peer page on both, with the use-as-exit-node switch checked. The first miss was that alert covering the row. `internal/ui/selfpage.go` is unchanged.

The feature list was driven again on this head. Trees are under `artifacts/dup-head/`. Markers matched, including the exit-node row opening the peer page after the operator alert was closed, file and directory send, Not Connected, and the tray find failing with and without `--tray`. Previous menu toggle left automatic selection unset. Recommended set it to `any`.

The five inconclusive checks from the master pin were not driven on the cut either.

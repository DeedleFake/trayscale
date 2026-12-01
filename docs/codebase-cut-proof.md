# Codebase cut proof

This file records the master behavior pin and, after the cut, the same checks on the branch. Artifact trees live under `.agents/skills/verify-trayscale/artifacts/` and are gitignored. They can contain peer names and addresses. This file does not.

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
| Exit node row opens that peer page with the switch checked | PASS | `artifacts/before/exit-node/peer.tree.txt` |

Screenshot capture wrote `about/open.png.skipped.txt`. The session is XFCE, and the harness screenshot path asks GNOME Shell. The AT-SPI trees are the proof.

## UI before, not driven

These are INCONCLUSIVE. Code that only those paths reach stays.

- Logged-out Not Connected, including the Login Required group. The harness node was stopped while still logged in.
- Tray Switch account. `find` failed on a normal isolated launch and again after `launch --tray` with the status notifier host running. The feature file calls this verified-unreachable from the window tree.
- Mullvad page opened from the exit node row.
- Exit node row after the chosen node leaves the netmap.
- Previous after Recommended, as its own preference change back to Previous followed by another toggle.

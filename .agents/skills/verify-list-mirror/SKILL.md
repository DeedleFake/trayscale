---
name: verify-list-mirror
description: Check gobj.List, the sorted diffing mirror that keeps a Go slice of entries beside its GListStore, by running the generated TestListMirror over many random sequences of Set calls on a list bound to a GtkListBox. Use when a change touches List, NewList, Set, Len, All, Unref, BindListBox, or the items registry in internal/gobj/list.go, or when running /verify-list-mirror.
---

# Verify the list mirror

`gobj.List` keeps `entries`, sorted and deduplicated by the list's compare function, beside a `GListStore` of `TrayscaleListItem` objects. `Set` merges the new values into both: it splices out keys that left, updates a changed value in place with `ItemsChanged`, inserts new keys, and trims the tail. The global `items` registry maps each item to its Go value until the item is finalized. If the mirror drifts from the store, lists show stale, missing, or doubled rows, or rows rebuild on every update.

`TestListMirror` in `internal/gobj/list_mirror_test.go` runs random sequences of 30 `Set` calls with duplicate keys, changed values, and empty lists, and compares the mirror, the store, and the bound list box after every call. It is a generated random test, not an exhaustive search: more sequences give more confidence. `go test ./...` runs it with few sequences. This skill runs many more.

## Run it

From the repo root:

```bash
.agents/skills/verify-list-mirror/scripts/check-list-mirror [RUNS]
```

`RUNS` is the number of sequences, 500 by default, and takes about 5 seconds. The script sets `TRAYSCALE_MIRROR_RUNS`, which the test reads. It needs Go, GTK 4, and a display. Without `DISPLAY` or `WAYLAND_DISPLAY`, it runs the test under `xvfb-run`. Output goes to `out/test.out`.

## What it checks

| Check | Harm when broken |
|---|---|
| `All` and `Len` give the values sorted and deduplicated by the compare function, and the store holds the same items in the same order. | Lists show stale, missing, or doubled rows. |
| Each entry points at the store's item at its index. | Later diffs update or remove the wrong item. |
| A key that stays keeps its store item, and the list box rebuilds rows only for added keys and changed values. | Rows lose focus and scroll position on every update, or show old values. |
| Each row shows its entry's value, and the list box has no extra rows. | The window shows a value the list no longer has. |
| No item outlives its entry, and none outlive `Unref`. | Memory leaks. |

## Read the result

- `PASS  TestListMirror` means every check held after every `Set` call in every sequence.
- `FAIL  TestListMirror: …` names the seed, the `Set` calls so far, and the first check that broke. Sequences are numbered from seed 0, so seed N fails first in any run with more than N sequences.
- `TOOL ERROR` means the test skipped, so GTK did not start, or did not build. Read `out/test.out`.
- `covered code changed since sync commit` lists the files below that changed. Recheck that the test still reaches them, then move the sync commit.

## Break tests

```bash
.agents/fv/run-breaks verify-list-mirror
```

Each line of `breaks.tsv` changes the real code in a scratch worktree and must make the test fail:

| Break test | Mutation | Must fail |
|---|---|---|
| `no-items-changed` | `Set` updates a changed value without `ItemsChanged` | `TestListMirror` |
| `no-trailing-splice` | `Set` trims `entries` but not the store | `TestListMirror` |
| `replace-changed-item` | `Set` inserts a new item for a changed value instead of updating the old one | `TestListMirror` |
| `unref-keeps-store` | `Unref` doesn't drop the store | `TestListMirror` |

## Not covered

- Lists bound with anything but `BindListBox`.
- Concurrent use. `List` is used only on the GTK main thread.

## Findings

None.

## Keep it in step

Sync commit: `9519976`

Move the sync commit only after you confirm, at the new commit, that the test still reaches the code below. The script lists covered files changed since the sync commit. The repo squash merges, so after a PR that moved the sync commit merges, set it to the merge commit on `master`.

- `internal/gobj/list.go`: `items`, `List`, `NewList`, `Set`, `Len`, `All`, `Unref`, `BindListBox`
- `internal/gobj/list_mirror_test.go`: `TestListMirror`

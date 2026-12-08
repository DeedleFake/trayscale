---
name: update-deps
description: Update Trayscale Go module dependencies. Use when bumping go.mod, running go get -u, or updating indirect deps such as gvisor.dev/gvisor.
---

# Update dependencies

Run `scripts/update-deps` from the repo root. Do not run `go get -u` by itself.

That script updates the root module and `.agents/skills/drive-trayscale/scripts/tsharness` with `go get -u ./...` and `go get -u tool`, then pins `gvisor.dev/gvisor` in both modules to the newest commit on gvisor's `go` branch that builds both modules (`go build ./...`).

gvisor's default branch, `master`, targets a fork of Go and does not compile with the normal Go toolchain; `go get -u` follows `master` and the build fails with duplicate packages in `pkg/tcpip/stack` and `pkg/refs`. So gvisor always comes from the `go` branch, never from `master` or a bare `go get -u`. The `go` branch merges commits from `master`, so the script walks only its first-parent history. The tip of the `go` branch can also break the build when tailscale.com's `wgengine/netstack` uses gvisor APIs that the tip removed. The script tries the tip first, then walks back one first-parent commit at a time.

Do not skip the gvisor step. Do not pin gvisor older than the version other dependencies require; the script stops at that floor. If no commit on the `go` branch at or above the floor builds both modules, the script fails. Stop and report it.

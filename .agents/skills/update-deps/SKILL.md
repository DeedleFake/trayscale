---
name: update-deps
description: Update Trayscale Go module dependencies. Use when bumping go.mod, running go get -u, or updating indirect deps such as gvisor.dev/gvisor.
---

# Update dependencies

Run `scripts/update-deps` from the repo root. Do not run `go get -u` by itself.

That script updates the root module and `.agents/skills/drive-trayscale/scripts/tsharness` with `go get -u ./...` (and `go get -u tool` where tools are declared), pins `gvisor.dev/gvisor` in both modules to the newest version required by other dependencies (tailscale.com's own `go`-branch pin), runs `go mod tidy`, and verifies `go build ./...` in both modules.

gvisor's default branch (`master`) targets a fork of Go and does not compile with the normal Go toolchain (`go get -u` follows `master` and breaks the build with duplicate packages in `pkg/tcpip/stack` and `pkg/refs`). The tip of gvisor's `go` branch can also remove tcpip APIs ahead of `tailscale.com`'s `wgengine/netstack`. Since this repository only depends on gvisor indirectly through `tailscale.com`, keep it pinned to the version required by dependencies rather than tracking `master` or moving ahead of `tailscale.com`.

If a change still breaks the build after the script runs, stop and report it.

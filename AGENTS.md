# Agent instructions

## Rules

| Rule | Enforced by |
|------|-------------|
| Update Go dependencies only with `scripts/update-deps`, in both the root module and `.agents/skills/drive-trayscale/scripts/tsharness`. Do not run `go get -u` or `go get gvisor.dev/gvisor@...` by hand. | `scripts/update-deps` keeps `gvisor.dev/gvisor` at the `go`-branch version required by dependencies (`tailscale.com`) and verifies both modules build. `go build ./...` fails if gvisor comes from `master` (duplicate packages in `pkg/tcpip/stack` and `pkg/refs`) or moves ahead of `tailscale.com`. |
| Import `encoding/json/v2`, not `encoding/json`. | `depguard` in `.golangci.yml` fails the import with "use encoding/json/v2". |

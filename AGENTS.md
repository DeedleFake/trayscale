# Agent instructions

## Rules

| Rule | Enforced by |
|------|-------------|
| Update Go dependencies only with `scripts/update-deps`, in both the root module and `.agents/skills/drive-trayscale/scripts/tsharness`. Do not run `go get -u` or `go get gvisor.dev/gvisor@...` by hand. | `scripts/update-deps` pins `gvisor.dev/gvisor` to the newest `go`-branch commit that builds both modules. `go build ./...` fails if gvisor comes from `master` (duplicate packages in `pkg/tcpip/stack` and `pkg/refs`). |
| Import `encoding/json/v2`, not `encoding/json`. | `depguard` in `.golangci.yml` fails the import with "use encoding/json/v2". |

---
name: verify-socket
description: Model-check Trayscale's Flatpak stale-socket recovery in internal/socket — dirCache/dirHandle reference-counted directory FD ownership, Dialer.refresh singleflight serialization, generation reuse, failure cooldown, and sandbox gating, plus Flatpak portal Spawn/recvDirFD handle lifetimes and selective LATEST_VERSION retry — using a TLA+ model whose guard constants are read from the code. Use when a change touches internal/socket/socket_linux.go, internal/socket/portal_linux.go, internal/socket/socket_other.go, internal/tsutil/dial_linux.go, or cmd/trayscale/trayscale.go, or when running /verify-socket.
---

# Verify socket

The model in `model/Socket.tla` checks the three state machines in `internal/socket`:

- `cache`: `dirCache` and `dirHandle` reference-counted directory FD ownership across concurrent `DialContext` calls, `replace()`, `Close()`, and host directory deletion.
- `refresh`: `Dialer.refresh` singleflight serialization, generation-based reuse of a newer FD, failure cooldown throttling, clearing failure state on success, and skipping portal spawns outside Flatpak.
- `portal`: `spawnFlatpakSocketDirFDWithBus` / `spawnFlatpakSocketDirFDOnce` / `callPortalSpawn` / `recvDirFD` handle lifetimes (`dbus.Conn`, `parentFile`, `uconn`, `childFD`, and `SCM_RIGHTS` FDs) and bounded selective retry with `FLATPAK_SPAWN_FLAGS_LATEST_VERSION`.

## Run it

From the repo root:

```bash
.agents/skills/verify-socket/scripts/check-socket
```

It needs Java 11 or newer, `perl`, and `curl`. The first run downloads `tla2tools.jar` 1.7.4 to `~/.cache/trayscale/` and checks its sha256. Set `TLA2TOOLS_JAR` to use another copy. A full run takes a few seconds. Use `--only <property>` to check one property alone.

Output and counterexamples go to `.agents/skills/verify-socket/out/`.

## What it checks

| Part | Property | Plain meaning | Harm when broken |
|---|---|---|---|
| `cache` | `NoFDUseAfterClose` | No dial reads or closes a directory FD whose refcount already reached zero. | Failed dials on recycled FDs or connecting through an unrelated descriptor. |
| `cache` | `NoDoubleClose` | Each allocated directory FD is closed at most once. | Closing a recycled FD belonging to another file or socket in the process. |
| `cache` | `NoFDLeak` | After `Close()` and all in-flight dials finish, every allocated directory FD is closed. | Leaked directory FDs across `tailscaled` restarts. |
| `refresh` | `SingleflightDedup` | At most one Flatpak portal `Spawn` runs at a time. | Concurrent callers stampede `flatpak-portal` when `tailscaled` restarts. |
| `refresh` | `NoRedundantRefresh` | A caller waiting behind a successful refresh reuses the newer cached FD instead of spawning again. | Extra sandbox spawns on every concurrent reconnect. |
| `refresh` | `CooldownThrottlesBurst` | After a failed refresh, callers do not spawn again until the cooldown passes. | Repeated `flatpak-portal` spam while `tailscaled` is down. |
| `refresh` | `NeverSpawnsUnsandboxed` | Outside a Flatpak sandbox, `DialContext` never calls the Flatpak portal. | Pointless D-Bus calls on non-Flatpak installs. |
| `refresh` | `FailStateClearedOnSuccess` | A successful refresh clears `lastFail` so future failures start a fresh cooldown window. | Stale failure timestamp suppresses or skews later recovery. |
| `portal` | `NoPortalFDLeak` | Every `spawnFlatpakSocketDirFDOnce` path closes `dbus.Conn`, `parentFile`, `uconn`, `childFD`, and rejected `SCM_RIGHTS` FDs. | Leaked sockets or D-Bus connections on errors or cancelled calls. |
| `portal` | `ChildFDClosedBeforeRecv` | The parent's copy of `childFD` is closed before `recvDirFD` reads from the socketpair. | `recvDirFD` hangs until timeout instead of seeing `EOF` when the helper exits without replying. |
| `portal` | `DBusOpenDuringRecv` | The private D-Bus connection stays open while `recvDirFD` waits for the helper. | `FLATPAK_SPAWN_FLAGS_WATCH_BUS` kills the helper before it can send the FD. |
| `portal` | `RetryBoundedAndSelective` | Portal spawn retries at most once with `LATEST_VERSION`, and only on `errHelperNoReply` or `dbus.Error`. | Retry loops or masked unrelated errors. |

## Read the result

- `PASS` lists every property that held in every reachable state.
- `FAIL <property>` means a new break; open the `.out` file to inspect the shortest counterexample trace.
- `KNOWN FINDING still present` is expected for `NoFDLeak` below, paired with a passing control check (`CloseBlocksReplace=TRUE`).
- `FIXED? <property>` means the finding now passes; confirm with a test, then remove it from `KNOWN_FINDINGS` and Findings below.
- `TOOL ERROR` means TLC did not finish; read the `.out` file for the syntax or type error.

Read every result with the `/statechart` skill to turn a violation into its shortest path in plain words or inspect the reachable state graph.

## Real bug or modeling error

The script prints `code facts` first, extracted by regexes in `scripts/check-socket`:

| Constant | TRUE when the code has | Property that fails without it |
|---|---|---|
| `CacheHoldsMuOnAcquire` | `dirCache.acquire` and `acquireIfNewer` hold `c.mu` while reading `c.dir` and incrementing `refs` | `NoFDUseAfterClose` |
| `ReplaceTakesCallerRef` | `dirCache.replace` creates `newDirHandle` (ref 1) and calls `h.refs.Add(1)` for the caller lease | `NoFDUseAfterClose` |
| `ReplaceReleasesOld` | `dirCache.replace` calls `old.release()` when `old != nil` | `NoFDLeak` |
| `CloseReleasesCached` | `dirCache.close` calls `old.release()` when `old != nil` | `NoFDLeak` |
| `CloseBlocksReplace` | `dirCache.close` marks `c.closed = true` and `dirCache.replace` returns a caller-only handle without storing in `c.dir` once `c.closed` (FALSE on `bb28653`) | `NoFDLeak` |
| `DialReleasesHandles` | `DialContext` releases acquired handles and defers `newH.release()` | `NoFDLeak` |
| `RefreshSerialized` | `Dialer.refresh` holds `d.refreshMu` | `SingleflightDedup` |
| `RefreshReusesNewer` | `Dialer.refresh` returns `d.cache.acquireIfNewer(dir, staleGen)` when non-nil | `NoRedundantRefresh` |
| `RefreshChecksCooldown` | `Dialer.refresh` returns `d.lastFailErr` while inside `d.refreshCooldown()` | `CooldownThrottlesBurst` |
| `RefreshClearsFailOnSuccess` | `Dialer.refresh` clears `d.lastFail` and `d.lastFailErr` on success | `FailStateClearedOnSuccess` |
| `UnsandboxedSkipsRefresh` | `DialContext` returns `d.dialUnix(ctx, path)` when `!sandboxed` | `NeverSpawnsUnsandboxed` |
| `PortalClosesParentFile` | `spawnFlatpakSocketDirFDOnce` closes `parentFile` immediately after `net.FileConn` | `NoPortalFDLeak` |
| `PortalClosesChildOnWrapErr` | `spawnFlatpakSocketDirFDOnce` closes `pair[1]` if `net.FileConn` or type assertion fails | `NoPortalFDLeak` |
| `PortalClosesChildBeforeRecv` | `callPortalSpawn` defers `unix.Close(childFD)` and runs before `recvDirFD` | `ChildFDClosedBeforeRecv`, `NoPortalFDLeak` |
| `PortalKeepsBusOpenForRecv` | `spawnFlatpakSocketDirFDOnce` defers `conn.Close()` across `recvDirFD(uconn)` | `DBusOpenDuringRecv` |
| `RecvClosesAllOnError` | `recvDirFD` calls `closeAll()` on every error branch | `NoPortalFDLeak` |
| `RetrySelectiveLatest` | `shouldRetryLatestFlatpakCommit` gates the single `flatpakSpawnLatestVersion` retry | `RetryBoundedAndSelective` |

## Where the model comes from

| Part / Actions | Code |
|---|---|
| `cache`: `CacheAcquire`, `CacheAcquireRaced`, `CacheDialAndRelease`, `CacheReplace`, `CacheClose`, `DeleteDir` | `dirHandle`, `dirCache`, `Dialer.DialContext`, `Dialer.Close` (`internal/socket/socket_linux.go`) |
| `refresh`: `RefSeeStale`, `RefEnter`, `RefCheckAndFetch`, `RefFetchDone`, `RefAdvanceClock`, `RefHostReturns`, `RefResetCaller` | `Dialer.DialContext`, `Dialer.refresh` (`internal/socket/socket_linux.go`) |
| `portal`: `PortalConnectBus`, `PortalMakePair`, `PortalWrapPair`, `PortalCallSpawn`, `PortalRecv`, `PortalRetry` | `spawnFlatpakSocketDirFDWithBus`, `spawnFlatpakSocketDirFDOnce`, `callPortalSpawn`, `recvDirFD` (`internal/socket/portal_linux.go`) |

## Bounds and assumptions

- `cache`: 2 concurrent dial callers, up to 2 allocated directory FDs, 1 `Close()` call, and arbitrary directory deletions.
- `refresh`: 2 concurrent callers, discrete clock `0..2` with cooldown `1`, 1 caller reset (`resets < 1`), and 1 host transition from unavailable to live.
- `portal`: 1 `spawnFlatpakSocketDirFDWithBus` invocation with up to 2 attempts (`attempt <= 2`).
- Kernel contracts assumed: `SCM_RIGHTS` transfers an independent FD reference, `fstat(fd).Nlink == 0` identifies an unlinked directory, and `org.freedesktop.portal.Flatpak.Spawn` terminates the spawned helper when `WATCH_BUS` is set and the caller's D-Bus connection closes.
- What is not modeled: `sendSocketDirFD` inside the helper subprocess, `os.Executable()` symlink resolution, `context.AfterFunc` read-deadline timing, and real `flatpak-portal` / `bwrap` mount namespace behavior (covered by unit/wire tests in `internal/socket/socket_linux_test.go` and live Flatpak testing).

## Findings

### `NoFDLeak` (`cache`, introduced in `175a391` / `bb28653`)

`dirCache.replace` unconditionally caches a newly fetched directory FD into `c.dir` even when `Dialer.Close()` (`dirCache.close()`) already ran while `fetchDir` was in flight:

1. `DialContext` calls `dirCache.acquire`, sees `c.dir == nil`, and enters `refresh` (`fetchDir`).
2. `Dialer.Close()` calls `dirCache.close()`, clearing `c.dir` and incrementing `c.gen`.
3. `fetchDir` returns a live directory FD and `dirCache.replace` stores it back into `c.dir` with `refs = 2` (cache + caller).
4. `DialContext` releases its caller ref; the cache's ref stays at `1` in `c.dir` with `fdClosed = 0` after `Close()` already returned.

**Harm:** A `Dialer` closed concurrently with an in-flight refresh (or dialed after `Close()`) leaks the directory FD until another `Close()` or `replace()` runs. (In production Trayscale uses one process-lifetime `Dialer` in `internal/tsutil/dial_linux.go`, so this only affects callers that call `Dialer.Close()`.)

**Control:** `NoFDLeak` passes with `CloseBlocksReplace=TRUE`.

## Coverage

Sync commit: `bb28653`

Move the sync commit forward only after you confirm, at the new commit, that the model and the code facts still describe the code below.

- `internal/socket/socket_linux.go`: `dirHandle`, `dirCache`, `Dialer.DialContext`, `Dialer.Close`, `Dialer.refresh`, `dirOrphaned`, `dirDeleted`, `fdDeleted`
- `internal/socket/portal_linux.go`: `shouldRetryLatestFlatpakCommit`, `spawnFlatpakSocketDirFDWithBus`, `spawnFlatpakSocketDirFDOnce`, `callPortalSpawn`, `recvDirFD`, `MaybeRunHelper`, `sendSocketDirFD`
- `internal/socket/socket_other.go`: `Dialer`, `MaybeRunHelper`
- `internal/tsutil/dial_linux.go`: `init`
- `cmd/trayscale/trayscale.go`: `main` (`socket.MaybeRunHelper`)

------------------------------ MODULE Socket ------------------------------
\* State machines in internal/socket:
\*   - Part = "cache": dirCache + dirHandle refcounted FD lifecycle across
\*     concurrent DialContext calls, replace(), Close(), and directory deletion
\*     (socket_linux.go:26-230).
\*   - Part = "refresh": Dialer.refresh singleflight serialization, generation
\*     reuse, failure cooldown, fail-state clearing, and sandbox gating
\*     (socket_linux.go:164-230).
\*   - Part = "portal": spawnFlatpakSocketDirFDWithBus / Once / callPortalSpawn /
\*     recvDirFD handle lifetimes and selective LATEST_VERSION retry
\*     (portal_linux.go:54-199).
EXTENDS Naturals

CONSTANTS
  Part,
  \* Code facts read from internal/socket/socket_linux.go:
  CacheHoldsMuOnAcquire,
  ReplaceTakesCallerRef,
  ReplaceReleasesOld,
  CloseReleasesCached,
  CloseBlocksReplace,
  DialReleasesHandles,
  RefreshSerialized,
  RefreshReusesNewer,
  RefreshChecksCooldown,
  RefreshClearsFailOnSuccess,
  UnsandboxedSkipsRefresh,
  \* Code facts read from internal/socket/portal_linux.go:
  PortalClosesParentFile,
  PortalClosesChildOnWrapErr,
  PortalClosesChildBeforeRecv,
  PortalKeepsBusOpenForRecv,
  RecvClosesAllOnError,
  RetrySelectiveLatest

Workers == {1, 2}
FDs     == {1, 2}

VARIABLES
  \* -------- Part = "cache" --------
  nextFD, fdLive, fdRefs, fdClosed,
  cacheFD, cacheGen, cacheClosed,
  wPc, wFD, wGen,
  useAfterClose,

  \* -------- Part = "refresh" --------
  sandboxed, clock, hostLive,
  lockOwner, rCacheGen, cachedLive,
  lastFailValid, lastFailAt,
  fetchCount, fetchesInFlight, fetchesUnsandboxed,
  cooldownViolated, redundantFetch,
  rPc, rGen, resets,

  \* -------- Part = "portal" --------
  busOpen, parentFileOpen, uconnOpen, childFDOpen, recvFDsOpen,
  attempt, retried, retryErrKind, usedLatest,
  pPc,
  childOpenAtRecv, busClosedAtRecv, badRetry

vars == <<
  nextFD, fdLive, fdRefs, fdClosed, cacheFD, cacheGen, cacheClosed,
  wPc, wFD, wGen, useAfterClose,
  sandboxed, clock, hostLive, lockOwner, rCacheGen, cachedLive,
  lastFailValid, lastFailAt, fetchCount, fetchesInFlight, fetchesUnsandboxed,
  cooldownViolated, redundantFetch, rPc, rGen, resets,
  busOpen, parentFileOpen, uconnOpen, childFDOpen, recvFDsOpen,
  attempt, retried, retryErrKind, usedLatest, pPc,
  childOpenAtRecv, busClosedAtRecv, badRetry
>>

Init ==
  /\ nextFD = 1
  /\ fdLive = [f \in FDs |-> "unused"]
  /\ fdRefs = [f \in FDs |-> 0]
  /\ fdClosed = [f \in FDs |-> 0]
  /\ cacheFD = 0
  /\ cacheGen = 0
  /\ cacheClosed = FALSE
  /\ wPc = [w \in Workers |-> "idle"]
  /\ wFD = [w \in Workers |-> 0]
  /\ wGen = [w \in Workers |-> 0]
  /\ useAfterClose = FALSE
  /\ sandboxed \in (IF Part = "refresh" THEN BOOLEAN ELSE {TRUE})
  /\ clock = 0
  /\ hostLive \in (IF Part = "refresh" THEN BOOLEAN ELSE {TRUE})
  /\ lockOwner = 0
  /\ rCacheGen = 0
  /\ cachedLive = FALSE
  /\ lastFailValid = FALSE
  /\ lastFailAt = 0
  /\ fetchCount = 0
  /\ fetchesInFlight = 0
  /\ fetchesUnsandboxed = 0
  /\ cooldownViolated = FALSE
  /\ redundantFetch = FALSE
  /\ rPc = [w \in Workers |-> "idle"]
  /\ rGen = [w \in Workers |-> 0]
  /\ resets = 0
  /\ busOpen = FALSE
  /\ parentFileOpen = FALSE
  /\ uconnOpen = FALSE
  /\ childFDOpen = FALSE
  /\ recvFDsOpen = FALSE
  /\ attempt = 0
  /\ retried = FALSE
  /\ retryErrKind = "none"
  /\ usedLatest = FALSE
  /\ pPc = "start"
  /\ childOpenAtRecv = FALSE
  /\ busClosedAtRecv = FALSE
  /\ badRetry = FALSE

\* ==================== Part = "cache" ====================

UnchangedRefreshPortal ==
  UNCHANGED <<
    sandboxed, clock, hostLive, lockOwner, rCacheGen, cachedLive,
    lastFailValid, lastFailAt, fetchCount, fetchesInFlight, fetchesUnsandboxed,
    cooldownViolated, redundantFetch, rPc, rGen, resets,
    busOpen, parentFileOpen, uconnOpen, childFDOpen, recvFDsOpen,
    attempt, retried, retryErrKind, usedLatest, pPc,
    childOpenAtRecv, busClosedAtRecv, badRetry
  >>

ReleaseFD(f, refs, closed) ==
  IF f = 0 THEN [refs |-> refs, closed |-> closed]
  ELSE IF refs[f] = 1
       THEN [refs |-> [refs EXCEPT ![f] = 0],
             closed |-> [closed EXCEPT ![f] = @ + 1]]
       ELSE [refs |-> [refs EXCEPT ![f] = @ - 1],
             closed |-> closed]

CacheAcquire(w) ==
  /\ Part = "cache"
  /\ wPc[w] = "idle"
  /\ IF cacheFD = 0
     THEN /\ wPc' = [wPc EXCEPT ![w] = "replacing"]
          /\ wGen' = [wGen EXCEPT ![w] = cacheGen]
          /\ UNCHANGED <<fdRefs, fdClosed, wFD, useAfterClose>>
     ELSE /\ IF CacheHoldsMuOnAcquire
             THEN /\ fdRefs' = [fdRefs EXCEPT ![cacheFD] = @ + 1]
                  /\ wFD' = [wFD EXCEPT ![w] = cacheFD]
                  /\ wGen' = [wGen EXCEPT ![w] = cacheGen]
                  /\ wPc' = [wPc EXCEPT ![w] = "holding"]
                  /\ UNCHANGED <<fdClosed, useAfterClose>>
             ELSE /\ wFD' = [wFD EXCEPT ![w] = cacheFD]
                  /\ wGen' = [wGen EXCEPT ![w] = cacheGen]
                  /\ wPc' = [wPc EXCEPT ![w] = "holding"]
                  /\ useAfterClose' = (useAfterClose \/ fdClosed[cacheFD] > 0)
                  /\ fdRefs' = [fdRefs EXCEPT ![cacheFD] = @ + 1]
                  /\ UNCHANGED fdClosed
  /\ UNCHANGED <<nextFD, fdLive, cacheFD, cacheGen, cacheClosed>>
  /\ UnchangedRefreshPortal

CacheAcquireRaced(w) ==
  /\ Part = "cache"
  /\ ~CacheHoldsMuOnAcquire
  /\ wPc[w] = "idle"
  /\ cacheFD /= 0
  /\ LET f == cacheFD IN
       /\ fdClosed[f] = 0
       /\ cacheFD' = 0
       /\ cacheGen' = cacheGen + 1
       /\ cacheClosed' = TRUE
       /\ LET res == ReleaseFD(f, fdRefs, fdClosed) IN
            /\ fdRefs' = res.refs
            /\ fdClosed' = res.closed
            /\ useAfterClose' = (useAfterClose \/ res.closed[f] > 0)
       /\ wFD' = [wFD EXCEPT ![w] = f]
       /\ wGen' = [wGen EXCEPT ![w] = cacheGen]
       /\ wPc' = [wPc EXCEPT ![w] = "holding"]
  /\ UNCHANGED <<nextFD, fdLive>>
  /\ UnchangedRefreshPortal

CacheDialAndRelease(w) ==
  /\ Part = "cache"
  /\ wPc[w] = "holding"
  /\ LET f == wFD[w] IN
       /\ useAfterClose' = (useAfterClose \/ fdClosed[f] > 0)
       /\ IF fdLive[f] = "deleted"
          THEN /\ IF DialReleasesHandles
                  THEN LET res == ReleaseFD(f, fdRefs, fdClosed) IN
                         /\ fdRefs' = res.refs
                         /\ fdClosed' = res.closed
                  ELSE UNCHANGED <<fdRefs, fdClosed>>
               /\ wFD' = [wFD EXCEPT ![w] = 0]
               /\ wPc' = [wPc EXCEPT ![w] = "replacing"]
          ELSE /\ IF DialReleasesHandles
                  THEN LET res == ReleaseFD(f, fdRefs, fdClosed) IN
                         /\ fdRefs' = res.refs
                         /\ fdClosed' = res.closed
                  ELSE UNCHANGED <<fdRefs, fdClosed>>
               /\ wFD' = [wFD EXCEPT ![w] = 0]
               /\ wPc' = [wPc EXCEPT ![w] = "idle"]
  /\ UNCHANGED <<nextFD, fdLive, cacheFD, cacheGen, cacheClosed, wGen>>
  /\ UnchangedRefreshPortal

CacheReplace(w) ==
  /\ Part = "cache"
  /\ wPc[w] = "replacing"
  /\ nextFD <= 2
  /\ LET f == nextFD
         old == cacheFD
     IN IF CloseBlocksReplace /\ cacheClosed
        THEN /\ nextFD' = nextFD + 1
             /\ fdLive' = [fdLive EXCEPT ![f] = "live"]
             /\ fdRefs' = [fdRefs EXCEPT ![f] = 1]
             /\ fdClosed' = fdClosed
             /\ cacheFD' = cacheFD
             /\ cacheGen' = cacheGen
             /\ wFD' = [wFD EXCEPT ![w] = f]
             /\ wPc' = [wPc EXCEPT ![w] = "holding"]
        ELSE LET initRefs == IF ReplaceTakesCallerRef THEN 2 ELSE 1
                 afterNew == [fdRefs EXCEPT ![f] = initRefs]
                 res == IF ReplaceReleasesOld /\ old /= 0
                        THEN ReleaseFD(old, afterNew, fdClosed)
                        ELSE [refs |-> afterNew, closed |-> fdClosed]
             IN /\ nextFD' = nextFD + 1
                /\ fdLive' = [fdLive EXCEPT ![f] = "live"]
                /\ fdRefs' = res.refs
                /\ fdClosed' = res.closed
                /\ cacheFD' = f
                /\ cacheGen' = cacheGen + 1
                /\ wFD' = [wFD EXCEPT ![w] = f]
                /\ wPc' = [wPc EXCEPT ![w] = "holding"]
  /\ UNCHANGED <<cacheClosed, wGen, useAfterClose>>
  /\ UnchangedRefreshPortal

CacheClose ==
  /\ Part = "cache"
  /\ ~cacheClosed
  /\ cacheClosed' = TRUE
  /\ LET old == cacheFD
         res == IF CloseReleasesCached /\ old /= 0
                THEN ReleaseFD(old, fdRefs, fdClosed)
                ELSE [refs |-> fdRefs, closed |-> fdClosed]
     IN /\ cacheFD' = 0
        /\ cacheGen' = cacheGen + 1
        /\ fdRefs' = res.refs
        /\ fdClosed' = res.closed
  /\ UNCHANGED <<nextFD, fdLive, wPc, wFD, wGen, useAfterClose>>
  /\ UnchangedRefreshPortal

DeleteDir(f) ==
  /\ Part = "cache"
  /\ fdLive[f] = "live"
  /\ fdLive' = [fdLive EXCEPT ![f] = "deleted"]
  /\ UNCHANGED <<nextFD, fdRefs, fdClosed, cacheFD, cacheGen, cacheClosed,
                 wPc, wFD, wGen, useAfterClose>>
  /\ UnchangedRefreshPortal

\* ==================== Part = "refresh" ====================

UnchangedCachePortal ==
  UNCHANGED <<
    nextFD, fdLive, fdRefs, fdClosed, cacheFD, cacheGen, cacheClosed,
    wPc, wFD, wGen, useAfterClose,
    busOpen, parentFileOpen, uconnOpen, childFDOpen, recvFDsOpen,
    attempt, retried, retryErrKind, usedLatest, pPc,
    childOpenAtRecv, busClosedAtRecv, badRetry
  >>

RefSeeStale(w) ==
  /\ Part = "refresh"
  /\ rPc[w] = "idle"
  /\ IF ~sandboxed /\ UnsandboxedSkipsRefresh
     THEN rPc' = [rPc EXCEPT ![w] = "done_err"]
     ELSE rPc' = [rPc EXCEPT ![w] = "stale_seen"]
  /\ rGen' = [rGen EXCEPT ![w] = rCacheGen]
  /\ UNCHANGED <<sandboxed, clock, hostLive, lockOwner, rCacheGen, cachedLive,
                 lastFailValid, lastFailAt, fetchCount, fetchesInFlight,
                 fetchesUnsandboxed, cooldownViolated, redundantFetch, resets>>
  /\ UnchangedCachePortal

RefEnter(w) ==
  /\ Part = "refresh"
  /\ rPc[w] = "stale_seen"
  /\ IF RefreshSerialized
     THEN /\ lockOwner = 0
          /\ lockOwner' = w
     ELSE /\ lockOwner' = w
  /\ rPc' = [rPc EXCEPT ![w] = "locked"]
  /\ UNCHANGED <<sandboxed, clock, hostLive, rCacheGen, cachedLive,
                 lastFailValid, lastFailAt, fetchCount, fetchesInFlight,
                 fetchesUnsandboxed, cooldownViolated, redundantFetch, rGen, resets>>
  /\ UnchangedCachePortal

RefCheckAndFetch(w) ==
  /\ Part = "refresh"
  /\ rPc[w] = "locked"
  /\ LET newer == (rCacheGen /= rGen[w] /\ cachedLive)
         inCooldown == (lastFailValid /\ (clock - lastFailAt < 1))
     IN IF RefreshReusesNewer /\ newer
        THEN /\ rPc' = [rPc EXCEPT ![w] = "done_ok"]
             /\ lockOwner' = IF lockOwner = w THEN 0 ELSE lockOwner
             /\ UNCHANGED <<fetchCount, fetchesInFlight, fetchesUnsandboxed,
                            cooldownViolated, redundantFetch>>
        ELSE IF RefreshChecksCooldown /\ inCooldown
             THEN /\ rPc' = [rPc EXCEPT ![w] = "done_err"]
                  /\ lockOwner' = IF lockOwner = w THEN 0 ELSE lockOwner
                  /\ UNCHANGED <<fetchCount, fetchesInFlight, fetchesUnsandboxed,
                                 cooldownViolated, redundantFetch>>
             ELSE /\ rPc' = [rPc EXCEPT ![w] = "fetching"]
                  /\ fetchCount' = fetchCount + 1
                  /\ fetchesInFlight' = fetchesInFlight + 1
                  /\ fetchesUnsandboxed' = fetchesUnsandboxed + (IF ~sandboxed THEN 1 ELSE 0)
                  /\ cooldownViolated' = (cooldownViolated \/ inCooldown)
                  /\ redundantFetch' = (redundantFetch \/ newer)
                  /\ lockOwner' = lockOwner
  /\ UNCHANGED <<sandboxed, clock, hostLive, rCacheGen, cachedLive,
                 lastFailValid, lastFailAt, rGen, resets>>
  /\ UnchangedCachePortal

RefFetchDone(w) ==
  /\ Part = "refresh"
  /\ rPc[w] = "fetching"
  /\ fetchesInFlight' = fetchesInFlight - 1
  /\ lockOwner' = IF lockOwner = w THEN 0 ELSE lockOwner
  /\ IF hostLive
     THEN /\ rCacheGen' = rCacheGen + 1
          /\ cachedLive' = TRUE
          /\ lastFailValid' = (IF RefreshClearsFailOnSuccess THEN FALSE ELSE lastFailValid)
          /\ rPc' = [rPc EXCEPT ![w] = "done_ok"]
          /\ UNCHANGED lastFailAt
     ELSE /\ lastFailValid' = TRUE
          /\ lastFailAt' = clock
          /\ rPc' = [rPc EXCEPT ![w] = "done_err"]
          /\ UNCHANGED <<rCacheGen, cachedLive>>
  /\ UNCHANGED <<sandboxed, clock, hostLive, fetchCount, fetchesUnsandboxed,
                 cooldownViolated, redundantFetch, rGen, resets>>
  /\ UnchangedCachePortal

RefAdvanceClock ==
  /\ Part = "refresh"
  /\ clock < 2
  /\ fetchesInFlight = 0
  /\ clock' = clock + 1
  /\ UNCHANGED <<sandboxed, hostLive, lockOwner, rCacheGen, cachedLive,
                 lastFailValid, lastFailAt, fetchCount, fetchesInFlight,
                 fetchesUnsandboxed, cooldownViolated, redundantFetch, rPc, rGen, resets>>
  /\ UnchangedCachePortal

RefHostReturns ==
  /\ Part = "refresh"
  /\ ~hostLive
  /\ hostLive' = TRUE
  /\ UNCHANGED <<sandboxed, clock, lockOwner, rCacheGen, cachedLive,
                 lastFailValid, lastFailAt, fetchCount, fetchesInFlight,
                 fetchesUnsandboxed, cooldownViolated, redundantFetch, rPc, rGen, resets>>
  /\ UnchangedCachePortal

RefResetCaller(w) ==
  /\ Part = "refresh"
  /\ resets < 1
  /\ rPc[w] \in {"done_ok", "done_err"}
  /\ clock >= 1
  /\ resets' = resets + 1
  /\ rPc' = [rPc EXCEPT ![w] = "idle"]
  /\ UNCHANGED <<sandboxed, clock, hostLive, lockOwner, rCacheGen, cachedLive,
                 lastFailValid, lastFailAt, fetchCount, fetchesInFlight,
                 fetchesUnsandboxed, cooldownViolated, redundantFetch, rGen>>
  /\ UnchangedCachePortal

\* ==================== Part = "portal" ====================

UnchangedCacheRefresh ==
  UNCHANGED <<
    nextFD, fdLive, fdRefs, fdClosed, cacheFD, cacheGen, cacheClosed,
    wPc, wFD, wGen, useAfterClose,
    sandboxed, clock, hostLive, lockOwner, rCacheGen, cachedLive,
    lastFailValid, lastFailAt, fetchCount, fetchesInFlight, fetchesUnsandboxed,
    cooldownViolated, redundantFetch, rPc, rGen, resets
  >>

PortalConnectBus ==
  /\ Part = "portal"
  /\ pPc = "start"
  /\ attempt' = attempt + 1
  /\ usedLatest' = retried
  /\ \/ /\ pPc' = "done_err"
        /\ retryErrKind' = "other"
        /\ UNCHANGED busOpen
     \/ /\ pPc' = "bus"
        /\ busOpen' = TRUE
        /\ retryErrKind' = "none"
  /\ UNCHANGED <<parentFileOpen, uconnOpen, childFDOpen, recvFDsOpen,
                 retried, childOpenAtRecv, busClosedAtRecv, badRetry>>
  /\ UnchangedCacheRefresh

PortalMakePair ==
  /\ Part = "portal"
  /\ pPc = "bus"
  /\ \/ /\ pPc' = "done_err"
        /\ busOpen' = FALSE
        /\ retryErrKind' = "other"
        /\ UNCHANGED <<parentFileOpen, childFDOpen>>
     \/ /\ pPc' = "pair"
        /\ parentFileOpen' = TRUE
        /\ childFDOpen' = TRUE
        /\ UNCHANGED <<busOpen, retryErrKind>>
  /\ UNCHANGED <<uconnOpen, recvFDsOpen, attempt, retried, usedLatest,
                 childOpenAtRecv, busClosedAtRecv, badRetry>>
  /\ UnchangedCacheRefresh

PortalWrapPair ==
  /\ Part = "portal"
  /\ pPc = "pair"
  /\ parentFileOpen' = (IF PortalClosesParentFile THEN FALSE ELSE parentFileOpen)
  /\ \/ /\ pPc' = "done_err"
        /\ busOpen' = FALSE
        /\ childFDOpen' = (IF PortalClosesChildOnWrapErr THEN FALSE ELSE childFDOpen)
        /\ retryErrKind' = "other"
        /\ UNCHANGED uconnOpen
     \/ /\ pPc' = "wrapped"
        /\ uconnOpen' = TRUE
        /\ UNCHANGED <<busOpen, childFDOpen, retryErrKind>>
  /\ UNCHANGED <<recvFDsOpen, attempt, retried, usedLatest,
                 childOpenAtRecv, busClosedAtRecv, badRetry>>
  /\ UnchangedCacheRefresh

PortalCallSpawn ==
  /\ Part = "portal"
  /\ pPc = "wrapped"
  /\ childFDOpen' = (IF PortalClosesChildBeforeRecv THEN FALSE ELSE childFDOpen)
  /\ \/ /\ pPc' = "done_err"
        /\ busOpen' = FALSE
        /\ uconnOpen' = FALSE
        /\ retryErrKind' = "dbus_err"
        /\ UNCHANGED recvFDsOpen
     \/ /\ pPc' = "recv"
        /\ busOpen' = (IF PortalKeepsBusOpenForRecv THEN busOpen ELSE FALSE)
        /\ UNCHANGED <<uconnOpen, recvFDsOpen, retryErrKind>>
  /\ UNCHANGED <<parentFileOpen, attempt, retried, usedLatest,
                 childOpenAtRecv, busClosedAtRecv, badRetry>>
  /\ UnchangedCacheRefresh

PortalRecv ==
  /\ Part = "portal"
  /\ pPc = "recv"
  /\ childOpenAtRecv' = (childOpenAtRecv \/ childFDOpen)
  /\ busClosedAtRecv' = (busClosedAtRecv \/ ~busOpen)
  /\ busOpen' = FALSE
  /\ uconnOpen' = FALSE
  /\ \/ /\ pPc' = "done_ok"
        /\ retryErrKind' = "none"
        /\ UNCHANGED recvFDsOpen
     \/ /\ pPc' = "done_err"
        /\ retryErrKind' = "no_reply"
        /\ UNCHANGED recvFDsOpen
     \/ /\ pPc' = "done_err"
        /\ retryErrKind' = "other"
        /\ recvFDsOpen' = (IF RecvClosesAllOnError THEN FALSE ELSE TRUE)
  /\ UNCHANGED <<parentFileOpen, childFDOpen, attempt, retried, usedLatest, badRetry>>
  /\ UnchangedCacheRefresh

PortalRetry ==
  /\ Part = "portal"
  /\ pPc = "done_err"
  /\ ~retried
  /\ ~busOpen /\ ~parentFileOpen /\ ~uconnOpen /\ ~childFDOpen /\ ~recvFDsOpen
  /\ IF RetrySelectiveLatest
     THEN /\ retryErrKind \in {"no_reply", "dbus_err"}
          /\ retried' = TRUE
          /\ pPc' = "start"
          /\ UNCHANGED badRetry
     ELSE /\ retried' = TRUE
          /\ pPc' = "start"
          /\ badRetry' = (badRetry \/ ~(retryErrKind \in {"no_reply", "dbus_err"}))
  /\ UNCHANGED <<busOpen, parentFileOpen, uconnOpen, childFDOpen, recvFDsOpen,
                 attempt, retryErrKind, usedLatest, childOpenAtRecv, busClosedAtRecv>>
  /\ UnchangedCacheRefresh

Idle ==
  /\ \/ (Part = "cache" /\ cacheClosed /\ \A w \in Workers : wPc[w] = "idle")
     \/ (Part = "refresh" /\ \A w \in Workers : rPc[w] \in {"done_ok", "done_err"})
     \/ (Part = "portal" /\ pPc \in {"done_ok", "done_err"})
  /\ UNCHANGED vars

Next ==
  \/ \E w \in Workers : CacheAcquire(w) \/ CacheAcquireRaced(w) \/ CacheDialAndRelease(w) \/ CacheReplace(w)
  \/ CacheClose
  \/ \E f \in FDs : DeleteDir(f)
  \/ \E w \in Workers : RefSeeStale(w) \/ RefEnter(w) \/ RefCheckAndFetch(w) \/ RefFetchDone(w) \/ RefResetCaller(w)
  \/ RefAdvanceClock \/ RefHostReturns
  \/ PortalConnectBus \/ PortalMakePair \/ PortalWrapPair \/ PortalCallSpawn \/ PortalRecv \/ PortalRetry
  \/ Idle

Spec == Init /\ [][Next]_vars

\* ==================== Properties ====================

TypeOK ==
  /\ nextFD \in 1..3
  /\ cacheFD \in 0..2
  /\ lockOwner \in 0..2
  /\ clock \in 0..2
  /\ resets \in 0..1
  /\ attempt \in 0..2

NoFDUseAfterClose == (Part = "cache") => ~useAfterClose
NoDoubleClose     == (Part = "cache") => \A f \in FDs : fdClosed[f] <= 1
NoFDLeak          == (Part = "cache" /\ cacheClosed /\ \A w \in Workers : wPc[w] = "idle") =>
                       \A f \in FDs : (fdLive[f] /= "unused" => fdClosed[f] = 1)

SingleflightDedup       == (Part = "refresh") => fetchesInFlight <= 1
NoRedundantRefresh      == (Part = "refresh") => ~redundantFetch
CooldownThrottlesBurst  == (Part = "refresh") => ~cooldownViolated
NeverSpawnsUnsandboxed  == (Part = "refresh") => fetchesUnsandboxed = 0
FailStateClearedOnSuccess == (Part = "refresh") => (cachedLive => ~lastFailValid)

NoPortalFDLeak          == (Part = "portal" /\ pPc \in {"done_ok", "done_err"}) =>
                             (~busOpen /\ ~parentFileOpen /\ ~uconnOpen /\ ~childFDOpen /\ ~recvFDsOpen)
ChildFDClosedBeforeRecv == (Part = "portal") => ~childOpenAtRecv
DBusOpenDuringRecv      == (Part = "portal") => ~busClosedAtRecv
RetryBoundedAndSelective == (Part = "portal") => (attempt <= 2 /\ ~badRetry)

=============================================================================

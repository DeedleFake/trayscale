------------------------------ MODULE SwitchSync ------------------------------
\* One preference switch on the self, peer, or Mullvad page: its GtkSwitch,
\* the cachedSwitch that skips redundant updates, the state-set handler
\* that applies a user toggle through the LocalAPI, and the IPN bus path
\* that brings tailscaled's value back.
\*
\* Trayscale paths: wid = internal/ui/widgets.go, self = selfpage.go,
\* peer = peerpage.go, mv = mullvadpage.go (all internal/ui), bus =
\* internal/tsutil/bus.go, app = internal/ui/app.go. GTK paths: gs =
\* gtk/gtkswitch.c at GTK 4.0.0 and 4.18.6, which agree on every step
\* below. Tailscale paths: ll = ipn/ipnlocal/local.go at the version
\* pinned in scripts/check-switch-sync.
\*
\* Each main-thread callback is one step: a GTK event with its whole
\* state-set emission, including the handler's synchronous LocalAPI call,
\* or one IdleAdd'ed status update. The constants other than the bounds
\* are code facts that the check script reads from the code. TRUE means
\* the code has the guard.
EXTENDS Naturals, Sequences

CONSTANTS
  MaxUser, MaxOther, MaxNotify, MaxFails, MaxDropped,
  HandlerIgnoresSameState, \* handlers: return false when s == sw.GetState()
  HandlerClearsSynced,     \* handlers: clear synced before the LocalAPI call
  FailureFlipsBack,        \* handlers: sw.SetActive(!s) when the call fails
  SetSkipsOnlySynced,      \* wid: set skips only when synced && val == v
  SetStateFirst,           \* wid: set calls SetState(v) before SetActive(v)
  PeerSkipChecksSynced,    \* peer: updateIPN's early return requires synced
  UpdatesCallSet           \* self, peer, mv: each update calls set with the status's value

VARIABLES
  p,         \* tailscaled's value for this switch
  wire,      \* notifies tailscaled sent that Bus.Run hasn't read (bus:75-117)
  pending,   \* Bus.Run's status waiting to be published, overwritten by newer ones (bus:102)
  mainQ,     \* statuses passed to New and IdleAdd'ed (bus:119-126, app:819-822)
  active,    \* GtkSwitch is_active, where the handle is (gs set_active)
  state,     \* GtkSwitch state, the checked look (gs set_state)
  anim,      \* a click's toggle animation is running (gs begin_toggle_animation)
  val, synced, \* cachedSwitch fields (wid:38-42)
  updated,   \* a status has reached set; on the peer page, c.init (peer:266)
  spurious,  \* a status update made the handler call the LocalAPI
  budget

vars == <<p, wire, pending, mainQ, active, state, anim, val, synced, updated, spurious, budget>>

NoPending == [ok |-> FALSE, v |-> FALSE]

Init ==
  /\ p \in BOOLEAN
  /\ wire = <<>>
  /\ pending = NoPending
  \* The page's first Update carries tailscaled's value.
  /\ mainQ = <<p>>
  /\ active = FALSE
  /\ state = FALSE
  /\ anim = FALSE
  /\ val = FALSE
  /\ synced = FALSE
  /\ updated = FALSE
  /\ spurious = FALSE
  /\ budget = [user |-> 0, other |-> 0, notify |-> 0, fails |-> 0, dropped |-> 0]

\* ---------------- The LocalAPI call in the handler ----------------

\* Outcomes of the handler's call for s. "ok": tailscaled takes s, and
\* notifies only if that changed its prefs (ll:5835-5837, ll:5964).
\* "dropped": the call succeeds, but tailscaled keeps its value and
\* notifies, as when a page pick lands while Recommended still holds the
\* auto:any placeholder (ll:5664-5668). "fail": the call returns an error.
Outcomes == {"ok", "dropped", "fail"}

Allowed(o) ==
  CASE o = "ok" -> TRUE
    [] o = "dropped" -> budget.dropped < MaxDropped
    [] o = "fail" -> budget.fails < MaxFails

AfterCall(s, o) ==
  CASE o = "ok" -> [p |-> s, wire |-> IF p = s THEN wire ELSE Append(wire, s)]
    [] o = "dropped" -> [p |-> p, wire |-> Append(wire, p)]
    [] o = "fail" -> [p |-> p, wire |-> wire]

Spent(o) ==
  CASE o = "ok" -> budget
    [] o = "dropped" -> [budget EXCEPT !.dropped = @ + 1]
    [] o = "fail" -> [budget EXCEPT !.fails = @ + 1]

\* ---------------- One state-set emission ----------------

\* gtk_switch_set_active(v) from a user gesture or the animation's end
\* (gs set_active, on_frame_clock_update, pan_gesture_drag_end): it ends
\* the animation, and if the handle moves, it emits state-set(v). Our
\* handler runs first (self:254-268, peer:177-203, mv:462-488). When it
\* returns FALSE, the class handler sets state = v. When it takes the
\* toggle, it clears synced, calls the LocalAPI, and returns TRUE, so state
\* keeps the old value until a status says otherwise. On an error it
\* calls sw.SetActive(!s), whose nested state-set(!s) matches state and
\* goes to the class handler.
UserSetsActive(v, cost) ==
  /\ anim' = FALSE
  /\ IF active = v
     THEN /\ UNCHANGED <<p, wire, active, state, synced>>
          /\ budget' = [budget EXCEPT !.user = @ + cost]
     ELSE IF HandlerIgnoresSameState /\ v = state
          THEN /\ active' = v
               /\ state' = v
               /\ UNCHANGED <<p, wire, synced>>
               /\ budget' = [budget EXCEPT !.user = @ + cost]
          ELSE \E o \in Outcomes :
                 /\ Allowed(o)
                 /\ LET r == AfterCall(v, o) IN
                      /\ p' = r.p
                      /\ wire' = r.wire
                 /\ synced' = (synced /\ ~HandlerClearsSynced)
                 /\ active' = IF o = "fail" /\ FailureFlipsBack THEN ~v ELSE v
                 /\ UNCHANGED state
                 /\ budget' = [Spent(o) EXCEPT !.user = @ + cost]
  /\ UNCHANGED <<pending, mainQ, val, updated, spurious>>

\* A click or keyboard activation starts the toggle animation
\* (gs click_gesture_released, activate). A click during the animation
\* changes nothing. With animations off, set_active runs at once, which
\* is AnimationEnds right after this step.
UserClicks ==
  /\ ~anim
  /\ budget.user < MaxUser
  /\ anim' = TRUE
  /\ budget' = [budget EXCEPT !.user = @ + 1]
  /\ UNCHANGED <<p, wire, pending, mainQ, active, state, val, synced, updated, spurious>>

AnimationEnds ==
  /\ anim
  /\ UserSetsActive(~active, 0)

\* A drag ends with the handle on either side.
UserDrags ==
  /\ budget.user < MaxUser
  /\ \E v \in BOOLEAN : UserSetsActive(v, 1)

\* ---------------- Status updates ----------------

\* cachedSwitch.set(v) (wid:44-52). Both SetState and SetActive end the
\* animation. With SetState first, state = v before SetActive emits
\* state-set(v), so the handler returns FALSE (in GTK 4.0, set_state
\* itself calls set_active(v), with the same result). With SetActive
\* first, the handler sees v # state and takes it as a user toggle.
Skips(v) ==
  /\ val = v
  /\ (synced \/ ~SetSkipsOnlySynced)

ApplySet(v) ==
  LET emits == active # v
      \* state when SetActive's state-set(v) reaches the handler
      seen == IF SetStateFirst THEN v ELSE state
      calls == emits /\ ~(HandlerIgnoresSameState /\ v = seen)
  IN
  /\ anim' = FALSE
  /\ val' = v
  /\ synced' = TRUE
  /\ updated' = TRUE
  /\ state' = v
  /\ active' = v
  /\ IF ~calls
     THEN UNCHANGED <<p, wire, spurious, budget>>
     ELSE \E o \in Outcomes :
            /\ Allowed(o)
            /\ LET r == AfterCall(v, o) IN
                 /\ p' = r.p
                 /\ wire' = r.wire
            /\ spurious' = TRUE
            /\ budget' = Spent(o)

\* One IdleAdd'ed update: SelfPage.UpdateIPN (self:415-418),
\* PeerPage.updateIPN (peer:271-297), or MullvadPage.Update (mv:196).
\* Each calls set with the status's value. PeerPage first returns early
\* when nothing it shows changed; that skip lands only where set would
\* also skip, unless it ignores synced.
AppUpdates ==
  /\ mainQ # <<>>
  /\ LET v == Head(mainQ) IN
       /\ mainQ' = Tail(mainQ)
       /\ IF ~UpdatesCallSet \/ Skips(v) \/ (~PeerSkipChecksSynced /\ updated /\ val = v)
          THEN UNCHANGED <<p, wire, active, state, anim, val, synced, updated, spurious, budget>>
          ELSE ApplySet(v)
  /\ UNCHANGED pending

\* ---------------- tailscaled and the bus ----------------

\* Another client (the CLI, another Trayscale window's switch, the admin
\* console) changes the value. Every prefs change notifies (ll:5964).
OtherClientChanges ==
  /\ budget.other < MaxOther
  /\ p' = ~p
  /\ wire' = Append(wire, ~p)
  /\ budget' = [budget EXCEPT !.other = @ + 1]
  /\ UNCHANGED <<pending, mainQ, active, state, anim, val, synced, updated, spurious>>

\* A notify about something else (a netmap, engine state) carries the
\* current prefs.
DaemonNotifies ==
  /\ budget.notify < MaxNotify
  /\ wire' = Append(wire, p)
  /\ budget' = [budget EXCEPT !.notify = @ + 1]
  /\ UNCHANGED <<p, pending, mainQ, active, state, anim, val, synced, updated, spurious>>

\* Bus.Run reads one event and overwrites pending (bus:96-108).
BusReads ==
  /\ wire # <<>>
  /\ pending' = [ok |-> TRUE, v |-> Head(wire)]
  /\ wire' = Tail(wire)
  /\ UNCHANGED <<p, mainQ, active, state, anim, val, synced, updated, spurious, budget>>

\* Bus.Run publishes pending: New IdleAdds the update (bus:88-92, bus:119-126).
BusPublishes ==
  /\ pending.ok
  /\ pending' = NoPending
  /\ mainQ' = Append(mainQ, pending.v)
  /\ UNCHANGED <<p, wire, active, state, anim, val, synced, updated, spurious, budget>>

Next ==
  \/ UserClicks
  \/ AnimationEnds
  \/ UserDrags
  \/ AppUpdates
  \/ OtherClientChanges
  \/ DaemonNotifies
  \/ BusReads
  \/ BusPublishes

Spec == Init /\ [][Next]_vars

\* ---------------- Properties ----------------

TypeOK ==
  /\ p \in BOOLEAN
  /\ wire \in Seq(BOOLEAN)
  /\ pending \in [ok : BOOLEAN, v : BOOLEAN]
  /\ mainQ \in Seq(BOOLEAN)
  /\ {active, state, anim, val, synced, updated, spurious} \subseteq BOOLEAN

\* Nothing is on its way: no notify unread, nothing to publish, no update
\* queued, and no toggle animation running.
Quiet ==
  /\ wire = <<>>
  /\ ~pending.ok
  /\ mainQ = <<>>
  /\ ~anim

\* Once everything has arrived, the switch shows tailscaled's value: the
\* handle and the checked look both match it.
SwitchShowsPref == Quiet => (active = p /\ state = p)

\* A status update never makes the handler call the LocalAPI, which
\* would apply the value back to tailscaled or, on the peer and Mullvad
\* pages, pick or drop an exit node.
NoCallFromUpdate == ~spurious

=============================================================================

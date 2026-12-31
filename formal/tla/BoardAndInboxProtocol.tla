----------------------- MODULE BoardAndInboxProtocol -----------------------
EXTENDS Naturals, FiniteSets

CONSTANTS
    BoardIds,
    AskIds,
    Owners,
    Surfaces,
    MaxTTL,
    MaxAttempts

VARIABLES
    board,
    ask,
    ownershipViolation

vars == <<board, ask, ownershipViolation>>

BoardStatuses == {"absent", "open", "claimed", "verify", "needs-human", "done", "failed"}
ReleaseTargets == {"open", "verify", "needs-human", "done", "failed"}
BoardPaths == {"a/x*b", "a/xy*", "b/bar/*.go"}
AskStatuses == {"absent", "pending", "answered", "dismissed"}
AskAnswers == {"none", "approve", "dismissed", "expired"}
AskActors == {"", "clock"} \cup Surfaces

\* Segment-aligned directory prefix model matching Go globDirPrefix.
GlobDirPrefix(p) ==
    CASE p = "a/x*b"      -> "a"
      [] p = "a/xy*"      -> "a"
      [] p = "b/bar/*.go" -> "b/bar"
      [] OTHER            -> p

\* Exact prefix relation over the modeled prefixes {"a", "b/bar"} (neither is a dir prefix of the other).
PrefixRel(a, b) == (a = b)

\* Fixed GuardPathsOverlap using segment-aligned globDirPrefix.
PathsOverlap(p1, p2) ==
    IF p1 = "" \/ p2 = "" THEN FALSE
    ELSE IF p1 = p2 THEN TRUE
    ELSE PrefixRel(GlobDirPrefix(p1), GlobDirPrefix(p2))

\* Concrete file witness overlap oracle (ground truth).
\* Concrete file "a/xyb" matches both "a/x*b" and "a/xy*".
\* Concrete file "b/bar/x.go" matches only "b/bar/*.go".
ConcreteMatches(pat, f) ==
    CASE f = "a/xyb"       -> pat \in {"a/x*b", "a/xy*"}
      [] f = "b/bar/x.go"  -> pat = "b/bar/*.go"
      [] OTHER             -> FALSE

ConcreteFiles == {"a/xyb", "b/bar/x.go"}

ConcreteOverlap(p1, p2) ==
    \E f \in ConcreteFiles : ConcreteMatches(p1, f) /\ ConcreteMatches(p2, f)

AllowedPathsFor(id) ==
    IF id = "b1" THEN {"a/x*b"}
    ELSE {"a/xy*", "b/bar/*.go"}

InitBoardEntry ==
    [status |-> "absent",
     path |-> "",
     owner |-> "",
     lastOwner |-> "",
     ttlLeft |-> 0,
     attempts |-> 0,
     claimActive |-> FALSE]

InitAskEntry ==
    [status |-> "absent",
     answer |-> "none",
     by |-> ""]

Init ==
    /\ board = [id \in BoardIds |-> InitBoardEntry]
    /\ ask = [id \in AskIds |-> InitAskEntry]
    /\ ownershipViolation = FALSE

\* ---- Board actions ----

Post(id, p) ==
    /\ id \in BoardIds
    /\ p \in AllowedPathsFor(id)
    /\ board[id].status = "absent"
    /\ board' = [board EXCEPT ![id] =
        [status |-> "open",
         path |-> p,
         owner |-> "",
         lastOwner |-> "",
         ttlLeft |-> 0,
         attempts |-> 0,
         claimActive |-> FALSE]]
    /\ UNCHANGED <<ask, ownershipViolation>>

HasOverlappingForeignClaim(id, owner, p) ==
    \E other \in BoardIds :
        /\ other # id
        /\ board[other].status = "claimed"
        /\ board[other].owner # owner
        /\ PathsOverlap(p, board[other].path)

Claim(id, owner) ==
    /\ id \in BoardIds
    /\ owner \in Owners
    /\ board[id].status = "open"
    /\ board[id].attempts < MaxAttempts
    /\ ~HasOverlappingForeignClaim(id, owner, board[id].path)
    /\ board' = [board EXCEPT ![id] =
        [@ EXCEPT
            !.status = "claimed",
            !.owner = owner,
            !.lastOwner = "",
            !.ttlLeft = MaxTTL,
            !.attempts = @ + 1,
            !.claimActive = TRUE]]
    /\ UNCHANGED <<ask, ownershipViolation>>

\* Mirrors BoardStore.Renew: expireClaims runs before fn, so ttlLeft > 0 is required;
\* non-force callers must provide a non-empty matching owner.
Renew(id, owner, force) ==
    /\ id \in BoardIds
    /\ owner \in (Owners \cup {""})
    /\ force \in BOOLEAN
    /\ board[id].status = "claimed"
    /\ board[id].ttlLeft > 0
    /\ (force \/ (owner # "" /\ owner = board[id].owner))
    /\ board' = [board EXCEPT ![id] =
        [@ EXCEPT !.ttlLeft = MaxTTL]]
    /\ ownershipViolation' = (ownershipViolation \/ (~force /\ (owner = "" \/ owner # board[id].owner)))
    /\ UNCHANGED ask

\* Mirrors BoardStore.Release: non-force release of a claimed item requires non-empty matching owner.
\* Also allows operator/workflow status transitions on non-claimed items (e.g., verify -> done).
Release(id, owner, target, force) ==
    /\ id \in BoardIds
    /\ owner \in (Owners \cup {""})
    /\ target \in ReleaseTargets
    /\ force \in BOOLEAN
    /\ \/ (/\ board[id].status = "claimed"
           /\ board[id].ttlLeft > 0
           /\ (force \/ (owner # "" /\ owner = board[id].owner)))
       \/ (/\ board[id].status \in {"verify", "needs-human"}
           /\ target \in {"done", "failed", "open"}
           /\ force = TRUE)
       \/ (/\ board[id].status = "failed"
           /\ target = "open"
           /\ force = TRUE)
       \/ (/\ board[id].status = "open"
           /\ board[id].attempts >= 1
           /\ target \in {"done", "failed"}
           /\ force = TRUE)
    /\ board' = [board EXCEPT ![id] =
        [@ EXCEPT
            !.status = target,
            !.owner = "",
            !.lastOwner = IF target = "open" THEN ""
                          ELSE IF board[id].status = "claimed" THEN board[id].owner
                          ELSE @,
            !.ttlLeft = 0,
            !.claimActive = FALSE]]
    /\ ownershipViolation' = (ownershipViolation \/ (board[id].status = "claimed" /\ ~force /\ (owner = "" \/ owner # board[id].owner)))
    /\ UNCHANGED ask

\* Decrements remaining lease time on active claims down to 0 (expired).
ClockTick(id) ==
    /\ id \in BoardIds
    /\ board[id].status = "claimed"
    /\ board[id].ttlLeft > 0
    /\ board' = [board EXCEPT ![id] =
        [@ EXCEPT !.ttlLeft = @ - 1]]
    /\ UNCHANGED <<ask, ownershipViolation>>

\* Mirrors expireClaims: transitions claimed item with ttlLeft = 0 back to open.
Expire(id) ==
    /\ id \in BoardIds
    /\ board[id].status = "claimed"
    /\ board[id].ttlLeft = 0
    /\ board' = [board EXCEPT ![id] =
        [@ EXCEPT
            !.status = "open",
            !.owner = "",
            !.lastOwner = "",
            !.ttlLeft = 0,
            !.claimActive = FALSE]]
    /\ UNCHANGED <<ask, ownershipViolation>>

\* ---- Inbox actions ----

AskCreate(a) ==
    /\ a \in AskIds
    /\ ask[a].status = "absent"
    /\ ask' = [ask EXCEPT ![a] =
        [status |-> "pending",
         answer |-> "none",
         by |-> ""]]
    /\ UNCHANGED <<board, ownershipViolation>>

AskReply(a, s) ==
    /\ a \in AskIds
    /\ s \in Surfaces
    /\ ask[a].status = "pending"
    /\ ask' = [ask EXCEPT ![a] =
        [status |-> "answered",
         answer |-> "approve",
         by |-> s]]
    /\ UNCHANGED <<board, ownershipViolation>>

\* Mirrors fixed InboxStore.Dismiss: only pending items can be dismissed.
AskDismiss(a, s) ==
    /\ a \in AskIds
    /\ s \in Surfaces
    /\ ask[a].status = "pending"
    /\ ask' = [ask EXCEPT ![a] =
        [status |-> "dismissed",
         answer |-> "dismissed",
         by |-> s]]
    /\ UNCHANGED <<board, ownershipViolation>>

\* Aspirational future TTL expiry for pending asks (unimplemented in Go InboxStore).
AskExpire(a) ==
    /\ a \in AskIds
    /\ ask[a].status = "pending"
    /\ ask' = [ask EXCEPT ![a] =
        [status |-> "dismissed",
         answer |-> "expired",
         by |-> "clock"]]
    /\ UNCHANGED <<board, ownershipViolation>>

\* Clean quiescence when every item and ask has reached a terminal state.
Idle ==
    /\ \A id \in BoardIds : board[id].status \in {"done", "failed"}
    /\ \A a \in AskIds : ask[a].status \in {"answered", "dismissed"}
    /\ UNCHANGED vars

Next ==
    \/ (\E id \in BoardIds : \E p \in AllowedPathsFor(id) : Post(id, p))
    \/ (\E id \in BoardIds, o \in Owners : Claim(id, o))
    \/ (\E id \in BoardIds, o \in (Owners \cup {""}), f \in BOOLEAN : Renew(id, o, f))
    \/ (\E id \in BoardIds, o \in (Owners \cup {""}), t \in ReleaseTargets, f \in BOOLEAN : Release(id, o, t, f))
    \/ (\E id \in BoardIds : ClockTick(id))
    \/ (\E id \in BoardIds : Expire(id))
    \/ (\E a \in AskIds : AskCreate(a))
    \/ (\E a \in AskIds, s \in Surfaces : AskReply(a, s))
    \/ (\E a \in AskIds, s \in Surfaces : AskDismiss(a, s))
    \/ (\E a \in AskIds : AskExpire(a))
    \/ Idle

Spec ==
    /\ Init
    /\ [][Next]_vars
    /\ \A id \in BoardIds : WF_vars(Expire(id))

\* ---- Safety Invariants ----

TypeOK ==
    /\ board \in [BoardIds -> [
        status : BoardStatuses,
        path : BoardPaths \cup {""},
        owner : Owners \cup {""},
        lastOwner : Owners \cup {""},
        ttlLeft : 0..MaxTTL,
        attempts : 0..MaxAttempts,
        claimActive : BOOLEAN]]
    /\ ask \in [AskIds -> [
        status : AskStatuses,
        answer : AskAnswers,
        by : AskActors]]
    /\ ownershipViolation \in BOOLEAN

PathMutualExclusion ==
    \A i, j \in BoardIds :
        (i # j /\ board[i].status = "claimed" /\ board[j].status = "claimed"
         /\ board[i].owner # board[j].owner)
        => ~ConcreteOverlap(board[i].path, board[j].path)

\* Mutation-testing guard monitor: ~ownershipViolation is tautological on the fixed spec
\* (it fails only if the Renew/Release ownership guard is removed, as in pre-fix runs).
ClaimOwnershipIntegrity ==
    /\ ~ownershipViolation
    /\ \A id \in BoardIds :
        board[id].status = "claimed" => board[id].owner \in Owners

ClaimFieldConsistency ==
    \A id \in BoardIds :
        /\ (board[id].status = "claimed") <=> board[id].claimActive
        /\ (board[id].status # "claimed") => (board[id].owner = "" /\ board[id].ttlLeft = 0)
        /\ (board[id].status = "absent") => (board[id].path = "" /\ board[id].attempts = 0)
        /\ (board[id].status = "open") => (board[id].path \in BoardPaths)

LastClaimConsistency ==
    \A id \in BoardIds :
        /\ (board[id].status \in {"absent", "open", "claimed"}) => (board[id].lastOwner = "")
        /\ ~(board[id].claimActive /\ board[id].lastOwner # "")

AttemptsMonotonic ==
    \A id \in BoardIds :
        /\ (board[id].status = "claimed") => (board[id].attempts >= 1)
        /\ (board[id].attempts = 0) => (board[id].status \in {"absent", "open"})

AskResolutionIntegrity ==
    \A a \in AskIds :
        /\ (ask[a].status = "absent") => (ask[a].answer = "none" /\ ask[a].by = "")
        /\ (ask[a].status = "pending") => (ask[a].answer = "none" /\ ask[a].by = "")
        /\ (ask[a].status = "answered") => (ask[a].answer = "approve" /\ ask[a].by \in Surfaces)
        /\ (ask[a].status = "dismissed") => (ask[a].answer \in {"dismissed", "expired"} /\ ask[a].by \in (Surfaces \cup {"clock"}))

\* ---- Liveness ----

ExpiredClaimEventuallyReclaimable ==
    \A id \in BoardIds :
        (board[id].status = "claimed" /\ board[id].ttlLeft = 0) ~> (board[id].status = "open")

=============================================================================

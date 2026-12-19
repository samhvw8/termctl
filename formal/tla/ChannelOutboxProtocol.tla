---- MODULE ChannelOutboxProtocol ----
EXTENDS Integers, FiniteSets, TLC

(*
  Formal specification of termctl's channel outbox delivery protocol
  and inbound security boundary (internal/harness/channel.go).

  Models:
    - Two concurrent delivery workers with monotonic ClaimSeq fencing tokens
    - Worker crashes and lease expiry leaving behind stale ("zombie") tokens
    - Guarded AckFenced / NackFenced that reject stale tokens and protect
      terminal states ("sent", "dead")
    - Fail-closed inbound allowlist check (routePermits) and 24h event_id dedup
      matching pruneChannels (delete when now - ts > DedupTTL)

  Checkers: everystate 0.4.13 and official TLC 2.19.
*)

CONSTANTS
    Workers,        \* e.g. {"w1", "w2"}
    Items,          \* e.g. {"o1"}
    Senders,        \* e.g. {"ok", "bad"}
    AllowedSenders, \* e.g. {"ok"}
    Events,         \* e.g. {"e1"}
    MaxAttempts,    \* e.g. 2 (Go defaultMaxOutAttempts = 8; exact bound in Lean)
    LeaseDur,       \* e.g. 1 (live when now - claimedAt <= LeaseDur)
    DedupTTL,       \* e.g. 1 (Go seenEventTTL = 24*3600; expired when now - ts > DedupTTL)
    MaxTime,        \* e.g. 3
    MaxSeq,         \* e.g. 5
    CrashBudget     \* e.g. 1

VARIABLES
    now,            \* abstract monotonic clock in 0..MaxTime
    nextSeq,        \* next monotonic ClaimSeq token in 1..MaxSeq+1
    crashLeft,      \* remaining worker crashes in 0..CrashBudget
    status,         \* [Items -> {"none", "pending", "sent", "dead"}]
    attempts,       \* [Items -> 0..MaxAttempts]
    nextAt,         \* [Items -> -1..MaxTime]
    claimedAt,      \* [Items -> -1..MaxTime]
    claimOwner,     \* [Items -> Workers \cup {"none"}]
    claimSeq,       \* [Items -> 0..MaxSeq]
    workerAlive,    \* [Workers -> BOOLEAN]
    tokens,         \* set of [worker |-> w, item |-> i, seq |-> s] (includes stale zombies)
    liveOwner,      \* [Items -> Workers \cup {"none"}] (ghost: current live claimant)
    liveSeq,        \* [Items -> 0..MaxSeq] (ghost: token of current live claimant)
    everSent,       \* SUBSET Items (ghost: items that ever reached "sent")
    everDead,       \* SUBSET Items (ghost: items that ever reached "dead")
    staleRejected,  \* BOOLEAN (ghost: TRUE once a zombie ack/nack was safely rejected)
    seenAt,         \* [Events -> -1..MaxTime] (timestamp in d.SeenEvents, -1 when absent/pruned)
    inboundAccepted,\* SUBSET [sender : Senders, event : Events, ts : 0..MaxTime]
    inboundDenied,  \* SUBSET [sender : Senders, event : Events]
    eventAccepts    \* [Events -> 0..MaxTime+1] (total acceptances per event)

vars == <<now, nextSeq, crashLeft, status, attempts, nextAt, claimedAt,
          claimOwner, claimSeq, workerAlive, tokens, liveOwner, liveSeq,
          everSent, everDead, staleRejected, seenAt, inboundAccepted,
          inboundDenied, eventAccepts>>

NoWorker == "none"

\* Matches ChannelStore.routePermits in internal/harness/channel.go:421-432
\* (fail-closed: sender must be in AllowedSenders when AllowAll is FALSE).
RoutePermits(s) == s \in AllowedSenders

TypeOK ==
    /\ now \in 0..MaxTime
    /\ nextSeq \in 1..(MaxSeq + 1)
    /\ crashLeft \in 0..CrashBudget
    /\ status \in [Items -> {"none", "pending", "sent", "dead"}]
    /\ attempts \in [Items -> 0..MaxAttempts]
    /\ nextAt \in [Items -> -1..MaxTime]
    /\ claimedAt \in [Items -> -1..MaxTime]
    /\ claimOwner \in [Items -> Workers \cup {NoWorker}]
    /\ claimSeq \in [Items -> 0..MaxSeq]
    /\ workerAlive \in [Workers -> BOOLEAN]
    /\ tokens \subseteq [worker : Workers, item : Items, seq : 1..MaxSeq]
    /\ liveOwner \in [Items -> Workers \cup {NoWorker}]
    /\ liveSeq \in [Items -> 0..MaxSeq]
    /\ everSent \subseteq Items
    /\ everDead \subseteq Items
    /\ staleRejected \in BOOLEAN
    /\ seenAt \in [Events -> -1..MaxTime]
    /\ inboundAccepted \subseteq [sender : Senders, event : Events, ts : 0..MaxTime]
    /\ inboundDenied \subseteq [sender : Senders, event : Events]
    /\ eventAccepts \in [Events -> 0..(MaxTime + 1)]

Init ==
    /\ now = 0
    /\ nextSeq = 1
    /\ crashLeft = CrashBudget
    /\ status = [i \in Items |-> "none"]
    /\ attempts = [i \in Items |-> 0]
    /\ nextAt = [i \in Items |-> -1]
    /\ claimedAt = [i \in Items |-> -1]
    /\ claimOwner = [i \in Items |-> NoWorker]
    /\ claimSeq = [i \in Items |-> 0]
    /\ workerAlive = [w \in Workers |-> TRUE]
    /\ tokens = {}
    /\ liveOwner = [i \in Items |-> NoWorker]
    /\ liveSeq = [i \in Items |-> 0]
    /\ everSent = {}
    /\ everDead = {}
    /\ staleRejected = FALSE
    /\ seenAt = [e \in Events |-> -1]
    /\ inboundAccepted = {}
    /\ inboundDenied = {}
    /\ eventAccepts = [e \in Events |-> 0]

\* EnqueueOutbound: creates a pending item ready at now with claimSeq = 0.
Enqueue(i) ==
    /\ status[i] = "none"
    /\ status' = [status EXCEPT ![i] = "pending"]
    /\ attempts' = [attempts EXCEPT ![i] = 0]
    /\ nextAt' = [nextAt EXCEPT ![i] = now]
    /\ UNCHANGED <<now, nextSeq, crashLeft, claimedAt, claimOwner, claimSeq,
                   workerAlive, tokens, liveOwner, liveSeq, everSent, everDead,
                   staleRejected, seenAt, inboundAccepted, inboundDenied, eventAccepts>>

\* ClaimNextOutbound: atomically claims a ready pending item whose claim is
\* absent, lease-expired, or owned by a dead worker; increments monotonic ClaimSeq.
ClaimNext(w, i) ==
    /\ workerAlive[w]
    /\ status[i] = "pending"
    /\ nextAt[i] <= now
    /\ nextSeq <= MaxSeq
    /\ (claimedAt[i] = -1
        \/ now - claimedAt[i] > LeaseDur
        \/ (claimOwner[i] /= NoWorker /\ ~workerAlive[claimOwner[i]]))
    /\ claimedAt' = [claimedAt EXCEPT ![i] = now]
    /\ claimOwner' = [claimOwner EXCEPT ![i] = w]
    /\ claimSeq' = [claimSeq EXCEPT ![i] = nextSeq]
    /\ nextSeq' = nextSeq + 1
    /\ tokens' = tokens \cup {[worker |-> w, item |-> i, seq |-> nextSeq]}
    /\ liveOwner' = [liveOwner EXCEPT ![i] = w]
    /\ liveSeq' = [liveSeq EXCEPT ![i] = nextSeq]
    /\ UNCHANGED <<now, crashLeft, status, attempts, nextAt, workerAlive,
                   everSent, everDead, staleRejected, seenAt, inboundAccepted,
                   inboundDenied, eventAccepts>>

\* WorkerCrash: crashes a worker while leaving at least one worker alive.
\* Existing tokens held by the crashed worker remain in `tokens` to model delayed zombie calls.
WorkerCrash(w) ==
    /\ crashLeft > 0
    /\ workerAlive[w]
    /\ \E o \in Workers : o /= w /\ workerAlive[o]
    /\ crashLeft' = crashLeft - 1
    /\ workerAlive' = [workerAlive EXCEPT ![w] = FALSE]
    /\ liveOwner' = [i \in Items |-> IF liveOwner[i] = w THEN NoWorker ELSE liveOwner[i]]
    /\ liveSeq' = [i \in Items |-> IF liveOwner[i] = w THEN 0 ELSE liveSeq[i]]
    /\ UNCHANGED <<now, nextSeq, status, attempts, nextAt, claimedAt, claimOwner,
                   claimSeq, tokens, everSent, everDead, staleRejected, seenAt,
                   inboundAccepted, inboundDenied, eventAccepts>>

\* LeaseExpire: explicitly releases an expired live lease so another worker can reclaim.
\* The expired holder's token remains in `tokens` as a stale zombie token.
LeaseExpire(i) ==
    /\ status[i] = "pending"
    /\ claimedAt[i] /= -1
    /\ now - claimedAt[i] > LeaseDur
    /\ liveOwner[i] /= NoWorker
    /\ liveOwner' = [liveOwner EXCEPT ![i] = NoWorker]
    /\ liveSeq' = [liveSeq EXCEPT ![i] = 0]
    /\ UNCHANGED <<now, nextSeq, crashLeft, status, attempts, nextAt, claimedAt,
                   claimOwner, claimSeq, workerAlive, tokens, everSent, everDead,
                   staleRejected, seenAt, inboundAccepted, inboundDenied, eventAccepts>>

\* AckOutboundFenced: succeeds only when status = "pending", claimedAt /= -1,
\* and t.seq = claimSeq[t.item]. Stale or terminal-state attempts are rejected cleanly.
AckFencedToken(t) ==
    LET i == t.item
        s == t.seq
    IN
    IF status[i] = "pending" /\ claimedAt[i] /= -1 /\ claimSeq[i] = s
    THEN /\ status' = [status EXCEPT ![i] = "sent"]
         /\ claimedAt' = [claimedAt EXCEPT ![i] = -1]
         /\ claimOwner' = [claimOwner EXCEPT ![i] = NoWorker]
         /\ everSent' = everSent \cup {i}
         /\ liveOwner' = [liveOwner EXCEPT ![i] = NoWorker]
         /\ liveSeq' = [liveSeq EXCEPT ![i] = 0]
         /\ tokens' = tokens \ {t}
         /\ UNCHANGED <<now, nextSeq, crashLeft, attempts, nextAt, claimSeq,
                        workerAlive, everDead, staleRejected, seenAt,
                        inboundAccepted, inboundDenied, eventAccepts>>
    ELSE /\ staleRejected' = TRUE
         /\ tokens' = tokens \ {t}
         /\ UNCHANGED <<now, nextSeq, crashLeft, status, attempts, nextAt,
                        claimedAt, claimOwner, claimSeq, workerAlive, liveOwner,
                        liveSeq, everSent, everDead, seenAt, inboundAccepted,
                        inboundDenied, eventAccepts>>

AckFenced == \E t \in tokens : AckFencedToken(t)

\* NackOutboundFenced: succeeds only when status = "pending", claimedAt /= -1,
\* and t.seq = claimSeq[t.item]. Stale or terminal-state attempts are rejected cleanly.
\* Exact exponential backoff arithmetic is proved in formal/lean/ChannelSecurityProofs.lean;
\* here a retry schedules nextAt = min(now + 1, MaxTime) (1 abstract tick).
NackFencedToken(t) ==
    LET i == t.item
        s == t.seq
    IN
    IF status[i] = "pending" /\ claimedAt[i] /= -1 /\ claimSeq[i] = s
    THEN LET newAtt == attempts[i] + 1
             newStatus == IF newAtt >= MaxAttempts THEN "dead" ELSE "pending"
             newNextAt == IF newAtt >= MaxAttempts THEN nextAt[i]
                          ELSE IF now + 1 <= MaxTime THEN now + 1 ELSE MaxTime
         IN
         /\ attempts' = [attempts EXCEPT ![i] = newAtt]
         /\ status' = [status EXCEPT ![i] = newStatus]
         /\ claimedAt' = [claimedAt EXCEPT ![i] = -1]
         /\ claimOwner' = [claimOwner EXCEPT ![i] = NoWorker]
         /\ nextAt' = [nextAt EXCEPT ![i] = newNextAt]
         /\ everDead' = IF newStatus = "dead" THEN everDead \cup {i} ELSE everDead
         /\ liveOwner' = [liveOwner EXCEPT ![i] = NoWorker]
         /\ liveSeq' = [liveSeq EXCEPT ![i] = 0]
         /\ tokens' = tokens \ {t}
         /\ UNCHANGED <<now, nextSeq, crashLeft, claimSeq, workerAlive,
                        everSent, staleRejected, seenAt, inboundAccepted,
                        inboundDenied, eventAccepts>>
    ELSE /\ staleRejected' = TRUE
         /\ tokens' = tokens \ {t}
         /\ UNCHANGED <<now, nextSeq, crashLeft, status, attempts, nextAt,
                        claimedAt, claimOwner, claimSeq, workerAlive, liveOwner,
                        liveSeq, everSent, everDead, seenAt, inboundAccepted,
                        inboundDenied, eventAccepts>>

NackFenced == \E t \in tokens : NackFencedToken(t)

\* AdvanceTime: advances abstract clock by 1 tick and prunes SeenEvents strictly
\* older than DedupTTL (matching pruneChannels). Expired leases are explicitly
\* released by LeaseExpire or reclaimed by ClaimNext.
AdvanceTime ==
    /\ now < MaxTime
    /\ LET t == now + 1
       IN
       /\ now' = t
       /\ seenAt' = [e \in Events |->
                        IF seenAt[e] /= -1 /\ t - seenAt[e] > DedupTTL
                        THEN -1 ELSE seenAt[e]]
       /\ UNCHANGED <<nextSeq, crashLeft, status, attempts, nextAt, claimedAt,
                      claimOwner, claimSeq, workerAlive, tokens, liveOwner,
                      liveSeq, everSent, everDead, staleRejected,
                      inboundAccepted, inboundDenied, eventAccepts>>

\* ReceiveInbound: fail-closed allowlist check, then 24h event_id dedup.
ReceiveInbound(s, e) ==
    IF ~RoutePermits(s)
    THEN /\ [sender |-> s, event |-> e] \notin inboundDenied
         /\ inboundDenied' = inboundDenied \cup {[sender |-> s, event |-> e]}
         /\ UNCHANGED <<now, nextSeq, crashLeft, status, attempts, nextAt,
                        claimedAt, claimOwner, claimSeq, workerAlive, tokens,
                        liveOwner, liveSeq, everSent, everDead, staleRejected,
                        seenAt, inboundAccepted, eventAccepts>>
    ELSE IF seenAt[e] /= -1 /\ now - seenAt[e] <= DedupTTL
         THEN /\ UNCHANGED vars
         ELSE /\ seenAt' = [seenAt EXCEPT ![e] = now]
              /\ inboundAccepted' = inboundAccepted \cup {[sender |-> s, event |-> e, ts |-> now]}
              /\ eventAccepts' = [eventAccepts EXCEPT ![e] = eventAccepts[e] + 1]
              /\ UNCHANGED <<now, nextSeq, crashLeft, status, attempts, nextAt,
                             claimedAt, claimOwner, claimSeq, workerAlive, tokens,
                             liveOwner, liveSeq, everSent, everDead, staleRejected,
                             inboundDenied>>

\* Stutter cleanly once all items are terminal and all tokens drained at MaxTime.
Terminating ==
    /\ now = MaxTime
    /\ tokens = {}
    /\ \A i \in Items : status[i] \in {"sent", "dead"}
    /\ UNCHANGED vars

Next ==
    \/ \E i \in Items : Enqueue(i)
    \/ \E w \in Workers, i \in Items : ClaimNext(w, i)
    \/ \E w \in Workers : WorkerCrash(w)
    \/ \E i \in Items : LeaseExpire(i)
    \/ AckFenced
    \/ NackFenced
    \/ AdvanceTime
    \/ \E s \in Senders, e \in Events : ReceiveInbound(s, e)
    \/ Terminating

Fairness ==
    /\ WF_vars(AdvanceTime)
    /\ \A i \in Items :
           /\ WF_vars(\E w \in Workers : ClaimNext(w, i))
           /\ WF_vars(\E t \in tokens :
                  t.item = i /\ t.seq = claimSeq[i] /\ AckFencedToken(t))
           /\ WF_vars(\E t \in tokens :
                  t.item = i /\ t.seq = claimSeq[i] /\ NackFencedToken(t))

Spec == Init /\ [][Next]_vars /\ Fairness

\* ---- Safety Invariants ----

TerminalMonotonicity ==
    /\ \A i \in Items : (i \in everSent) => (status[i] = "sent" /\ i \notin everDead)
    /\ \A i \in Items : (i \in everDead) => (status[i] = "dead" /\ i \notin everSent)

FencedClaimIntegrity ==
    /\ \A i \in Items : claimOwner[i] /= NoWorker =>
           (status[i] = "pending" /\ claimSeq[i] > 0 /\ claimedAt[i] >= 0)
    /\ \A i \in Items : liveOwner[i] /= NoWorker =>
           (status[i] = "pending" /\ claimOwner[i] = liveOwner[i] /\ claimSeq[i] = liveSeq[i])

AttemptsBounded ==
    \A i \in Items : attempts[i] \in 0..MaxAttempts

NoUnauthorizedInbound ==
    \A rec \in inboundAccepted : rec.sender \in AllowedSenders

InboundDedupExact ==
    \A e \in Events :
        LET tsSet == {rec.ts : rec \in {r \in inboundAccepted : r.event = e}}
        IN /\ eventAccepts[e] = Cardinality(tsSet)
           /\ \A t1, t2 \in tsSet :
                  t1 /= t2 => (IF t1 > t2 THEN t1 - t2 > DedupTTL ELSE t2 - t1 > DedupTTL)

\* ---- Liveness Property ----

OutboxEventualResolution ==
    \A i \in Items : [](status[i] = "pending" => <>(status[i] \in {"sent", "dead"}))

====

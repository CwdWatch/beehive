# Worker state ownership and durable input

Status: design for the post-audit rewrite (2026-12-09). Supersedes the lock-based SessionCore.

## Problems this removes

- `internal/daemon` has ~250 `w.Mu` lock sites plus `recoveryMu`, `runnerMu`, engine locks
  (`goalMu`, `wiringMu`, `inboxMu`, `stateMu`, `buildMu`). Lock order is implicit; today's
  deadlocks (GoalStateValue under w.Mu vs executeGoal, progress-note clear under build lock)
  and stale-snapshot races (HandleUpdateSnapshot, compaction Busy/Compacting) all come from it.
- Input durability is split across the recovery journal's queue snapshots, the inbox journal,
  and in-memory lanes. Writes can fail silently, are not fsynced, and are not atomic with the
  in-memory change, so input can be lost or replayed twice across a crash.

## Rule 1: one owner per session

Each worker has one goroutine, the *session loop*, that owns all mutable session state
(today's `SessionCore`, queue lanes, inbox, goal driver state, compaction flags, turn status).

- Every mutation is a command sent to the loop: `loop.Do(ctx, func(s *sessionState) error)`.
  The loop applies commands one at a time. No other goroutine touches `sessionState`.
- After each command the loop publishes an immutable `*SessionSnapshot` through
  `atomic.Pointer`. Every reader (get_state, roster, list, goal status, UI) reads the snapshot;
  readers never block on the loop and never see partial state.
- Long work (model turns, compaction, kernel calls) runs outside the loop. It reports progress
  and results back as commands. A turn holds no lock while it waits on the network.
- Waiting ("until idle", "until created") is a subscription to snapshots, not a lock or poll.
- Before the session is initialized/restored, the loop does not exist; the supervisor queues
  commands for the session file until it is, so nothing can observe an uninitialized session.

## Rule 2: input is durable before it is acknowledged

One append-only log per session, the *mailbox*, replaces the queue snapshots in the recovery
journal and the separate inbox journal.

- Every input (prompt, steer, follow-up, agent message, child notice, bash/heartbeat/scheduled
  fire, goal continuation) gets a unique id at admission and is appended as an `accepted` record.
  The append is fsynced before the sender gets a receipt. Append failure = admission failure,
  reported to the sender; nothing is enqueued in memory.
- Removing input (clear, pause, delete, withdraw) appends a `withdrawn` record (fsynced) first.
- When a turn takes input, its transcript rows carry the input id. Delivery is idempotent: on
  recovery, an `accepted` id that already appears in the transcript is marked `delivered` and not
  replayed; one that does not is replayed exactly once.
- Recovery = read mailbox, subtract withdrawn and delivered ids, rebuild lanes in order.
- Scheduled fires: the cron claim and the mailbox append happen in one loop command, with the
  claim recorded only after the append succeeded, so a fire is neither lost nor doubled.
- The mailbox is compacted (rewritten without settled records) when it grows, atomically
  (write temp, fsync, rename, fsync dir).

## Migration

1. Mailbox in `internal/core` with tests for crash points (kill between append and ack, between
   delivery and marker) using a fault-injecting file.
2. Session loop in `internal/daemon` behind the existing Worker API; move handlers one family at
   a time (queue/input, inbox/messaging, goal, compaction, lifecycle), deleting `w.Mu` uses as
   they move. `go test -race` must stay clean at every step.
3. Delete the recovery-journal queue snapshots, inbox journal, and every lock the loop replaced.

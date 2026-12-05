package daemon

import (
	"encoding/json"
	"os"
	"sync/atomic"
)

const RosterPushDisableEnv = "BEEHIVE_WORKER_DISABLE_ROSTER_PUSH"

var RosterSessionEventTriggers = []string{"turn_start", "turn_end", "agent_end", "rlm_progress_note", "bash_start", "bash_end", "compaction_start", "compaction_end", "auto_retry_start", "auto_retry_end", "tool_execution_start", "tool_execution_end", "message_end", "session_action_update", "session_info_changed", "thinking_level_changed"}

type RosterOutboundFrame struct {
	OutboundType string
	Payload      []byte
}

// FrameTriggersRosterFlush matches session event types and close/replacement tags.
func FrameTriggersRosterFlush(frame RosterOutboundFrame) bool {
	if frame.OutboundType != "session_event" {
		return false
	}
	var envelope struct {
		Type  string `json:"type"`
		Event *struct {
			Type string `json:"type"`
		} `json:"event"`
	}
	if json.Unmarshal(frame.Payload, &envelope) != nil {
		return false
	}
	if envelope.Type == "session_closed" || envelope.Type == "session_replaced" {
		return true
	}
	if envelope.Event == nil {
		return false
	}
	for _, kind := range RosterSessionEventTriggers {
		if envelope.Event.Type == kind {
			return true
		}
	}
	return false
}

// RosterPushQueue bounds queued work to one request while one consumer serializes flushes.
type RosterPushQueue struct {
	pending atomic.Bool
	notify  chan struct{}
}

func DisabledRosterPushQueue() *RosterPushQueue { return &RosterPushQueue{} }
func NewRosterPushQueue() *RosterPushQueue      { return &RosterPushQueue{notify: make(chan struct{}, 1)} }

// SpawnWorkerRosterPushQueue starts the serialized publisher for a worker. Call from
// worker composition with the worker lifetime context; watchers share the returned queue.
func SpawnWorkerRosterPushQueue(worker *Worker, done <-chan struct{}) *RosterPushQueue {
	_, disabled := os.LookupEnv(RosterPushDisableEnv)
	if worker == nil || disabled || worker.Config.Token == "" || worker.Config.SupervisorSocketPath == "" {
		return DisabledRosterPushQueue()
	}
	return spawnRosterPushConsumer(func() error { worker.publishRosterDelta(); return nil }, done)
}

func spawnRosterPushConsumer(publish func() error, done <-chan struct{}) *RosterPushQueue {
	queue := NewRosterPushQueue()
	go func() {
		for queue.Next(done) {
			_ = publish()
		}
	}()
	return queue
}
func (q *RosterPushQueue) Push() {
	if q == nil || q.notify == nil {
		return
	}
	if q.pending.CompareAndSwap(false, true) {
		q.notify <- struct{}{}
	}
}

// Next waits for work and clears the pending bit immediately before the consumer flushes.
func (q *RosterPushQueue) Next(done <-chan struct{}) bool {
	if q == nil || q.notify == nil {
		return false
	}
	select {
	case <-q.notify:
		q.pending.Store(false)
		return true
	case <-done:
		return false
	}
}
func (q *RosterPushQueue) Pending() bool { return q != nil && q.pending.Load() }

// SpawnRunningChildrenWatch enqueues roster updates when the running verdict changes.
// done owns watcher lifecycle; closing it terminates the goroutine.
func SpawnRunningChildrenWatch(children *SupervisorChildSessions, queue *RosterPushQueue, done <-chan struct{}) {
	if children == nil || queue == nil || queue.notify == nil {
		return
	}
	changes := children.SubscribeRunning()
	go func() {
		for {
			select {
			case _, ok := <-changes:
				if !ok {
					return
				}
				queue.Push()
			case <-done:
				return
			}
		}
	}()
}

func rosterFrameSequenceGap(lastSeq, frameSeq uint64) bool {
	return frameSeq > lastSeq && frameSeq-lastSeq > 1
}

// SpawnRosterActivityWatch observes pump frames until done is closed. EventPump drops frames
// when its buffered subscriber is full; a single catch-up flush is enqueued on overflow.
func SpawnRosterActivityWatch(events *EventPump, queue *RosterPushQueue, done <-chan struct{}) {
	if events == nil || queue == nil || queue.notify == nil {
		return
	}
	frames, entrySeq, unsubscribe := events.SubscribeFrom()
	go func() {
		defer unsubscribe()
		lastSeq := entrySeq - 1
		for {
			select {
			case frame := <-frames:
				if rosterFrameSequenceGap(lastSeq, frame.Seq) {
					queue.Push()
				}
				lastSeq = frame.Seq
				if FrameTriggersRosterFlush(RosterOutboundFrame{OutboundType: frame.OutboundType, Payload: frame.Payload}) {
					queue.Push()
				}
			case <-done:
				return
			}
		}
	}()
}

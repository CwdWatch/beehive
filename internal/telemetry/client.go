package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"time"
)

const (
	DefaultBatchSize     = 20
	DefaultFlushInterval = 10 * time.Second
	DefaultQueueCapacity = 256
	DefaultMaxBatchBytes = 30_000
	DefaultMaxAttempts   = 5
	DefaultMaxBackoff    = time.Minute
	DefaultMaxAge        = 24 * time.Hour
)

type RetryPolicy struct {
	MaxAttempts uint32
	MaxBackoff  time.Duration
}

func DefaultRetryPolicy() RetryPolicy {
	return RetryPolicy{MaxAttempts: DefaultMaxAttempts, MaxBackoff: DefaultMaxBackoff}
}

type TelemetryClientConfig struct {
	InstallID      string
	BaseProperties Properties
	BatchSize      int
	FlushInterval  time.Duration
	QueueCapacity  int
	MaxBatchBytes  int
	Retry          RetryPolicy
	Sinks          []TelemetrySink
	Enabled        func() bool
}

func NewTelemetryClientConfig(installID string) TelemetryClientConfig {
	return TelemetryClientConfig{
		InstallID:      installID,
		BaseProperties: NewProperties(),
		BatchSize:      DefaultBatchSize,
		FlushInterval:  DefaultFlushInterval,
		QueueCapacity:  DefaultQueueCapacity,
		MaxBatchBytes:  DefaultMaxBatchBytes,
		Retry:          DefaultRetryPolicy(),
	}
}

type clientCommandKind uint8

const (
	commandTrack clientCommandKind = iota
	commandFlush
	commandShutdown
)

type clientCommand struct {
	kind  clientCommandKind
	event TelemetryEvent
	done  chan struct{}
}

type commandQueue struct {
	mu       sync.Mutex
	commands []clientCommand
	wake     chan struct{}
	closed   bool
}

func newCommandQueue() *commandQueue { return &commandQueue{wake: make(chan struct{}, 1)} }

func (q *commandQueue) push(command clientCommand) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return false
	}
	q.commands = append(q.commands, command)
	select {
	case q.wake <- struct{}{}:
	default:
	}
	return true
}

func (q *commandQueue) receive(timeout time.Duration) (clientCommand, bool) {
	var timer *time.Timer
	var timeoutC <-chan time.Time
	if timeout >= 0 {
		timer = time.NewTimer(timeout)
		timeoutC = timer.C
		defer timer.Stop()
	}
	for {
		q.mu.Lock()
		if len(q.commands) > 0 {
			command := q.commands[0]
			q.commands[0] = clientCommand{}
			q.commands = q.commands[1:]
			q.mu.Unlock()
			return command, true
		}
		closed := q.closed
		q.mu.Unlock()
		if closed {
			return clientCommand{}, false
		}
		select {
		case <-q.wake:
		case <-timeoutC:
			return clientCommand{}, false
		}
	}
}

func (q *commandQueue) closeAndDrain() []clientCommand {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.closed = true
	commands := q.commands
	q.commands = nil
	return commands
}

type TelemetryClient struct {
	cfg            TelemetryClientConfig
	commands       *commandQueue
	dropped        atomic.Uint64
	baseProperties Properties
	installID      string
}

type queueEntry struct {
	event    TelemetryEvent
	attempts uint32
}

type deliveryChannel struct {
	sink        TelemetrySink
	queue       []queueEntry
	nextRetryAt time.Time
}

func NewTelemetryClient(config TelemetryClientConfig) *TelemetryClient {
	if config.BatchSize <= 0 {
		config.BatchSize = DefaultBatchSize
	}
	if config.FlushInterval <= 0 {
		config.FlushInterval = DefaultFlushInterval
	}
	if config.QueueCapacity <= 0 {
		config.QueueCapacity = DefaultQueueCapacity
	}
	if config.MaxBatchBytes <= 0 {
		config.MaxBatchBytes = DefaultMaxBatchBytes
	}
	if config.Retry == (RetryPolicy{}) {
		config.Retry = DefaultRetryPolicy()
	}
	config.BaseProperties = cloneProperties(config.BaseProperties)
	config.Sinks = append([]TelemetrySink(nil), config.Sinks...)
	client := &TelemetryClient{
		cfg:            config,
		commands:       newCommandQueue(),
		baseProperties: cloneProperties(config.BaseProperties),
		installID:      config.InstallID,
	}
	channels := make([]deliveryChannel, len(config.Sinks))
	for i, sink := range config.Sinks {
		channels[i].sink = sink
	}
	go client.run(channels)
	return client
}

func InertTelemetryClient() *TelemetryClient {
	commands := newCommandQueue()
	commands.closeAndDrain()
	return &TelemetryClient{commands: commands, dropped: atomic.Uint64{}, installID: "inert"}
}

// Track stamps and enqueues an event without waiting for delivery.
func (c *TelemetryClient) Track(name string, properties Properties) {
	if c == nil || c.commands == nil {
		return
	}
	merged := cloneProperties(c.baseProperties)
	merged.Merge(cloneProperties(properties))
	if !c.commands.push(clientCommand{kind: commandTrack, event: NewEvent(name, merged)}) {
		c.dropped.Add(1)
	}
}

func (c *TelemetryClient) DroppedCount() uint64 {
	if c == nil {
		return 0
	}
	return c.dropped.Load()
}
func (c *TelemetryClient) InstallID() string {
	if c == nil {
		return ""
	}
	return c.installID
}

// Flush waits until every event queued before this call has had a delivery pass.
func (c *TelemetryClient) Flush(ctx context.Context) error {
	if c == nil || c.commands == nil {
		return nil
	}
	return c.request(ctx, commandFlush)
}

// FlushWithoutWaiting asks the worker to flush events already queued.
func (c *TelemetryClient) FlushWithoutWaiting() {
	if c != nil && c.commands != nil {
		c.commands.push(clientCommand{kind: commandFlush, done: make(chan struct{})})
	}
}

// Shutdown performs one best-effort final drain and stops the worker.
func (c *TelemetryClient) Shutdown(ctx context.Context) error {
	if c == nil || c.commands == nil {
		return nil
	}
	return c.request(ctx, commandShutdown)
}

func (c *TelemetryClient) request(ctx context.Context, kind clientCommandKind) error {
	if ctx == nil {
		ctx = context.Background()
	}
	done := make(chan struct{})
	if !c.commands.push(clientCommand{kind: kind, done: done}) {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *TelemetryClient) run(channels []deliveryChannel) {
	worker := clientWorker{client: c, channels: channels}
	deadline := time.Now().Add(c.cfg.FlushInterval)
	for {
		delay := time.Until(deadline)
		if delay < 0 {
			delay = 0
		}
		command, ok := c.commands.receive(delay)
		if !ok {
			worker.flushPass()
			deadline = time.Now().Add(worker.nextDelay())
			continue
		}
		switch command.kind {
		case commandTrack:
			if worker.dropWhileDisabled() {
				c.dropped.Add(1)
				continue
			}
			worker.enqueue(command.event)
			if worker.readyBatch() {
				worker.flushPass()
				deadline = time.Now().Add(worker.nextDelay())
			}
		case commandFlush:
			worker.flushPass()
			deadline = time.Now().Add(worker.nextDelay())
			close(command.done)
		case commandShutdown:
			worker.flushFinal()
			for _, pending := range c.commands.closeAndDrain() {
				if pending.kind == commandTrack {
					c.dropped.Add(1)
				}
				if pending.done != nil {
					close(pending.done)
				}
			}
			close(command.done)
			return
		}
	}
}

type clientWorker struct {
	client   *TelemetryClient
	channels []deliveryChannel
}

func (w *clientWorker) nextDelay() time.Duration {
	delay := w.client.cfg.FlushInterval
	var maxAttempts uint32
	for i := range w.channels {
		for _, entry := range w.channels[i].queue {
			if entry.attempts > maxAttempts {
				maxAttempts = entry.attempts
			}
		}
	}
	if maxAttempts > 0 {
		backoff := saturatingDurationMultiply(w.client.cfg.FlushInterval, uint64(1)<<minUint32(maxAttempts, 16))
		if backoff > w.client.cfg.Retry.MaxBackoff {
			backoff = w.client.cfg.Retry.MaxBackoff
		}
		if backoff > delay {
			delay = backoff
		}
	}
	return delay
}

func (w *clientWorker) dropWhileDisabled() bool {
	enabled := w.client.cfg.Enabled
	if enabled == nil || enabled() {
		return false
	}
	for i := range w.channels {
		w.client.dropped.Add(uint64(len(w.channels[i].queue)))
		w.channels[i].queue = nil
		w.channels[i].nextRetryAt = time.Time{}
	}
	return true
}

func (w *clientWorker) enqueue(event TelemetryEvent) {
	for i := range w.channels {
		channel := &w.channels[i]
		if len(channel.queue) >= w.client.cfg.QueueCapacity {
			if len(channel.queue) > 0 {
				channel.queue = channel.queue[1:]
			}
			w.client.dropped.Add(1)
		}
		channel.queue = append(channel.queue, queueEntry{event: cloneEvent(event)})
	}
}

func (w *clientWorker) readyBatch() bool {
	now := time.Now()
	for i := range w.channels {
		channel := &w.channels[i]
		if len(channel.queue) >= w.client.cfg.BatchSize && (channel.nextRetryAt.IsZero() || !now.Before(channel.nextRetryAt)) {
			return true
		}
	}
	return false
}

func (w *clientWorker) flushPass() {
	if w.dropWhileDisabled() {
		return
	}
	now := time.Now()
	for i := range w.channels {
		channel := &w.channels[i]
		channel.expire(uint64(now.UnixMilli()), w.client.cfg.Retry.MaxAttempts, &w.client.dropped)
		if !channel.nextRetryAt.IsZero() && now.Before(channel.nextRetryAt) {
			continue
		}
		channel.nextRetryAt = time.Time{}
		var retryAfter uint32
		for len(channel.queue) > 0 {
			take := batchLength(channel.queue, w.client.cfg.BatchSize, w.client.cfg.MaxBatchBytes)
			entries := append([]queueEntry(nil), channel.queue[:take]...)
			channel.queue = channel.queue[take:]
			events := make([]TelemetryEvent, len(entries))
			for i := range entries {
				events[i] = cloneEvent(entries[i].event)
				Sanitize(events[i].Name, events[i].Properties)
			}
			if !w.send(channel.sink, events) {
				for i := len(entries) - 1; i >= 0; i-- {
					entries[i].attempts++
					channel.queue = append(channel.queue, queueEntry{})
					copy(channel.queue[1:], channel.queue[:len(channel.queue)-1])
					channel.queue[0] = entries[i]
					if entries[i].attempts > retryAfter {
						retryAfter = entries[i].attempts
					}
				}
				break
			}
		}
		if retryAfter > 0 {
			channel.nextRetryAt = time.Now().Add(w.retryBackoff(retryAfter))
		}
	}
}

func (w *clientWorker) flushFinal() {
	if w.dropWhileDisabled() {
		return
	}
	for i := range w.channels {
		channel := &w.channels[i]
		for len(channel.queue) > 0 {
			take := batchLength(channel.queue, w.client.cfg.BatchSize, w.client.cfg.MaxBatchBytes)
			entries := channel.queue[:take]
			events := make([]TelemetryEvent, len(entries))
			for i := range entries {
				events[i] = cloneEvent(entries[i].event)
				Sanitize(events[i].Name, events[i].Properties)
			}
			channel.queue = channel.queue[take:]
			w.send(channel.sink, events)
		}
	}
}

func (w *clientWorker) send(sink TelemetrySink, events []TelemetryEvent) bool {
	outcome, err := sink.Send(context.Background(), w.client.installID, events)
	return err == nil && outcome.Dropped == 0
}

func (w *clientWorker) retryBackoff(attempts uint32) time.Duration {
	delay := saturatingDurationMultiply(w.client.cfg.FlushInterval, uint64(1)<<minUint32(attempts, 16))
	if delay > w.client.cfg.Retry.MaxBackoff {
		delay = w.client.cfg.Retry.MaxBackoff
	}
	return delay
}

func (channel *deliveryChannel) expire(nowMS uint64, maxAttempts uint32, dropped *atomic.Uint64) {
	kept := channel.queue[:0]
	for _, entry := range channel.queue {
		age := nowMS - entry.event.TimestampMS
		if nowMS < entry.event.TimestampMS {
			age = 0
		}
		if entry.attempts >= maxAttempts || age >= uint64(DefaultMaxAge/time.Millisecond) {
			dropped.Add(1)
			continue
		}
		kept = append(kept, entry)
	}
	channel.queue = kept
}

func batchLength(queue []queueEntry, batchSize, maxBytes int) int {
	take, totalBytes := 0, 0
	for _, entry := range queue {
		if take >= batchSize {
			break
		}
		size := wireSizeEstimate(entry.event)
		if take > 0 && totalBytes+size > maxBytes {
			break
		}
		totalBytes += size
		take++
	}
	return take
}

func wireSizeEstimate(event TelemetryEvent) int {
	value := struct {
		ID         string     `json:"id"`
		Name       string     `json:"name"`
		Timestamp  string     `json:"timestamp"`
		Properties Properties `json:"properties"`
	}{event.ID, event.Name, event.TimestampISO8601(), event.Properties.object()}
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return 0
	}
	return encoded.Len() - 1
}

func cloneEvent(event TelemetryEvent) TelemetryEvent {
	event.Properties = cloneProperties(event.Properties)
	return event
}

func cloneProperties(properties Properties) Properties {
	cloned := make(Properties, len(properties))
	for key, value := range properties {
		if isPrimitive(value) {
			cloned[key] = value
		} else if nested, ok := value.(Properties); ok {
			cloned[key] = cloneProperties(nested)
		}
	}
	return cloned
}

func cloneProperty(value any) any {
	switch object := value.(type) {
	case Properties:
		return cloneProperties(object)
	case map[string]any:
		cloned := make(map[string]any, len(object))
		for key, value := range object {
			cloned[key] = cloneProperty(value)
		}
		return cloned
	default:
		return value
	}
}

func saturatingDurationMultiply(duration time.Duration, multiplier uint64) time.Duration {
	if duration <= 0 || multiplier == 0 {
		return 0
	}
	if uint64(duration) > uint64(1<<63-1)/multiplier {
		return time.Duration(1<<63 - 1)
	}
	return time.Duration(uint64(duration) * multiplier)
}
func minUint32(value, maximum uint32) uint32 {
	if value < maximum {
		return value
	}
	return maximum
}

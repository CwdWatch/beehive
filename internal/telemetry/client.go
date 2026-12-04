package telemetry

import (
	"context"
	"sync"
	"time"
)

const DefaultBatchSize = 20
const DefaultQueueCapacity = 256

type TelemetryClientConfig struct {
	InstallID      string
	BaseProperties Properties
	BatchSize      int
	FlushInterval  time.Duration
	QueueCapacity  int
	MaxBatchBytes  int
	Sinks          []TelemetrySink
	Enabled        func() bool
}
type TelemetryClient struct {
	cfg     TelemetryClientConfig
	queue   chan TelemetryEvent
	stop    chan struct{}
	done    chan struct{}
	once    sync.Once
	mu      sync.Mutex
	dropped uint64
}

func NewTelemetryClient(config TelemetryClientConfig) *TelemetryClient {
	if config.BatchSize <= 0 {
		config.BatchSize = DefaultBatchSize
	}
	if config.QueueCapacity <= 0 {
		config.QueueCapacity = DefaultQueueCapacity
	}
	if config.FlushInterval <= 0 {
		config.FlushInterval = 10 * time.Second
	}
	c := &TelemetryClient{cfg: config, queue: make(chan TelemetryEvent, config.QueueCapacity), stop: make(chan struct{}), done: make(chan struct{})}
	go c.run()
	return c
}
func InertTelemetryClient() *TelemetryClient {
	c := &TelemetryClient{queue: make(chan TelemetryEvent), stop: make(chan struct{}), done: make(chan struct{})}
	close(c.done)
	return c
}
func (c *TelemetryClient) Track(name string, p Properties) {
	if c == nil || c.done == nil {
		return
	}
	if c.cfg.Enabled != nil && !c.cfg.Enabled() {
		return
	}
	base := Properties{}
	for k, v := range c.cfg.BaseProperties {
		base[k] = v
	}
	base.Merge(p)
	event := NewEvent(name, base)
	select {
	case c.queue <- event:
	default:
		c.mu.Lock()
		c.dropped++
		c.mu.Unlock()
	}
}
func (c *TelemetryClient) DroppedCount() uint64            { c.mu.Lock(); defer c.mu.Unlock(); return c.dropped }
func (c *TelemetryClient) InstallID() string               { return c.cfg.InstallID }
func (c *TelemetryClient) Flush(ctx context.Context) error { return c.drain(ctx) }
func (c *TelemetryClient) Shutdown(ctx context.Context) error {
	c.once.Do(func() { close(c.stop) })
	select {
	case <-c.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (c *TelemetryClient) run() {
	defer close(c.done)
	ticker := time.NewTicker(c.cfg.FlushInterval)
	defer ticker.Stop()
	batch := make([]TelemetryEvent, 0, c.cfg.BatchSize)
	for {
		select {
		case e := <-c.queue:
			batch = append(batch, e)
			if len(batch) >= c.cfg.BatchSize {
				c.send(batch)
				batch = batch[:0]
			}
		case <-ticker.C:
			if len(batch) > 0 {
				c.send(batch)
				batch = batch[:0]
			}
		case <-c.stop:
			for {
				select {
				case e := <-c.queue:
					batch = append(batch, e)
				default:
					if len(batch) > 0 {
						c.send(batch)
					}
					return
				}
			}
		}
	}
}
func (c *TelemetryClient) send(events []TelemetryEvent) {
	for _, s := range c.cfg.Sinks {
		_, _ = s.Send(context.Background(), events)
	}
}
func (c *TelemetryClient) drain(ctx context.Context) error {
	batch := make([]TelemetryEvent, 0, c.cfg.BatchSize)
	for len(batch) < c.cfg.BatchSize {
		select {
		case e := <-c.queue:
			batch = append(batch, e)
		default:
			if len(batch) > 0 {
				c.send(batch)
			}
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	c.send(batch)
	return nil
}

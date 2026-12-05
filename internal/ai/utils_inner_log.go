package ai

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sync"
	"time"
)

type LogLevel string

const (
	LogDebug LogLevel = "debug"
	LogInfo  LogLevel = "info"
	LogWarn  LogLevel = "warn"
	LogError LogLevel = "error"
)

type LogEntry struct {
	Ts        string         `json:"ts"`
	Level     LogLevel       `json:"level"`
	Component string         `json:"component"`
	Msg       string         `json:"msg"`
	Fields    map[string]any `json:"-"`
}
type LogSink func(LogEntry)

var logSink struct {
	sync.RWMutex
	sink LogSink
}

func SetLogSink(next LogSink) { logSink.Lock(); logSink.sink = next; logSink.Unlock() }
func InstallStderrLogSink() {
	SetLogSink(func(entry LogEntry) {
		values := map[string]any{"ts": entry.Ts, "level": entry.Level, "component": entry.Component, "msg": entry.Msg}
		for k, v := range entry.Fields {
			values[k] = v
		}
		line, err := json.Marshal(values)
		if err == nil {
			_, _ = fmt.Fprintln(os.Stderr, string(line))
		}
	})
}
func emitLog(level LogLevel, component, msg string, fields map[string]any) {
	entry := LogEntry{Ts: isoTimestamp(), Level: level, Component: component, Msg: msg, Fields: fields}
	logSink.RLock()
	sink := logSink.sink
	logSink.RUnlock()
	if sink != nil {
		func() { defer func() { _ = recover() }(); sink(entry) }()
	}
}
func isoTimestamp() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000Z") }

type Logger struct{ component string }

func (l Logger) Debug(msg string, fields map[string]any) { emitLog(LogDebug, l.component, msg, fields) }
func (l Logger) Info(msg string, fields map[string]any)  { emitLog(LogInfo, l.component, msg, fields) }
func (l Logger) Warn(msg string, fields map[string]any)  { emitLog(LogWarn, l.component, msg, fields) }
func (l Logger) Error(msg string, fields map[string]any) { emitLog(LogError, l.component, msg, fields) }
func GetLogger(component string) Logger                  { return Logger{component: component} }
func getLogger(component string) Logger                  { return GetLogger(component) }
func isoTimestampFromWriter(w io.Writer) string          { _ = w; return isoTimestamp() }

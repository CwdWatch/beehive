package ai

import (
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

func (l Logger) Error(msg string, fields map[string]any) { emitLog(LogError, l.component, msg, fields) }
func GetLogger(component string) Logger                  { return Logger{component: component} }

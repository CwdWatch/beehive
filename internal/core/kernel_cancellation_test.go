package core

import (
	"testing"
	"time"
)

func TestAbortSignalAlreadyAbortedAndAny(t *testing.T) {
	already := AbortedSignal()
	if !already.IsAborted() {
		t.Fatal("aborted signal not canceled")
	}
	a := NewAbortSignal()
	b := AnyAbortSignal([]*AbortSignal{a})
	if b.IsAborted() {
		t.Fatal("merged signal started canceled")
	}
	a.Abort()
	select {
	case <-b.Cancelled():
	case <-time.After(time.Second):
		t.Fatal("merged signal did not cancel")
	}
}

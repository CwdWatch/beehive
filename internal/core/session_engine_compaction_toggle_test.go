package core

import (
	"sync"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

func TestAutoCompactionToggleConcurrentThresholdChecks(t *testing.T) {
	session := &AgentSession{}
	var workers sync.WaitGroup
	workers.Add(2)
	go func() {
		defer workers.Done()
		for i := 0; i < 1000; i++ {
			session.SetAutoCompactionEnabled(i%2 == 0)
		}
	}()
	go func() {
		defer workers.Done()
		for i := 0; i < 1000; i++ {
			session.CheckAutoCompaction(nil, types.Model{}, agent.ThinkingLevel(""))
		}
	}()
	workers.Wait()
}

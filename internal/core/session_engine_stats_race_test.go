package core

import (
	"context"
	"sync"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
)

func TestStreamChainStatsConcurrentHistoryUpdate(t *testing.T) {
	stream := func(context.Context, agent.Model, agent.LlmContext, agent.StreamRequestOptions) (agent.ModelStream, error) {
		return nil, nil
	}
	chain, _ := buildStreamChain(&SessionEngineConfig{}, SettingsSnapshot{}, stream, nil)
	result := &agent.ToolResultMessage{ToolCallID: "one", Content: []agent.ToolResultContent{agent.ToolResultText("output")}}
	history := []agent.AgentMessage{{Role: "toolResult", ToolResult: result}}
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < 1000; i++ {
			chain.Accounting.HistoryChanged(history)
		}
	}()
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < 1000; i++ {
			_, _ = chain.StreamFn(context.Background(), agent.Model{}, agent.LlmContext{}, agent.StreamRequestOptions{})
		}
	}()
	close(start)
	wg.Wait()
}

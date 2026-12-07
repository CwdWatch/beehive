package daemon

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
)

func TestScriptedEnginePromptReplaysToolLifecycle(t *testing.T) {
	e, err := NewScriptedEngine(json.RawMessage(`{"responses":[{"text":"done","toolCalls":[{"toolCallId":"c1","toolName":"bash","args":{"cmd":"pwd"},"result":"/tmp"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	err = e.RunPrompt(context.Background(), PromptRequest{Message: "inspect", Batch: []PromptBatchRow{{Text: "also"}}}, func(event EngineEvent) bool {
		kinds = append(kinds, event.Type)
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"user_message", "user_message", "assistant_update", "assistant_message", "tool_execution_start", "tool_execution_end", "tool_result_message", "turn_end", "agent_end"}
	if !reflect.DeepEqual(kinds, want) {
		t.Fatalf("events %v; want %v", kinds, want)
	}
}

func TestScriptedEngineSideQuestionRetriesAndReplays(t *testing.T) {
	e, err := NewScriptedEngine(json.RawMessage(`{"sideQuestion":{"responses":[{"error":"busy"},{"text":"answer"}],"retry":{"enabled":true,"maxRetries":1,"baseDelayMs":0}}}`))
	if err != nil {
		t.Fatal(err)
	}
	var streamed []string
	answer, err := e.RunSideQuestion(context.Background(), SideQuestionRequest{ID: "q", Question: "why?"}, func(delta string) bool {
		streamed = append(streamed, delta)
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	if answer != "answer" || !reflect.DeepEqual(streamed, []string{"answer"}) {
		t.Fatalf("answer %q, streamed %v", answer, streamed)
	}
}

func TestScriptedEngineReplaysCompactionAndBranchSummary(t *testing.T) {
	e, err := NewScriptedEngine(json.RawMessage(`{"compaction":{"responses":[{"summary":"compact","tokensBefore":32}]},"branchSummary":{"responses":[{"summary":"branch"}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	compacted, err := e.RunCompaction(context.Background(), CompactionRequest{})
	if err != nil || compacted.Kind != "compacted" || compacted.Run == nil {
		t.Fatalf("outcome %#v, err %v", compacted, err)
	}
	branch := e.RunBranchSummary(context.Background(), BranchSummaryRequest{})
	if branch.Kind != "complete" || branch.Run == nil || branch.Run.Summary != "branch" {
		t.Fatalf("branch %#v", branch)
	}
}

func TestScriptedEngineExposesGoalAndModelFixtures(t *testing.T) {
	e, err := NewScriptedEngine(json.RawMessage(`{"goal":{"status":"active","objective":"finish","message":"continue"},"model":{"id":"model-1","provider":"openai"}}`))
	if err != nil {
		t.Fatal(err)
	}
	continuation, err := e.MintPostCompactionGoalContinuation(context.Background())
	if err != nil || continuation == nil {
		t.Fatalf("continuation %#v, err %v", continuation, err)
	}
	if continuation.Request.Message != "continue" || continuation.Request.Source != "user" {
		t.Fatalf("request %#v", continuation.Request)
	}
	var custom struct {
		Details map[string]json.RawMessage `json:"details"`
	}
	if err := json.Unmarshal(continuation.Request.CustomMessage, &custom); err != nil {
		t.Fatal(err)
	}
	if string(custom.Details["objective"]) != `"finish"` {
		t.Fatalf("details %s", continuation.Request.CustomMessage)
	}
	metadata, ok := e.ModelMetadata().(json.RawMessage)
	if !ok {
		t.Fatalf("metadata %v", e.ModelMetadata())
	}
	var model struct {
		ID       string `json:"id"`
		Provider string `json:"provider"`
	}
	if err := json.Unmarshal(metadata, &model); err != nil {
		t.Fatal(err)
	}
	if model.ID != "model-1" || model.Provider != "openai" {
		t.Fatalf("metadata %s", metadata)
	}
}

func TestScriptedEngineProjectsMessagesThroughWorker(t *testing.T) {
	e, err := NewScriptedEngine(json.RawMessage(`{"responses":[{"text":"done","toolCalls":[{"toolCallId":"c1","toolName":"bash","args":{},"result":"ok"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorker(WorkerConfig{ActiveSessionID: "scripted"}, e)
	events := w.Events.Subscribe()
	sink := newWorkerTurnEventSink(w, nil, LaneSteering)
	defer sink.coalescer.Close()
	if err := e.RunPrompt(context.Background(), PromptRequest{Message: "hello", Batch: []PromptBatchRow{{Text: "also"}}}, sink.Emit); err != nil {
		t.Fatal(err)
	}
	var got []string
	for {
		select {
		case frame := <-events:
			var envelope struct {
				Event struct {
					Type    string `json:"type"`
					Message struct {
						Role    string          `json:"role"`
						Content json.RawMessage `json:"content"`
					} `json:"message"`
				} `json:"event"`
			}
			if err := json.Unmarshal(frame.Payload, &envelope); err != nil {
				t.Fatal(err)
			}
			if envelope.Event.Type == "message_end" {
				got = append(got, envelope.Event.Message.Role)
			}
		default:
			want := []string{"user", "user", "assistant", "toolResult"}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("projected roles %v; want %v", got, want)
			}
			return
		}
	}
}

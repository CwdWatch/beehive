package daemon

import (
	"encoding/json"
)

func sideQuestionField(fields map[string]json.RawMessage, key string) string {
	var value string
	_ = json.Unmarshal(fields[key], &value)
	return value
}

// HandleSideQuestionStart acknowledges admission before streaming side-question events.
func (w *Worker) HandleSideQuestionStart(payload json.RawMessage) DaemonResponse {
	const command = "start_side_question"
	fail := func(text string) DaemonResponse { return responseFailure(nil, command, text, nil) }
	var fields map[string]json.RawMessage
	if json.Unmarshal(payload, &fields) != nil {
		return fail("Invalid payload")
	}
	id := sideQuestionField(fields, "sideQuestionId")
	if id == "" {
		return fail("Side question id is required")
	}
	question := sideQuestionField(fields, "question")
	if question == "" {
		return fail("Question cannot be empty")
	}
	client := sideQuestionField(fields, "clientId")
	if raw, ok := fields["clientId"]; !ok || string(raw) == "null" || json.Unmarshal(raw, new(string)) != nil {
		client = "anonymous"
	}
	var previous []SideQuestionTurn
	var rawTurns []json.RawMessage
	if json.Unmarshal(fields["previousTurns"], &rawTurns) == nil {
		for _, raw := range rawTurns {
			var turn SideQuestionTurn
			if json.Unmarshal(raw, &turn) == nil {
				previous = append(previous, turn)
			}
		}
	}
	if w == nil || w.Engine == nil || w.Events == nil {
		return fail("Session is not available")
	}
	ctx, err := w.sideQuestions.StartWithError(id, client, w.Config.ActiveSessionID)
	if err != nil {
		return fail(err.Error())
	}
	go func() {
		request := SideQuestionRequest{ID: id, Question: question}
		w.emitSideQuestion(request, "", SideQuestionStatusRunning, nil)
		engineRequest := request
		engineRequest.PreviousTurns = previous
		answer, err := w.Engine.RunSideQuestion(ctx, engineRequest, func(answer string) bool {
			return w.emitSideQuestion(request, answer, SideQuestionStatusRunning, nil)
		})
		status := SideQuestionStatusComplete
		var errorMessage *string
		if err != nil {
			if ctx.Err() != nil {
				status = SideQuestionStatusCancelled
			} else {
				status = SideQuestionStatusError
				text := err.Error()
				errorMessage = &text
			}
		}
		w.emitSideQuestion(request, answer, status, errorMessage)
		w.sideQuestions.Finish(id)
	}()
	return responseSuccess(nil, command, nil)
}

// HandleSideQuestionAbort lets only the owning client cancel a run.
func (w *Worker) HandleSideQuestionAbort(payload json.RawMessage) DaemonResponse {
	const command = "abort_side_question"
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(payload, &fields)
	id := sideQuestionField(fields, "sideQuestionId")
	client := sideQuestionField(fields, "clientId")
	if raw, ok := fields["clientId"]; !ok || string(raw) == "null" || json.Unmarshal(raw, new(string)) != nil {
		client = "anonymous"
	}
	aborted := false
	if w != nil {
		aborted = w.sideQuestions.Abort(id, client)
	}
	return responseSuccess(nil, command, map[string]any{"aborted": aborted})
}

func (w *Worker) emitSideQuestion(request SideQuestionRequest, answer, status string, errorMessage *string) bool {
	if w == nil || w.Events == nil {
		return false
	}
	payload, err := json.Marshal(map[string]any{"type": "side_question_event", "activeSessionId": w.Config.ActiveSessionID, "event": SideQuestionEventValue(request, answer, status, errorMessage)})
	if err != nil {
		return false
	}
	w.Events.Send(SideQuestionEventFrame(payload))
	return true
}

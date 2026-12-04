package core

const sideQuestionInstruction = "The user asked this via `/btw` — a temporary side thread cloned from the main conversation to answer a question without interrupting the main work. Tools (including `python_repl`) are deactivated in this side thread and return an error if called; answer using only the conversation context above. The user may send follow-up side questions. Nothing here is added to the main session, so don't start or plan main-session work from this thread."

func SideQuestionPrompt(question string, isFirstTurn bool) string {
	body := question
	if isFirstTurn {
		body = sideQuestionInstruction + "\n\n" + question
	}
	return "<side_question>\n" + body + "\n</side_question>"
}

type SideQuestionTurn struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
}
type SideQuestionStatus string

const (
	SideQuestionComplete  SideQuestionStatus = "complete"
	SideQuestionCancelled SideQuestionStatus = "cancelled"
	SideQuestionError     SideQuestionStatus = "error"
)

type SideQuestionResult struct {
	Status       SideQuestionStatus `json:"status"`
	Answer       string             `json:"answer"`
	ErrorMessage *string            `json:"errorMessage,omitempty"`
	Usage        any                `json:"usage,omitempty"`
}

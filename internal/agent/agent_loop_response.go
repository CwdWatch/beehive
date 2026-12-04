package agent

func TerminalAssistantMessage(event AssistantMessageEvent) *AssistantMessage {
	return event.TerminalMessage()
}
func IsAssistantDelta(event AssistantMessageEvent) bool { return event.IsDelta() }

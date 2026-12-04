package ai

type GoogleThinking struct {
	Enabled      bool
	BudgetTokens *int64
	Level        *GoogleThinkingLevel
}
type GoogleToolChoice uint8

const (
	GoogleToolChoiceAuto GoogleToolChoice = iota
	GoogleToolChoiceNone
	GoogleToolChoiceAny
)

func (c GoogleToolChoice) String() string {
	switch c {
	case GoogleToolChoiceAuto:
		return "AUTO"
	case GoogleToolChoiceNone:
		return "NONE"
	case GoogleToolChoiceAny:
		return "ANY"
	}
	return ""
}

type GoogleOptions struct {
	Base       StreamOptions
	ToolChoice *GoogleToolChoice
	Thinking   *GoogleThinking
}

func GoogleOptionsFromBase(base StreamOptions) GoogleOptions { return GoogleOptions{Base: base} }

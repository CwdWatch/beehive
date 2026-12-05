package core

import (
	"context"
	"errors"
	"fmt"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

// isBusySlotRefusal distinguishes the run-slot race from failures after a run
// has actually started. Only the former may be retried on a queue.
func isBusySlotRefusal(err error) bool {
	var busy *agent.AgentContinueError
	return errors.As(err, &busy) && busy.Code == agent.AgentContinueBusy
}

// Prompt submits text after recognizing session commands and normalizing the
// prompt through the session's configured skill/template pipeline.
func (s *AgentSession) Prompt(ctx context.Context, text string, options PromptOptions) (PromptOutcome, error) {
	return s.PromptWithImages(ctx, text, nil, options)
}

// PromptInjectedMessage admits a custom transcript message as the sole prompt
// representation; it is not parsed or template-expanded.
func (s *AgentSession) PromptInjectedMessage(ctx context.Context, message *CustomMessage) (PromptOutcome, error) {
	state := s.Agent.State()
	if state.IsStreaming {
		return PromptOutcome{}, agent.BusyContinueError("Agent is already processing. Specify streamingBehavior ('steer' or 'followUp') to queue the message.")
	}
	prompt := make([]AgentMessage, 0)
	digest, err := s.PendingDigestPromptRow()
	if err != nil {
		return PromptOutcome{}, err
	}
	if digest != nil {
		prompt = append(prompt, *digest)
	}
	rows := s.TakeNextTurnRowsRaw()
	for _, row := range rows {
		if converted, ok := SessionMessageToLoop(SessionAgentMessage{Custom: row}); ok {
			prompt = append(prompt, converted)
		}
	}
	custom, ok := SessionMessageToLoop(SessionAgentMessage{Custom: *message})
	if !ok {
		return PromptOutcome{}, fmt.Errorf("injected custom message conversion failed")
	}
	if err := s.ApplyImageModelRouting(nil, nil); err != nil {
		return PromptOutcome{}, err
	}
	prompt = append(prompt, custom)
	if err := s.Agent.Prompt(ctx, agent.AgentPromptInput{Messages: prompt}); err != nil {
		if isBusySlotRefusal(err) {
			if digest != nil {
				s.RearmDigestPending()
			}
			for _, row := range rows {
				s.QueueNextTurnRow(row)
			}
		}
		return PromptOutcome{}, err
	}
	return PromptOutcome{Kind: PromptOutcomePrompt}, nil
}

// PromptInjectedMessageWithBehavior queues an injected row when a turn is busy
// and otherwise admits it as an ordinary turn prompt.
func (s *AgentSession) PromptInjectedMessageWithBehavior(ctx context.Context, message *CustomMessage, behavior StreamingBehavior) (PromptOutcome, error) {
	queue := func() error {
		row, ok := SessionMessageToLoop(SessionAgentMessage{Custom: *message})
		if !ok {
			return fmt.Errorf("injected custom message conversion failed")
		}
		if behavior == StreamingSteer {
			s.Agent.Steer(agent.AgentMessageBatch{Messages: []agent.AgentMessage{row}})
			return nil
		}
		s.Agent.FollowUp(agent.AgentMessageBatch{Messages: []agent.AgentMessage{row}})
		return nil
	}
	state := s.Agent.State()
	if state.IsStreaming || s.Agent.HasActiveRun() {
		if err := queue(); err != nil {
			return PromptOutcome{}, err
		}
		return PromptOutcome{Kind: PromptOutcomeQueued}, nil
	}
	outcome, err := s.PromptInjectedMessage(ctx, message)
	if err == nil {
		return outcome, nil
	}
	if isBusySlotRefusal(err) {
		if qerr := queue(); qerr != nil {
			return PromptOutcome{}, qerr
		}
		return PromptOutcome{Kind: PromptOutcomeQueued}, nil
	}
	return PromptOutcome{}, err
}

func (s *AgentSession) normalizedBatchRows(rows []PromptBatchRow, expand bool) []AgentMessage {
	result := make([]AgentMessage, 0, len(rows))
	for _, row := range rows {
		text := row.Text
		if expand {
			expanded, _ := ExpandSkillCommand(text, s.Skills)
			text = ExpandPromptTemplate(expanded, s.PromptTemplates)
		}
		result = append(result, UserPromptMessage(text, row.Images))
	}
	return result
}

// ClassifySessionCommand recognizes session commands without admitting a turn.
func (s *AgentSession) ClassifySessionCommand(text string) *SessionSlashCommand {
	normalized := ExpandPromptTemplate(text, s.PromptTemplates)
	command, ok := ParseSessionCommand(normalized, s.SlashCommands)
	if !ok {
		return nil
	}
	return &command
}

// PromptWithImagesContext admits a prompt while preserving request cancellation.
func (s *AgentSession) PromptWithImagesContext(ctx context.Context, text string, images []ImageContent, options PromptOptions) (PromptOutcome, error) {
	return s.PromptWithImages(ctx, text, images, options)
}

// PromptWithImages admits a normalized prompt and its co-delivered batch as one
// unit, preserving the complete delivery when busy or when admission races.
func (s *AgentSession) PromptWithImages(ctx context.Context, text string, images []ImageContent, options PromptOptions) (PromptOutcome, error) {
	if err := ctx.Err(); err != nil {
		return PromptOutcome{}, err
	}
	expand := true
	if options.ExpandPromptTemplates != nil {
		expand = *options.ExpandPromptTemplates
	}
	normalized, usedSkills := text, []Skill(nil)
	if expand {
		normalized, usedSkills = ExpandSkillCommand(text, s.Skills)
		normalized = ExpandPromptTemplate(normalized, s.PromptTemplates)
	}
	if command, ok := ParseSessionCommand(normalized, s.SlashCommands); ok {
		return PromptOutcome{Kind: PromptOutcomeSessionCommand, SessionCommand: &command}, nil
	}
	state := s.Agent.State()
	busy := state.IsStreaming || s.Agent.HasActiveRun()
	skillUsed := len(usedSkills) > 0 || types.ParseSkillBlock(normalized) != nil
	if skillUsed && s.SkillTelemetry != nil {
		s.SkillTelemetry.NoteSkillUsed()
	}
	if busy && options.StreamingBehavior == nil {
		return PromptOutcome{}, agent.BusyContinueError("Agent is already processing. Specify streamingBehavior ('steer' or 'followUp') to queue the message.")
	}
	if busy {
		if !state.IsStreaming {
			if err := s.ApplyImageModelRouting(images, options.Batch); err != nil {
				return PromptOutcome{}, err
			}
		}
		batch := []AgentMessage{UserPromptMessage(normalized, images)}
		batch = append(batch, s.normalizedBatchRows(options.Batch, expand)...)
		if *options.StreamingBehavior == StreamingSteer {
			s.Agent.Steer(agent.AgentMessageBatch{Messages: batch})
			return PromptOutcome{Kind: PromptOutcomeQueued}, nil
		}
		s.Agent.FollowUp(agent.AgentMessageBatch{Messages: batch})
		return PromptOutcome{Kind: PromptOutcomeQueued}, nil
	}
	if err := s.ApplyImageModelRouting(images, options.Batch); err != nil {
		return PromptOutcome{}, err
	}
	aux := make([]AgentMessage, 0)
	digest, err := s.PendingDigestPromptRow()
	if err != nil {
		return PromptOutcome{}, err
	}
	if digest != nil {
		aux = append(aux, *digest)
	}
	aux = append(aux, s.TakeNextTurnRows()...)
	prompt := append([]AgentMessage(nil), aux...)
	prompt = append(prompt, UserPromptMessage(normalized, images))
	prompt = append(prompt, s.normalizedBatchRows(options.Batch, expand)...)
	input := agent.AgentPromptInput{Messages: prompt}
	if options.ReturnAfterAccepted {
		err = s.Agent.PromptUntilAccepted(ctx, input)
	} else {
		err = s.Agent.Prompt(ctx, input)
	}
	if err != nil {
		if isBusySlotRefusal(err) && options.StreamingBehavior != nil {
			batch := append([]AgentMessage(nil), aux...)
			batch = append(batch, UserPromptMessage(normalized, images))
			batch = append(batch, s.normalizedBatchRows(options.Batch, expand)...)
			if *options.StreamingBehavior == StreamingSteer {
				s.Agent.Steer(agent.AgentMessageBatch{Messages: batch})
				return PromptOutcome{Kind: PromptOutcomeQueued}, nil
			}
			s.Agent.FollowUp(agent.AgentMessageBatch{Messages: batch})
			return PromptOutcome{Kind: PromptOutcomeQueued}, nil
		}
		if !s.Agent.State().IsStreaming && s.ImageModelRouter != nil {
			s.ImageModelRouter.SwapTarget(nil)
			s.Agent.SetModelOverride(nil)
		}
		return PromptOutcome{}, err
	}
	return PromptOutcome{Kind: PromptOutcomePrompt}, nil
}

// QueueNextTurnRow appends a custom row ahead of the next prompt.
func (s *AgentSession) QueueNextTurnRow(row CustomMessage) {
	s.PendingNextTurnRows.Append(row)
}

// AdoptNextTurnRows joins a boot mailbox to this session, with preexisting
// shared rows before rows queued during construction.
func (s *AgentSession) AdoptNextTurnRows(shared *CustomMessageMailbox) {
	own := s.PendingNextTurnRows.Drain()
	shared.AppendMany(own)
	s.PendingNextTurnRows = shared
}

// TakeNextTurnRowsRaw drains rows without conversion, for lossless race retry.
func (s *AgentSession) TakeNextTurnRowsRaw() []CustomMessage { return s.PendingNextTurnRows.Drain() }

// TakeNextTurnRows drains and converts the rows to loop messages.
func (s *AgentSession) TakeNextTurnRows() []AgentMessage {
	rows := s.PendingNextTurnRows.Drain()
	out := make([]AgentMessage, 0, len(rows))
	for _, row := range rows {
		if message, ok := SessionMessageToLoop(SessionAgentMessage{Custom: row}); ok {
			out = append(out, message)
		}
	}
	return out
}

package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/ai"
)

type KernelPythonSkill struct {
	Name          string `json:"name"`
	ImportName    string `json:"importName"`
	PackagePath   string `json:"packagePath"`
	PyprojectPath string `json:"pyprojectPath"`
}

type RlmWiring struct {
	ModelRegistry    *ModelRegistry
	SubagentHost     RlmSubagentHost
	UsageStore       RlmChildUsageStore
	ProgressNoteEmit RlmProgressNoteEmit
	Inbox            *SessionInbox
}

type KernelCronBinding struct {
	ActiveSessionID string
	SessionID       string
	SessionFile     string
	CWD             string
}

type KernelCronWiring struct {
	Store        *AgentCronJobStore
	Binding      *KernelCronBinding
	MutationHook CronMutationHook
}

type SessionKernelWiring struct {
	Session  *SessionManager
	Handlers HostRequestHandlers
	Runtime  *SessionRuntime
	Rlm      *RlmHostBridge
	RlmUsage *RlmChildUsageAttributions
}

// wireSessionRuntime installs session-scoped goal, RLM, inbox, and cron host handlers.
func wireSessionRuntime(ctx context.Context, session *SessionManager, agentDir string, rlm RlmWiring, goalCompletePurge QueuedGoalContextPurge, cron *KernelCronWiring) (*SessionKernelWiring, error) {
	if session == nil {
		return nil, errors.New("session manager is required")
	}
	activeSessionID := session.SessionID()
	binding := SessionBinding{ActiveSessionID: activeSessionID, SessionID: session.SessionID(), SessionFile: session.SessionFile(), Cwd: session.CWD()}
	var cronStore *AgentCronJobStore
	if cron != nil {
		cronStore = cron.Store
		if cron.Binding != nil {
			activeSessionID = cron.Binding.ActiveSessionID
			binding = SessionBinding{ActiveSessionID: activeSessionID, SessionID: cron.Binding.SessionID, SessionFile: cron.Binding.SessionFile, Cwd: cron.Binding.CWD}
		}
	}
	runtime := NewSessionRuntime(session, cronStore, activeSessionID, binding)
	if goalCompletePurge != nil {
		runtime.SetGoalCompletePurge(goalCompletePurge)
	}
	if cron != nil && cron.MutationHook != nil {
		runtime.SetCronMutationHook(cron.MutationHook)
	}
	handlers := HostRequestHandlers{}
	runtime.RegisterHostHandlers(session, &handlers)
	registerSubscriptionWebSearch(&handlers, agentDir)
	registry := rlm.ModelRegistry
	if registry == nil {
		auth := NewFileAuthStorage(agentDir, nil)
		registry = NewFileModelRegistry(auth, filepath.Join(agentDir, "models.json"))
	}
	usageStore := rlm.UsageStore
	if usageStore == nil {
		usageStore = NewSessionUsageStore(session)
	}
	usage := NewRlmChildUsageAttributions(usageStore)
	host := rlm.SubagentHost
	if host == nil {
		host = NewNoRlmChildren(session)
	}
	bridge := NewRlmHostBridge(registry, host, usage, rlm.ProgressNoteEmit)
	RegisterRlmHostHandlers(&handlers, bridge)
	if rlm.Inbox != nil {
		RegisterInboxHostHandlers(rlm.Inbox, &handlers)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &SessionKernelWiring{Session: session, Handlers: handlers, Runtime: runtime, Rlm: bridge, RlmUsage: usage}, nil
}

var controllerBackedSkills = [][2]string{{"agent-message", "agent_message.send"}, {"agent-observe", "agent_observe.list"}, {"rlm-heartbeat", "rlm_heartbeat.create"}}

func ModelVisibleSkills(skills []Skill, handlers HostRequestHandlers) []Skill {
	out := make([]Skill, 0, len(skills))
	for _, skill := range skills {
		visible := true
		for _, entry := range controllerBackedSkills {
			if skill.Name == entry[0] {
				if _, ok := handlers.Get(entry[1]); !ok {
					visible = false
				}
				break
			}
		}
		if visible {
			out = append(out, skill)
		}
	}
	return out
}

func KernelPythonSkills(skills []Skill) []KernelPythonSkill {
	out := make([]KernelPythonSkill, 0)
	for _, skill := range skills {
		if skill.Python == nil {
			continue
		}
		out = append(out, KernelPythonSkill{Name: skill.Name, ImportName: skill.Python.ImportName, PackagePath: skill.Python.PackagePath, PyprojectPath: skill.Python.PyprojectPath})
	}
	return out
}

func ArmCellTimeoutMS(daemonless bool, settingsMS uint64) *uint64 {
	if daemonless {
		return nil
	}
	return &settingsMS
}

func ResolveWebsearchEnv(ctx context.Context, manager *MCPManager, skills []Skill, provider WebSearchProvider) (map[string]string, error) {
	env := map[string]string{}
	if !containsSkillName(skills, "websearch") {
		return env, nil
	}
	env["BEEHIVE_WEBSEARCH_PROVIDER"] = string(provider)
	keyEnv := provider.APIKeyEnv()
	if keyEnv == nil || strings.TrimSpace(os.Getenv(*keyEnv)) != "" || manager == nil || manager.authStorage == nil {
		return env, nil
	}
	credential, ok := manager.authStorage.GetAll().Credential(string(provider))
	if !ok || credential.Type != "api_key" {
		return env, nil
	}
	resolved := make(chan *string, 1)
	go func() { resolved <- ResolveConfigValue(credential.Key) }()
	select {
	case value := <-resolved:
		if value != nil && strings.TrimSpace(*value) != "" {
			env[*keyEnv] = strings.TrimSpace(*value)
		}
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return env, nil
}

func containsSkillName(skills []Skill, name string) bool {
	for _, skill := range skills {
		if skill.Name == name {
			return true
		}
	}
	return false
}

func registerSubscriptionWebSearch(handlers *HostRequestHandlers, agentDir string) {
	for _, entry := range []struct{ request, provider, name string }{{"chatgpt_web_search", OPENAI_CODEX_PROVIDER_ID, "ChatGPT"}, {"claude_web_search", ANTHROPIC_PROVIDER_ID, "Claude"}} {
		entry := entry
		handlers.Register(entry.request, func(payload HostRequestPayload) (json.RawMessage, error) {
			data, err := decodeRlmObject(payload.Data)
			if err != nil {
				return nil, err
			}
			query, ok, err := optionalRawString(data["query"])
			if err != nil || !ok || strings.TrimSpace(query) == "" {
				return nil, fmt.Errorf("%s web search requires a nonempty query", entry.name)
			}
			var count uint64
			if json.Unmarshal(data["numResults"], &count) != nil || count == 0 {
				return nil, fmt.Errorf("%s web search numResults must be a positive integer", entry.name)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			result := make(chan struct {
				text string
				err  error
			}, 1)
			go func() {
				token, err := loadSubscriptionSearchToken(agentDir, entry.provider, entry.name)
				if err != nil {
					result <- struct {
						text string
						err  error
					}{err: err}
					return
				}
				var text string
				if entry.provider == OPENAI_CODEX_PROVIDER_ID {
					text, err = ai.SearchChatGPTWeb(ctx, token, strings.TrimSpace(query), count)
				} else {
					text, err = ai.SearchClaudeWeb(token, strings.TrimSpace(query), count)
				}
				result <- struct {
					text string
					err  error
				}{text: text, err: err}
			}()
			select {
			case outcome := <-result:
				if outcome.err != nil {
					return nil, outcome.err
				}
				return json.Marshal(map[string]string{"text": outcome.text})
			case <-ctx.Done():
				return nil, fmt.Errorf("%s web search timed out", entry.name)
			}
		})
	}
}

func loadSubscriptionSearchToken(agentDir, provider, name string) (string, error) {
	auth := NewFileAuthStorage(agentDir, nil)
	if auth.LoadError() != nil {
		return "", fmt.Errorf("Unable to read the %s login", name)
	}
	token, err := auth.GetStoredOAuthAPIKey(provider)
	if err != nil {
		return "", fmt.Errorf("Unable to refresh the %s login", name)
	}
	if token == nil || strings.TrimSpace(*token) == "" {
		return "", fmt.Errorf("%s web search requires a %s login", name, name)
	}
	return *token, nil
}

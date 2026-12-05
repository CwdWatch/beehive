package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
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

// websearchEnv exposes the selected provider and resolves a stored API key only when no ambient key is set.
func websearchEnv(skills []Skill, provider WebSearchProvider, credential *AuthCredential) map[string]string {
	env := map[string]string{}
	if !containsSkillName(skills, "websearch") {
		return env
	}
	env["BEEHIVE_WEBSEARCH_PROVIDER"] = provider.ID()
	keyEnv := provider.APIKeyEnv()
	if keyEnv == nil || strings.TrimSpace(os.Getenv(*keyEnv)) != "" || credential == nil || credential.Type != "api_key" {
		return env
	}
	value := ResolveConfigValue(credential.Key)
	if value != nil && strings.TrimSpace(*value) != "" {
		env[*keyEnv] = strings.TrimSpace(*value)
	}
	return env
}

func ResolveWebsearchEnv(ctx context.Context, manager *MCPManager, skills []Skill, provider WebSearchProvider) (map[string]string, error) {
	if !containsSkillName(skills, "websearch") {
		return map[string]string{}, nil
	}
	keyEnv := provider.APIKeyEnv()
	if keyEnv == nil || strings.TrimSpace(os.Getenv(*keyEnv)) != "" || manager == nil || manager.authStorage == nil {
		return websearchEnv(skills, provider, nil), nil
	}
	stored, ok := manager.authStorage.GetAll().Credential(provider.ID())
	if !ok || stored.Type != "api_key" {
		return websearchEnv(skills, provider, &stored), nil
	}
	credential := &stored
	resolved := make(chan map[string]string, 1)
	go func() { resolved <- websearchEnv(skills, provider, credential) }()
	select {
	case env := <-resolved:
		return env, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func containsSkillName(skills []Skill, name string) bool {
	for _, skill := range skills {
		if skill.Name == name {
			return true
		}
	}
	return false
}

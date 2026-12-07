package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/daemon"
	"github.com/csmoke66/beehive/internal/types"
	"github.com/google/uuid"
)

// PrintRecipe carries the invocation's configuration and faux script to children.
type PrintRecipe struct {
	Options RunOptions
	Faux    map[string]any
}

// InlineSessionNode owns one session position in the print-mode RLM tree.
type InlineSessionNode struct {
	SessionID   string
	SessionFile string
	SessionDir  string
	Depth       uint32
	MaxDepth    uint32
	Parent      *InlineSessionNode
	Recipe      *PrintRecipe

	nameMu        sync.RWMutex
	sessionName   *string
	modelMu       sync.RWMutex
	modelSelector *string
	thinking      *string
	spawnGate     sync.Mutex
	deliveryGate  sync.Mutex
	childrenMu    sync.RWMutex
	children      []*InlineChild
	engineMu      sync.RWMutex
	engine        *core.SessionEngine
	pending       atomic.Uint64
	lateErrMu     sync.Mutex
	lateErr       error
	activityMu    sync.Mutex
	activity      chan struct{}
	disposed      atomic.Bool
}

// InlineChild is a child session plus its driver and terminal state.
type InlineChild struct {
	RlmChildID string
	Factory    bool
	Node       *InlineSessionNode
	Engine     *core.SessionEngine
	Model      types.Model
	APIKey     *string

	driverMu sync.Mutex
	driver   chan struct{}
	stateMu  sync.RWMutex
	state    InlineChildState
}

type InlineChildState struct {
	Status           string
	Settled          bool
	AnswerText       *string
	Error            *string
	StartedAtMS      uint64
	RepliedSinceTask bool
}

func newInlineSessionNode(sessionID, sessionFile, sessionDir string, depth, maxDepth uint32, parent *InlineSessionNode, recipe *PrintRecipe) *InlineSessionNode {
	return &InlineSessionNode{
		SessionID: sessionID, SessionFile: sessionFile, SessionDir: sessionDir,
		Depth: depth, MaxDepth: maxDepth, Parent: parent, Recipe: recipe,
		activity: make(chan struct{}),
	}
}

func (n *InlineSessionNode) notifyActivity() {
	n.activityMu.Lock()
	close(n.activity)
	n.activity = make(chan struct{})
	n.activityMu.Unlock()
}

func (n *InlineSessionNode) activityChannel() <-chan struct{} {
	n.activityMu.Lock()
	ch := n.activity
	n.activityMu.Unlock()
	return ch
}

func (n *InlineSessionNode) isDisposed() bool { return n.disposed.Load() }

func (n *InlineSessionNode) sessionNameValue() *string {
	n.nameMu.RLock()
	defer n.nameMu.RUnlock()
	if n.sessionName == nil {
		return nil
	}
	name := *n.sessionName
	return &name
}

func (n *InlineSessionNode) setSessionName(name *string) {
	n.nameMu.Lock()
	defer n.nameMu.Unlock()
	if name == nil {
		n.sessionName = nil
		return
	}
	value := *name
	n.sessionName = &value
}

func (n *InlineSessionNode) nameOrID() string {
	if name := n.sessionNameValue(); name != nil {
		return *name
	}
	return n.SessionID
}

func (n *InlineSessionNode) endpoint() map[string]any {
	endpoint := map[string]any{"activeSessionId": n.SessionID, "sessionId": n.SessionID}
	if name := n.sessionNameValue(); name != nil {
		endpoint["sessionName"] = *name
	}
	return endpoint
}

func (n *InlineSessionNode) modelSelectorValue() *string {
	n.modelMu.RLock()
	defer n.modelMu.RUnlock()
	if n.modelSelector == nil {
		return nil
	}
	value := *n.modelSelector
	return &value
}

func (n *InlineSessionNode) thinkingValue() *string {
	n.modelMu.RLock()
	defer n.modelMu.RUnlock()
	if n.thinking == nil {
		return nil
	}
	value := *n.thinking
	return &value
}

func (n *InlineSessionNode) setModelFacts(selector, thinking *string) {
	n.modelMu.Lock()
	defer n.modelMu.Unlock()
	n.modelSelector, n.thinking = selector, thinking
}

func (n *InlineSessionNode) parentNode() *InlineSessionNode { return n.Parent }

func (n *InlineSessionNode) findChild(target string) (*InlineChild, error) {
	n.childrenMu.RLock()
	defer n.childrenMu.RUnlock()
	var found *InlineChild
	for _, child := range n.children {
		name := child.Node.sessionNameValue()
		if child.RlmChildID != target && child.Node.SessionID != target && (name == nil || *name != target) {
			continue
		}
		if found != nil {
			return nil, fmt.Errorf("RLM child selector %q is ambiguous in the current parent session", target)
		}
		found = child
	}
	if found == nil {
		return nil, fmt.Errorf("No direct RLM child matches %q in the current parent session", target)
	}
	return found, nil
}

func rootNode(options *RunOptions, manager *core.SessionManager, faux map[string]any) *InlineSessionNode {
	file := manager.SessionFile()
	var sessionFile *string
	if file != "" {
		sessionFile = &file
	}
	depth, _ := core.ResolveRlmMaxDepth(sessionFile, nil, options.Config.Cwd, options.Config.AgentDir)
	maxDepth := uint32(depth)
	if depth > uint64(^uint32(0)) {
		maxDepth = ^uint32(0)
	}
	return newInlineSessionNode(manager.SessionID(), file, manager.SessionDir(), 0, maxDepth, nil, &PrintRecipe{Options: *options, Faux: faux})
}

func adoptBuiltEngine(node *InlineSessionNode, engine *core.SessionEngine, model *types.Model) {
	node.engineMu.Lock()
	node.engine = engine
	node.engineMu.Unlock()
	selector := fmt.Sprintf("%s/%s", model.Provider, model.ID)
	state := engine.Session.Agent.State()
	thinking := string(state.ThinkingLevel)
	node.setModelFacts(&selector, &thinking)
}

func inlineSubagentWiring(node *InlineSessionNode) (core.RlmSubagentHost, *core.HostRequestHandlers) {
	handlers := &core.HostRequestHandlers{}
	for name, handler := range core.RegisterAgentMessageHandlers(&inlineMessages{node: node}) {
		handler := handler
		handlers.Register(name, func(request core.HostRequestPayload) (json.RawMessage, error) {
			var data map[string]any
			if err := json.Unmarshal(request.Data, &data); err != nil {
				return nil, err
			}
			result, err := handler(data)
			if err != nil {
				return nil, err
			}
			encoded, err := json.Marshal(result)
			return encoded, err
		})
	}
	return &inlineHost{node: node}, handlers
}

func lateSentAgentMessageSink(node *InlineSessionNode) func(string, core.KernelSentAgentMessage) {
	return func(toolCallID string, message core.KernelSentAgentMessage) {
		var pending []*InlineSessionNode
		for current := node; current != nil; current = current.parentNode() {
			current.pending.Add(1)
			current.notifyActivity()
			pending = append(pending, current)
		}
		go func() {
			err := recordLateSentReceipt(context.Background(), node, toolCallID, message)
			for _, current := range pending {
				if err != nil {
					current.lateErrMu.Lock()
					current.lateErr = err
					current.lateErrMu.Unlock()
				}
				current.pending.Add(^uint64(0))
				current.notifyActivity()
			}
		}()
	}
}

func recordLateSentReceipt(ctx context.Context, node *InlineSessionNode, toolCallID string, message core.KernelSentAgentMessage) error {
	node.engineMu.RLock()
	engine := node.engine
	node.engineMu.RUnlock()
	if engine == nil {
		return fmt.Errorf("late receipt arrived without a live print session engine")
	}
	return engine.RecordLateSentAgentMessage(ctx, toolCallID, message)
}

func childIsUnsettled(child *InlineChild) bool {
	if child.Node.isDisposed() {
		return false
	}
	if child.Node.pending.Load() != 0 {
		return true
	}
	child.stateMu.RLock()
	settled := child.state.Settled
	child.stateMu.RUnlock()
	if !settled {
		return true
	}
	state := child.Engine.Session.Agent.State()
	return state.IsStreaming || child.Engine.Session.Agent.HasQueuedMessages()
}

func hasUnsettledRLMWork(node *InlineSessionNode) bool {
	if node.pending.Load() != 0 {
		return true
	}
	node.childrenMu.RLock()
	children := append([]*InlineChild(nil), node.children...)
	node.childrenMu.RUnlock()
	for _, child := range children {
		if childIsUnsettled(child) {
			return true
		}
	}
	node.engineMu.RLock()
	engine := node.engine
	node.engineMu.RUnlock()
	if engine == nil {
		return false
	}
	return engine.Session.Agent.HasQueuedMessages() || engine.HasBackgroundBash()
}

func driveToQuiescence(ctx context.Context, node *InlineSessionNode, engine *core.SessionEngine, boundary *TurnBoundary, model types.Model, apiKey *string) (bool, error) {
	drained := false
	for {
		wake := node.activityChannel()
		if node.isDisposed() {
			return drained, nil
		}
		node.lateErrMu.Lock()
		lateErr := node.lateErr
		node.lateErrMu.Unlock()
		if lateErr != nil {
			return drained, lateErr
		}
		agentLoop := engine.Session.Agent
		state := agentLoop.State()
		if !state.IsStreaming && agentLoop.HasQueuedMessages() {
			if err := boundary.runPreTurn(ctx, engine, model, apiKey); err != nil {
				return drained, err
			}
			if err := agentLoop.ContinueRun(ctx); err != nil {
				return drained, err
			}
			if err := agentLoop.WaitForIdle(ctx); err != nil {
				return drained, err
			}
			if err := boundary.runAtSettledTurn(ctx, engine, model, apiKey); err != nil {
				return drained, err
			}
			drained = true
			continue
		}
		if !state.IsStreaming && !hasUnsettledRLMWork(node) {
			select {
			case <-wake:
				continue
			default:
				return drained, nil
			}
		}
		select {
		case <-ctx.Done():
			return drained, ctx.Err()
		case <-wake:
		}
	}
}

func driveChild(child *InlineChild) {
	defer close(child.driver)
	for {
		boundary := newTurnBoundary(false)
		_, err := driveToQuiescence(context.Background(), child.Node, child.Engine, boundary, child.Model, child.APIKey)
		if child.Node.isDisposed() {
			return
		}
		runError := ""
		if err != nil {
			runError = err.Error()
		}
		settleChild(child, runError)
		wake := child.Node.activityChannel()
		if child.Node.isDisposed() {
			return
		}
		if !child.Engine.Session.Agent.HasQueuedMessages() {
			<-wake
		}
		if child.Node.isDisposed() {
			return
		}
	}
}

func settleChild(child *InlineChild, runError string) {
	state := child.Engine.Session.Agent.State()
	var answer *string
	if last := child.Engine.Session.LastAssistantMessage(); last != nil && last.Standard != nil && last.Standard.Assistant != nil {
		var text strings.Builder
		for _, block := range last.Standard.Assistant.Content {
			if block.Text != nil {
				text.WriteString(block.Text.Text)
			}
		}
		answerText := text.String()
		if answerText != "" {
			capped := daemon.CapText(answerText, daemon.AnswerTextMaxChars)
			answer = &capped
		}
	}
	child.stateMu.Lock()
	child.state.Settled = true
	child.state.AnswerText = answer
	if runError != "" {
		child.state.Status = "error"
		child.state.Error = &runError
	} else if state.ErrorMessage != nil {
		child.state.Status = "error"
		child.state.Error = state.ErrorMessage
	} else {
		child.state.Status = "completed"
		child.state.Error = nil
	}
	child.stateMu.Unlock()
	child.Node.notifyActivity()
}

func deliverRow(node *InlineSessionNode, row map[string]any) error {
	engine := node.engine
	if engine == nil || node.isDisposed() {
		return fmt.Errorf("RLM target session is disposed")
	}
	data, err := json.Marshal(row)
	if err != nil {
		return err
	}
	var message types.CustomMessage
	if err := json.Unmarshal(data, &message); err != nil {
		return err
	}
	loopRow, ok := core.CustomMessageToLoopRow(message)
	if !ok {
		return fmt.Errorf("agent message row could not be converted to a loop message")
	}
	node.deliveryGate.Lock()
	defer node.deliveryGate.Unlock()
	if node.isDisposed() {
		return fmt.Errorf("RLM target session is disposed")
	}
	engine.Session.Agent.Steer(agent.AgentMessageBatch{Messages: []agent.AgentMessage{loopRow}})
	node.notifyActivity()
	return nil
}

func disposeChild(child *InlineChild) {
	if child.Node.disposed.Swap(true) {
		return
	}
	child.Node.notifyActivity()
	child.Engine.Session.Agent.Abort()
	child.Node.childrenMu.RLock()
	children := append([]*InlineChild(nil), child.Node.children...)
	child.Node.childrenMu.RUnlock()
	for _, nested := range children {
		disposeChild(nested)
	}
	_ = child.Engine.DisposeKernel(context.Background())
	child.driverMu.Lock()
	done := child.driver
	child.driverMu.Unlock()
	if done != nil {
		<-done
	}
	child.stateMu.Lock()
	child.state.Status = "cancelled"
	child.state.Settled = true
	child.stateMu.Unlock()
	child.Node.notifyActivity()
}

func disposeInlineSubagents(root *InlineSessionNode) {
	if root.disposed.Swap(true) {
		return
	}
	root.notifyActivity()
	root.childrenMu.RLock()
	children := append([]*InlineChild(nil), root.children...)
	root.childrenMu.RUnlock()
	for _, child := range children {
		disposeChild(child)
	}
}

// inlineHost supplies daemonless RLM child operations to print sessions.
type inlineHost struct{ node *InlineSessionNode }

func (*inlineHost) ModelDiscoveryCatalog() ([]core.RlmModelInfo, bool, error) { return nil, false, nil }

func (h *inlineHost) Spawn(request core.RlmSpawnRequest) (core.RlmSpawnHandle, error) {
	node := h.node
	if node.Depth >= node.MaxDepth {
		return core.RlmSpawnHandle{}, core.RlmDepthLimitError(node.Depth, node.MaxDepth)
	}
	recipe := node.Recipe
	if request.CWD != nil {
		copied := *recipe
		copied.Options = recipe.Options
		cwd, err := daemon.ResolveChildCWD(copied.Options.Config.Cwd, *request.CWD, "rlm.spawn")
		if err != nil {
			return core.RlmSpawnHandle{}, err
		}
		copied.Options.Config.Cwd = cwd
		recipe = &copied
	}
	childID := "sub-" + uuid.NewString()[:8]
	name := core.CreateDefaultRlmSubagentSessionName(request.Prompt, childID)
	if request.Name != nil {
		name = *request.Name
	}
	node.spawnGate.Lock()
	defer node.spawnGate.Unlock()
	if node.isDisposed() {
		return core.RlmSpawnHandle{}, fmt.Errorf("Cannot spawn from a disposed inline session")
	}
	node.childrenMu.RLock()
	for _, child := range node.children {
		if child.Node.sessionNameValue() != nil && *child.Node.sessionNameValue() == name {
			node.childrenMu.RUnlock()
			return core.RlmSpawnHandle{}, core.SpawnNameUnavailableError(name, node.Depth+1)
		}
	}
	node.childrenMu.RUnlock()
	thinking := "medium"
	if inherited := node.thinkingValue(); inherited != nil {
		thinking = *inherited
	}
	if request.Thinking != nil {
		thinking = *request.Thinking
	}
	config := &recipe.Options.Config
	var selector string
	var lane ChildLane
	if recipe.Faux != nil {
		children, _ := recipe.Faux["children"].(map[string]any)
		queue, ok := children[name].(map[string]any)
		if !ok {
			return core.RlmSpawnHandle{}, fmt.Errorf("BEEHIVE_FAUX_SCRIPT has no \"children.%s\" entry: a scripted print run must script every spawned child", name)
		}
		responses, ok := queue["responses"].([]any)
		if !ok {
			return core.RlmSpawnHandle{}, fmt.Errorf("BEEHIVE_FAUX_SCRIPT children.%s requires a responses array", name)
		}
		steps, err := fauxResponseSteps(responses)
		if err != nil {
			return core.RlmSpawnHandle{}, err
		}
		repeatLast, _ := queue["repeatLastResponse"].(bool)
		selector = "faux/faux-1"
		lane = ChildLane{Faux: &FauxChildQueue{ChildID: childID, Steps: steps, RepeatLast: repeatLast}}
	} else {
		parentSelector := node.modelSelectorValue()
		auth := core.NewFileAuthStorage(config.AgentDir, core.NewProviderOAuth())
		registry := core.NewFileModelRegistry(auth, filepath.Join(config.AgentDir, "models.json"))
		var err error
		selector, err = daemon.ResolveChildModelUnchecked(registry, request.Model, parentSelector, "subagent")
		if err != nil {
			return core.RlmSpawnHandle{}, err
		}
		resolved := core.ResolveCLIModel(nil, selector, registry.GetAll())
		if resolved.Error != nil {
			return core.RlmSpawnHandle{}, fmt.Errorf("%s", *resolved.Error)
		}
		if resolved.Model == nil {
			return core.RlmSpawnHandle{}, fmt.Errorf("No matching model found.")
		}
		model := *resolved.Model
		if err := daemon.AssertThinkingSupported(registry, request.Thinking, selector); err != nil {
			return core.RlmSpawnHandle{}, err
		}
		thinking = string(types.ClampThinkingLevel(resolved.Model, types.ModelThinkingLevel(thinking)))
		lane = ChildLane{Real: &model}
	}
	var parentSessionID *string
	if node.SessionFile != "" {
		parentSessionID = &node.SessionID
	}
	childDir, err := core.RlmChildSessionDir(config.AgentDir, parentSessionID, childID)
	if err != nil {
		return core.RlmSpawnHandle{}, err
	}
	var manager *core.SessionManager
	if node.SessionFile != "" {
		manager = core.Persisted(config.Cwd, childDir)
		depth := uint64(node.Depth + 1)
		parentFile := node.SessionFile
		manager.NewSession(core.NewSessionOptions{ParentSession: &parentFile, RLMDepth: &depth})
	} else {
		manager = core.InMemoryInSessionDir(config.Cwd, childDir)
	}
	if _, err := manager.AppendSessionInfo(name); err != nil {
		return core.RlmSpawnHandle{}, err
	}
	childFile := manager.SessionFile()
	childNode := newInlineSessionNode(manager.SessionID(), childFile, childDir, node.Depth+1, node.MaxDepth, node, recipe)
	childNode.setSessionName(&name)
	childNode.setModelFacts(&selector, &thinking)
	overrides := ChildEngineOverrides{Node: childNode, Lane: lane, Thinking: types.ModelThinkingLevel(thinking), SemanticParentSessionID: &node.SessionID, SpawnedByRequestID: request.SpawnedByRequestID, FactoryChild: request.Factory != nil}
	headless, err := buildEngine(context.Background(), &recipe.Options, recipe.Faux, manager, "subagent", HeadlessEmbedding{Kind: HeadlessEmbeddingChild, Child: &overrides})
	if err != nil {
		return core.RlmSpawnHandle{}, err
	}
	engine := headless.Engine
	childNode.engineMu.Lock()
	childNode.engine = engine
	childNode.engineMu.Unlock()
	child := &InlineChild{RlmChildID: childID, Factory: request.Factory != nil, Node: childNode, Engine: engine, Model: headless.Model, APIKey: headless.APIKey, driver: make(chan struct{}), state: InlineChildState{Status: "running", StartedAtMS: NowMs()}}
	node.childrenMu.Lock()
	if node.isDisposed() {
		node.childrenMu.Unlock()
		_ = engine.DisposeKernel(context.Background())
		return core.RlmSpawnHandle{}, fmt.Errorf("Cannot spawn from a disposed inline session")
	}
	node.children = append(node.children, child)
	node.childrenMu.Unlock()
	kickoff := fmt.Sprintf("[task from parent]\n\n%s", request.Prompt)
	from, _ := json.Marshal(node.endpoint())
	row, err := core.CreateAgentSessionMessageRow(core.AgentSessionMessageRowPayload{ID: "spawn:" + childID, Prompt: kickoff, Message: request.Prompt, From: from, FromRelationship: relationshipPtr(core.AgentFamilyParent), Timestamp: NowMs()})
	if err != nil {
		return core.RlmSpawnHandle{}, err
	}
	if err := deliverRow(childNode, row); err != nil {
		return core.RlmSpawnHandle{}, err
	}
	go driveChild(child)
	return core.RlmSpawnHandle{RlmChildID: childID, Name: name, SessionDir: childDir, Model: selector}, nil
}

func (*inlineHost) CreateSession(core.RlmCreateSessionRequest) (core.RlmCreateSessionHandle, error) {
	return core.RlmCreateSessionHandle{}, fmt.Errorf("rlm.create_session requires a daemon-backed depth-0 session")
}

func (h *inlineHost) ListSubagents() ([]core.RlmSubagentEntry, error) {
	h.node.childrenMu.RLock()
	children := append([]*InlineChild(nil), h.node.children...)
	h.node.childrenMu.RUnlock()
	entries := make([]core.RlmSubagentEntry, 0, len(children))
	for _, child := range children {
		unsettled := childIsUnsettled(child)
		child.stateMu.RLock()
		entries = append(entries, rosterEntry(child, child.state, unsettled))
		child.stateMu.RUnlock()
	}
	return entries, nil
}

func (h *inlineHost) DeleteSubagent(target string) (core.RlmDeleteSubagentResult, error) {
	child, err := h.node.findChild(target)
	if err != nil {
		return core.RlmDeleteSubagentResult{}, err
	}
	child.stateMu.RLock()
	wasRunning := !child.state.Settled
	child.stateMu.RUnlock()
	disposeChild(child)
	unsettled := childIsUnsettled(child)
	child.stateMu.Lock()
	child.state.Settled = true
	if wasRunning {
		child.state.Status = "cancelled"
		msg := "Deleted by parent orchestrator"
		child.state.Error = &msg
	}
	entry := rosterEntry(child, child.state, unsettled)
	child.stateMu.Unlock()
	h.node.childrenMu.Lock()
	for i, other := range h.node.children {
		if other == child {
			h.node.children = append(h.node.children[:i], h.node.children[i+1:]...)
			break
		}
	}
	h.node.childrenMu.Unlock()
	h.node.notifyActivity()
	outcome := "deleted"
	return core.RlmDeleteSubagentResult{Subagent: entry, Outcome: &outcome}, nil
}

func (h *inlineHost) Collect(targets []string, timeoutMS uint64) ([]core.RlmChildResult, error) {
	var children []*InlineChild
	if len(targets) == 0 {
		h.node.childrenMu.RLock()
		children = append(children, h.node.children...)
		h.node.childrenMu.RUnlock()
	} else {
		children = make([]*InlineChild, 0, len(targets))
		for _, target := range targets {
			child, err := h.node.findChild(target)
			if err != nil {
				return nil, err
			}
			children = append(children, child)
		}
	}
	deadline := time.Now().Add(time.Duration(timeoutMS) * time.Millisecond)
	for {
		wake := h.node.activityChannel()
		allSettled := true
		results := make([]core.RlmChildResult, 0, len(children))
		for _, child := range children {
			unsettled := childIsUnsettled(child)
			child.stateMu.RLock()
			state := child.state
			child.stateMu.RUnlock()
			allSettled = allSettled && !unsettled
			name := child.Node.sessionNameValue()
			if name == nil {
				name = &child.RlmChildID
			}
			duration := NowMs() - state.StartedAtMS
			status := state.Status
			if unsettled {
				status = "running"
			}
			results = append(results, core.RlmChildResult{RlmChildID: child.RlmChildID, SessionName: name, SessionDir: &child.Node.SessionDir, Status: status, Settled: !unsettled, AnswerPreview: previewPtr(state.AnswerText), AnswerText: state.AnswerText, Error: state.Error, DurationMS: &duration, RepliedSinceTask: boolPtr(state.RepliedSinceTask)})
		}
		if allSettled || !time.Now().Before(deadline) {
			return results, nil
		}
		timer := time.NewTimer(time.Until(deadline))
		select {
		case <-wake:
			timer.Stop()
		case <-timer.C:
			return results, nil
		}
	}
}

func (h *inlineHost) Rename(name string, sessionID *string) (string, error) {
	if sessionID == nil || *sessionID == h.node.SessionID {
		if err := renameSession(h.node, name); err != nil {
			return "", err
		}
		return name, nil
	}
	h.node.childrenMu.RLock()
	children := append([]*InlineChild(nil), h.node.children...)
	h.node.childrenMu.RUnlock()
	var target *InlineChild
	byName := false
	for _, child := range children {
		if child.Node.SessionID == *sessionID || child.RlmChildID == *sessionID {
			target = child
			break
		}
		if n := child.Node.sessionNameValue(); n != nil && *n == *sessionID {
			byName = true
		}
	}
	if target == nil {
		if byName {
			return "", fmt.Errorf("rlm.rename session_id %q must be the full session id or a child handle, not a session name or id suffix", *sessionID)
		}
		return "", fmt.Errorf("rlm.rename can only rename the current session or one of its direct children")
	}
	if err := renameSession(target.Node, name); err != nil {
		return "", err
	}
	return name, nil
}

func (*inlineHost) SessionMessages(int64, uint64, []string) (json.RawMessage, error) {
	return nil, fmt.Errorf("rlm.session.messages requires a daemon-backed session")
}

func rosterEntry(child *InlineChild, state InlineChildState, unsettled bool) core.RlmSubagentEntry {
	status := state.Status
	if unsettled {
		status = "running"
	} else if status == "done" {
		status = "completed"
	}
	duration := NowMs() - state.StartedAtMS
	name := child.Node.sessionNameValue()
	if name == nil {
		name = &child.RlmChildID
	}
	return core.RlmSubagentEntry{RlmChildID: child.RlmChildID, ActiveSessionID: &child.Node.SessionID, SessionID: &child.Node.SessionID, SessionName: *name, SessionDir: child.Node.SessionDir, Status: status, DurationMS: &duration, AnswerPreview: previewPtr(state.AnswerText), RepliedSinceTask: boolPtr(state.RepliedSinceTask), LastActivityAt: &state.StartedAtMS}
}

func previewPtr(value *string) *string {
	if value == nil {
		return nil
	}
	text := daemon.CompactRLMText(*value)
	return &text
}
func boolPtr(value bool) *bool                                                         { return &value }
func relationshipPtr(value core.AgentFamilyRelationship) *core.AgentFamilyRelationship { return &value }

func renameSession(node *InlineSessionNode, name string) error {
	parent := node.parentNode()
	if parent != nil {
		parent.spawnGate.Lock()
		defer parent.spawnGate.Unlock()
		parent.childrenMu.RLock()
		for _, sibling := range parent.children {
			if sibling.Node != node {
				if n := sibling.Node.sessionNameValue(); n != nil && *n == name {
					parent.childrenMu.RUnlock()
					return core.SpawnNameUnavailableError(name, node.Depth)
				}
			}
		}
		parent.childrenMu.RUnlock()
	}
	node.engineMu.RLock()
	engine := node.engine
	node.engineMu.RUnlock()
	if engine == nil {
		return fmt.Errorf("the target session is not running")
	}
	if _, err := engine.Session.Session.AppendSessionInfo(name); err != nil {
		return err
	}
	node.setSessionName(&name)
	return nil
}

// inlineMessages implements family lookup and delivery over one node tree position.
type inlineMessages struct{ node *InlineSessionNode }

func (m *inlineMessages) Family() ([]core.AgentFamilyMember, error) {
	node := m.node
	members := make([]core.AgentFamilyMember, 0)
	siblings := make([]core.AgentFamilyMember, 0)
	if parent := node.parentNode(); parent != nil {
		name := parent.sessionNameValue()
		if name != nil && *name == "" {
			name = nil
		}
		members = append(members, core.AgentFamilyMember{Relationship: core.AgentFamilyParent, ID: parent.SessionID, Name: name, Aliases: []string{}})
		parent.childrenMu.RLock()
		for _, child := range parent.children {
			if child.Node != node {
				siblings = append(siblings, core.AgentFamilyMember{Relationship: core.AgentFamilySibling, ID: child.Node.SessionID, Name: child.Node.sessionNameValue(), Aliases: []string{child.RlmChildID}})
			}
		}
		parent.childrenMu.RUnlock()
	}
	sort.Slice(siblings, func(i, j int) bool { return siblings[i].MemberName() < siblings[j].MemberName() })
	children := make([]core.AgentFamilyMember, 0)
	node.childrenMu.RLock()
	for _, child := range node.children {
		children = append(children, core.AgentFamilyMember{Relationship: core.AgentFamilyChild, ID: child.Node.SessionID, Name: child.Node.sessionNameValue(), Aliases: []string{child.RlmChildID}})
	}
	node.childrenMu.RUnlock()
	sort.Slice(children, func(i, j int) bool { return children[i].MemberName() < children[j].MemberName() })
	members = append(members, siblings...)
	members = append(members, children...)
	return members, nil
}

func (m *inlineMessages) SendAgentMessage(input core.AgentMessageSendInput) (core.AgentMessageReceipt, error) {
	node := m.node
	if input.Target == node.SessionID {
		return core.AgentMessageReceipt{}, fmt.Errorf("Agent messaging cannot target the sending session")
	}
	var targetNode *InlineSessionNode
	var relationship core.AgentFamilyRelationship
	if parent := node.parentNode(); parent != nil {
		if parent.SessionID == input.Target {
			targetNode, relationship = parent, core.AgentFamilyChild
		}
		if targetNode == nil {
			parent.childrenMu.RLock()
			for _, sibling := range parent.children {
				if sibling.Node != node && sibling.Node.SessionID == input.Target {
					targetNode, relationship = sibling.Node, core.AgentFamilySibling
					break
				}
			}
			parent.childrenMu.RUnlock()
		}
	}
	if targetNode == nil {
		node.childrenMu.RLock()
		for _, child := range node.children {
			if child.Node.SessionID == input.Target {
				targetNode, relationship = child.Node, core.AgentFamilyParent
				break
			}
		}
		node.childrenMu.RUnlock()
	}
	if targetNode == nil {
		return core.AgentMessageReceipt{}, fmt.Errorf("No family member matches %q", input.Target)
	}
	switch relationship {
	case core.AgentFamilyChild:
		targetNode.childrenMu.RLock()
		for _, child := range targetNode.children {
			if child.Node == node {
				child.stateMu.Lock()
				child.state.RepliedSinceTask = true
				child.stateMu.Unlock()
			}
		}
		targetNode.childrenMu.RUnlock()
	case core.AgentFamilyParent:
		node.childrenMu.RLock()
		for _, child := range node.children {
			if child.Node == targetNode {
				child.stateMu.Lock()
				child.state.RepliedSinceTask = false
				child.stateMu.Unlock()
			}
		}
		node.childrenMu.RUnlock()
	case core.AgentFamilySibling:
	default:
		return core.AgentMessageReceipt{}, fmt.Errorf("unknown family relationship")
	}
	prompt := core.CreateAgentSessionMessagePrompt(core.AgentMessagePromptPayload{Message: input.Message, SenderName: node.nameOrID(), FromRelationship: relationshipPtr(relationship)})
	id := core.CreateAgentSessionMessageID()
	from, err := json.Marshal(node.endpoint())
	if err != nil {
		return core.AgentMessageReceipt{}, err
	}
	target, err := json.Marshal(targetNode.endpoint())
	if err != nil {
		return core.AgentMessageReceipt{}, err
	}
	row, err := core.CreateAgentSessionMessageRow(core.AgentSessionMessageRowPayload{ID: id, Prompt: prompt, Message: input.Message, From: from, FromRelationship: relationshipPtr(relationship), Target: target, Timestamp: NowMs()})
	if err != nil {
		return core.AgentMessageReceipt{}, err
	}
	targetNode.engineMu.RLock()
	engine := targetNode.engine
	targetNode.engineMu.RUnlock()
	if engine == nil {
		return core.AgentMessageReceipt{}, fmt.Errorf("the target session is not running")
	}
	streaming := engine.Session.Agent.State().IsStreaming
	if err := deliverRow(targetNode, row); err != nil {
		return core.AgentMessageReceipt{}, err
	}
	var deliveredAt, queuedAt *string
	status := core.AgentMessageDelivered
	if streaming {
		at := NowIso8601()
		queuedAt = &at
		status = core.AgentMessageQueued
	} else {
		at := NowIso8601()
		deliveredAt = &at
	}
	targetName := targetNode.sessionNameValue()
	if targetName != nil && *targetName == "" {
		targetName = nil
	}
	mode := "steer"
	return core.AgentMessageReceipt{ID: id, Target: targetNode.SessionID, TargetSessionID: &targetNode.SessionID, TargetSessionName: targetName, Message: input.Message, DeliveryStatus: status, DeliveryMode: &mode, ReceiverRole: input.ReceiverRole, DeliveredAt: deliveredAt, QueuedAt: queuedAt}, nil
}

func (*inlineMessages) RemindContext(string, core.AgentContextReminderReason) (core.AgentMessageReceipt, error) {
	return core.AgentMessageReceipt{}, fmt.Errorf("Context reminders are unavailable in this runtime")
}

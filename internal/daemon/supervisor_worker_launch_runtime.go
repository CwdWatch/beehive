package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
)

type RosterFamilySeedOwner uint8

const (
	RosterFamilySeedRegistration RosterFamilySeedOwner = iota
	RosterFamilySeedCreate
)

type supervisorWorkerLaunchOperations struct {
	supervisor      *Supervisor
	familySeedOwner RosterFamilySeedOwner
}

func workerCreateInputFromCommand(command *DaemonCommand) (WorkerCreateInput, error) {
	if command == nil || command.Type != "create" {
		return WorkerCreateInput{}, errors.New("worker launch requires a create command")
	}
	var fields struct {
		SessionPath       *string                    `json:"sessionPath"`
		NoSession         *bool                      `json:"noSession"`
		ContinueRecent    *bool                      `json:"continueRecent"`
		Config            map[string]json.RawMessage `json:"config"`
		Name              *string                    `json:"name"`
		TelemetryDisabled *bool                      `json:"telemetryDisabled"`
		LaunchEnv         map[string]string          `json:"launchEnv"`
		ClientEnv         map[string]string          `json:"env"`
		RuntimeMetadata   json.RawMessage            `json:"runtimeMetadata"`
	}
	if err := json.Unmarshal(command.Payload, &fields); err != nil {
		return WorkerCreateInput{}, fmt.Errorf("decode worker create command: %w", err)
	}
	config := make(map[string]json.RawMessage, len(fields.Config)+1)
	for key, value := range fields.Config {
		if key != "name" {
			config[key] = value
		}
	}
	if fields.Name != nil {
		name, err := json.Marshal(*fields.Name)
		if err != nil {
			return WorkerCreateInput{}, fmt.Errorf("encode worker create name: %w", err)
		}
		config["name"] = name
	}
	return WorkerCreateInput{
		NoSession: fields.NoSession, ContinueRecent: fields.ContinueRecent,
		SessionPath: fields.SessionPath, Config: config, TelemetryDisabled: fields.TelemetryDisabled,
		LaunchEnv: fields.LaunchEnv, ClientEnv: fields.ClientEnv, RuntimeMetadata: fields.RuntimeMetadata,
	}, nil
}

func (s *Supervisor) launchWorker(ctx context.Context, command *DaemonCommand, ownerClientID *string, seedOwner RosterFamilySeedOwner) (*ResidentWorker, json.RawMessage, error) {
	if !s.launchDrain.admit() {
		return nil, nil, errors.New("supervisor is shutting down")
	}
	defer s.launchDrain.done()
	input, err := workerCreateInputFromCommand(command)
	if err != nil {
		return nil, nil, err
	}
	operations := supervisorWorkerLaunchOperations{supervisor: s, familySeedOwner: seedOwner}
	return LaunchWorker(ctx, operations, input, ownerClientID)
}

func workerConnectDeadline() time.Time {
	return time.Now().Add(time.Duration(WorkerConnectTimeout()) * time.Millisecond)
}

func (operations supervisorWorkerLaunchOperations) ShuttingDown() bool {
	return operations.supervisor.IsShuttingDown()
}

func (operations supervisorWorkerLaunchOperations) NewResident(plan WorkerCreatePlan, ownerClientID *string) (*ResidentWorker, error) {
	supervisor := operations.supervisor
	workerID := NewDisplayID()
	instanceID := uuid.NewString()
	createdAt := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	var sessionPath *string
	if plan.SessionPath != nil {
		value := *plan.SessionPath
		sessionPath = &value
	}
	var noSession *bool
	if plan.NoSession != nil {
		value := *plan.NoSession
		noSession = &value
	}
	var sessionDir *string
	var sessionDirValue string
	if plan.SessionDir != nil {
		sessionDirValue = *plan.SessionDir
		sessionDir = &sessionDirValue
	}
	var owner *string
	if ownerClientID != nil {
		value := *ownerClientID
		owner = &value
	}
	rest := make(map[string]json.RawMessage, len(plan.DurableRest))
	for key, value := range plan.DurableRest {
		rest[key] = append(json.RawMessage(nil), value...)
	}
	descriptor := WorkerDescriptor{
		Version: 2, WorkerID: workerID, SocketPath: WorkerSocketPath(supervisor.options.SocketPath, workerID),
		RecoveryJournalPath:  filepath.Join(supervisor.descriptorDir, workerID+".recovery.jsonl"),
		SupervisorSocketPath: supervisor.options.SocketPath, AuthenticationToken: uuid.NewString(),
		WorkerInstanceID: &instanceID, RootActiveSessionID: workerID, OwnerClientID: owner,
		SessionFile: valueOrEmpty(sessionPath), SessionDir: valueOrEmpty(sessionDir),
		CreatedAt: createdAt, UpdatedAt: createdAt, Lifecycle: "starting",
		CreateCommand: WorkerCreateCommand{SessionPath: sessionPath, NoSession: noSession, Rest: rest, RestKeys: append([]string(nil), plan.DurableRestKeys...)},
	}
	if plan.TelemetryDisabled {
		telemetryDisabled := true
		descriptor.TelemetryDisabled = &telemetryDisabled
	}
	resident := NewResidentWorker(workerID, descriptor, filepath.Join(supervisor.descriptorDir, workerID+".json"))
	resident.SetRosterFamilySeedOwnedByCreate(operations.familySeedOwner == RosterFamilySeedCreate)
	resident.SetLaunchEnv(plan.LaunchEnv)
	return resident, nil
}

func (operations supervisorWorkerLaunchOperations) RegisterResident(ctx context.Context, resident *ResidentWorker) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	operations.supervisor.registry.Insert(resident)
	return nil
}

func (operations supervisorWorkerLaunchOperations) ScheduleOwnedWorkerCleanup(_ context.Context, resident *ResidentWorker) {
	operations.supervisor.scheduleOwnedWorkerCleanup(resident)
}

func (operations supervisorWorkerLaunchOperations) ConnectDeadline() time.Time {
	return workerConnectDeadline()
}

func (operations supervisorWorkerLaunchOperations) SpawnWorkerProcess(ctx context.Context, resident *ResidentWorker, deadline time.Time) (WorkerProcess, error) {
	return SpawnWorkerProcess(ctx, operations.supervisor, resident, deadline, WorkerSpawnUnsynced)
}

func (operations supervisorWorkerLaunchOperations) ConnectWorker(ctx context.Context, resident *ResidentWorker, deadline time.Time) error {
	return operations.supervisor.ConnectWorker(ctx, resident, deadline)
}

func (operations supervisorWorkerLaunchOperations) CreateOnWorker(ctx context.Context, resident *ResidentWorker) (json.RawMessage, error) {
	command := resident.DescriptorSnapshot().CreateCommand
	payload := make(map[string]json.RawMessage, len(command.Rest)+2)
	if command.SessionPath != nil {
		value, err := json.Marshal(*command.SessionPath)
		if err != nil {
			return nil, err
		}
		payload["sessionPath"] = value
	}
	if command.NoSession != nil {
		value, err := json.Marshal(*command.NoSession)
		if err != nil {
			return nil, err
		}
		payload["noSession"] = value
	}
	for key, value := range command.Rest {
		payload[key] = value
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("encode worker create payload: %w", err)
	}
	response, err := operations.supervisor.routeCommandTyped(ctx, resident, "create", encoded, time.Duration(RouteTimeout())*time.Millisecond, SupervisorInternal)
	if err != nil {
		return nil, fmt.Errorf("create session on worker: %w", err)
	}
	if !response.Success {
		message := "worker refused create"
		if response.Error != nil {
			message = *response.Error
		}
		if response.ErrorInfo != nil {
			return nil, TypedCreateRejection{Message: message, ErrorInfo: *response.ErrorInfo}
		}
		return nil, fmt.Errorf("create session on worker: %s", message)
	}
	if response.Data == nil {
		return json.Marshal(map[string]string{"id": resident.WorkerID})
	}
	summary, err := json.Marshal(response.Data)
	if err != nil {
		return nil, fmt.Errorf("encode worker create summary: %w", err)
	}
	return summary, nil
}

func (operations supervisorWorkerLaunchOperations) NoSession(resident *ResidentWorker) bool {
	noSession := resident.DescriptorSnapshot().CreateCommand.NoSession
	return noSession != nil && *noSession
}

func (operations supervisorWorkerLaunchOperations) StopWorker(ctx context.Context, resident *ResidentWorker) error {
	return operations.supervisor.stopWorker(ctx, resident)
}

func (operations supervisorWorkerLaunchOperations) AbandonLaunch(ctx context.Context, resident *ResidentWorker, process WorkerProcess) {
	if process != nil {
		if err := process.Kill(); err != nil {
			operations.supervisor.logLine(fmt.Sprintf("failed to kill abandoned session worker %s: %v", resident.WorkerID, err))
		}
	}
	operations.supervisor.RemoveWorker(ctx, resident)
	if err := os.Remove(resident.DescriptorPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		operations.supervisor.logLine(fmt.Sprintf("failed to remove abandoned worker descriptor %s: %v", resident.DescriptorPath, err))
	}
}

func (operations supervisorWorkerLaunchOperations) RecordCreatedWorker(_ context.Context, resident *ResidentWorker, summary json.RawMessage) error {
	var result struct {
		SessionID   *string `json:"sessionId"`
		SessionFile string  `json:"sessionFile"`
	}
	if err := json.Unmarshal(summary, &result); err != nil {
		return fmt.Errorf("decode worker create summary: %w", err)
	}
	if err := resident.UpdateDescriptor(func(descriptor *WorkerDescriptor) error {
		descriptor.RootSessionID = result.SessionID
		if result.SessionFile != "" {
			descriptor.SessionFile = result.SessionFile
			descriptor.CreateCommand.SessionPath = &result.SessionFile
		}
		descriptor.Lifecycle = "ready"
		return nil
	}, PersistWorker); err != nil {
		return fmt.Errorf("persist created worker identity: %w", err)
	}
	descriptor := resident.DescriptorSnapshot()
	if descriptor.OwnerClientID == nil {
		resident.ClearLaunchEnv()
	}
	if operations.supervisor.sessionBindings != nil {
		var sessionFile *string
		if descriptor.SessionFile != "" {
			value := descriptor.SessionFile
			sessionFile = &value
		}
		if err := operations.supervisor.RecordSessionBinding(descriptor.RootActiveSessionID, descriptor.RootSessionID, sessionFile); err != nil {
			return err
		}
	}
	return nil
}

func (operations supervisorWorkerLaunchOperations) MarkSessionReady(resident *ResidentWorker) {
	resident.Transition(SessionCreated)
}

func (operations supervisorWorkerLaunchOperations) SpawnMonitor(resident *ResidentWorker, process WorkerProcess) {
	operations.supervisor.ArmWorkerMonitor(resident, process)
}

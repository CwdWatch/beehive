package daemon

import (
	"bytes"
	"encoding/json"
	"github.com/csmoke66/beehive/internal/workerdescriptors"
	"os"
	"regexp"
	"testing"
)

func TestLaunchDescriptorNormalizesOpaqueNumbers(t *testing.T) {
	input := WorkerCreateInput{Config: map[string]json.RawMessage{"models": json.RawMessage(`{"limit":1e2,"zero":-0}`)}}
	plan, err := PlanWorkerCreate(input)
	if err != nil {
		t.Fatal(err)
	}
	supervisor := &Supervisor{options: SupervisorOptions{SocketPath: "/s"}, descriptorDir: t.TempDir()}
	resident, err := (supervisorWorkerLaunchOperations{supervisor: supervisor}).NewResident(plan, nil)
	if err != nil {
		t.Fatal(err)
	}
	path := testDescriptorPath(t)
	if err := PersistWorkerProcessDescriptor(path, workerProcessDescriptor(resident.DescriptorSnapshot()), WorkerSpawnUnsynced); err != nil {
		t.Fatal(err)
	}
	data, err := workerdescriptors.Read(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"limit": 100.0`, `"zero": -0.0`} {
		if !bytes.Contains(data, []byte(want)) {
			t.Errorf("missing %s in %s", want, data)
		}
	}
}

func TestWorkerDescriptorWritersUseRustPrettyJSON(t *testing.T) {
	input := `{"version":2,"workerId":"<worker>&","pid":9,"socketPath":"/w","recoveryJournalPath":"/j","supervisorSocketPath":"/s","authenticationToken":"t","rootActiveSessionId":"a","createdAt":"c","updatedAt":"u","lifecycle":"ready","createCommand":{"text":"<>&\u2028","nested":{"z":1,"a":2}},"consecutiveFailures":0,"future":{"text":"<>&\u2029"}}`
	d, err := decodeWorkerDescriptor([]byte(input))
	if err != nil {
		t.Fatal(err)
	}
	want := `{
  "version": 2,
  "workerId": "<worker>&",
  "pid": 9,
  "socketPath": "/w",
  "recoveryJournalPath": "/j",
  "supervisorSocketPath": "/s",
  "authenticationToken": "t",
  "rootActiveSessionId": "a",
  "createdAt": "c",
  "updatedAt": "TIME",
  "lifecycle": "ready",
  "createCommand": {
    "text": "<>& ",
    "nested": {
      "z": 1,
      "a": 2
    }
  },
  "consecutiveFailures": 0,
  "future": {
    "text": "<>& "
  }
}`
	timestamp := regexp.MustCompile(`"updatedAt": "[^"]*"`)
	for _, tc := range []struct {
		name  string
		write func(string) error
	}{
		{"resident", func(path string) error { return PersistWorker(path, d) }},
		{"spawn-unsynced", func(path string) error {
			return PersistWorkerProcessDescriptor(path, workerProcessDescriptor(d), WorkerSpawnUnsynced)
		}},
		{"spawn-synced", func(path string) error {
			return PersistWorkerProcessDescriptor(path, workerProcessDescriptor(d), WorkerSpawnSynced)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := testDescriptorPath(t)
			if err := tc.write(path); err != nil {
				t.Fatal(err)
			}
			data, err := workerdescriptors.Read(path)
			if err != nil {
				t.Fatal(err)
			}
			got := timestamp.ReplaceAllString(string(data), `"updatedAt": "TIME"`)
			if got != want {
				t.Fatalf("got %s\nwant %s", got, want)
			}
		})
	}
}

func TestWorkerDescriptorWritersRejectOverflowHiddenByDuplicateKeys(t *testing.T) {
	bad := json.RawMessage(`{"nested":{"value":1e400,"value":1}}`)
	for _, field := range []string{"createCommand", "future"} {
		t.Run(field, func(t *testing.T) {
			d := WorkerDescriptor{CreateCommand: WorkerCreateCommand{Rest: map[string]json.RawMessage{}}}
			if field == "createCommand" {
				d.CreateCommand.Rest["opaque"] = bad
			} else {
				d.Rest = map[string]json.RawMessage{"future": bad}
			}
			for _, tc := range []struct {
				name  string
				write func(string) error
			}{
				{"resident", func(path string) error { return PersistWorker(path, d) }},
				{"spawn", func(path string) error {
					return PersistWorkerProcessDescriptor(path, workerProcessDescriptor(d), WorkerSpawnUnsynced)
				}},
			} {
				t.Run(tc.name, func(t *testing.T) {
					path := testDescriptorPath(t)
					if err := tc.write(path); err == nil {
						t.Fatal("expected overflow error")
					}
					if _, err := workerdescriptors.Read(path); !os.IsNotExist(err) {
						t.Fatalf("descriptor should not be written: %v", err)
					}
				})
			}
		})
	}
}

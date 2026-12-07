package daemon

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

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
			path := filepath.Join(t.TempDir(), "worker.json")
			if err := tc.write(path); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(path)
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

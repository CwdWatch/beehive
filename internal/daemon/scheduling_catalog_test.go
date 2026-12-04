package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestScanScheduledJobsIncludesDirectChildPartitions(t *testing.T) {
	root := t.TempDir()
	jobs := []core.AgentCronJob{{ID: "root"}, {ID: "child"}}
	for path, id := range map[string]string{
		filepath.Join(root, "session-artifacts", "partition", core.SessionScheduledJobsFilename):                    "root",
		filepath.Join(root, "session-artifacts", "partition", "child-partition", core.SessionScheduledJobsFilename): "child",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(struct {
			Jobs []core.AgentCronJob `json:"jobs"`
		}{Jobs: []core.AgentCronJob{{ID: id}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	got := ScanScheduledJobs(root)
	if len(got) != len(jobs) {
		t.Fatalf("got %d jobs, want %d", len(got), len(jobs))
	}
	page, next := PageCronJobs(got, 1, 1)
	if len(page) != 1 || page[0].ID != "child" || next != 2 {
		t.Fatalf("page=%v next=%d", page, next)
	}
	page, next = PageCronJobs(got, 0, 0)
	if len(page) != 2 || next != 2 {
		t.Fatalf("unbounded page=%v next=%d", page, next)
	}
}

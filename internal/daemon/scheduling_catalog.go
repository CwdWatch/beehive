package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"

	"github.com/csmoke66/beehive/internal/core"
)

// ScanScheduledJobs returns jobs from every session-artifact partition. Each
// partition may contain its own jobs file and one level of child partitions.
// Unreadable or malformed artifacts are ignored, matching the passive catalog's
// best-effort scan behavior.
func ScanScheduledJobs(agentDir string) []core.AgentCronJob {
	entries, err := os.ReadDir(filepath.Join(agentDir, "session-artifacts"))
	if err != nil {
		return nil
	}
	jobs := make([]core.AgentCronJob, 0)
	for _, partition := range entries {
		if !partition.IsDir() {
			continue
		}
		for _, path := range ScheduledJobFiles(filepath.Join(agentDir, "session-artifacts", partition.Name())) {
			jobs = append(jobs, readScheduledJobsArtifact(path)...)
		}
	}
	return jobs
}

// ScheduledJobFiles lists a partition's jobs file and jobs files in its direct
// children. Deeper traversal is deliberately excluded: artifact partitioning
// stores per-session and per-child directories at this depth.
func ScheduledJobFiles(partition string) []string {
	paths := []string{filepath.Join(partition, core.SessionScheduledJobsFilename)}
	children, err := os.ReadDir(partition)
	if err == nil {
		for _, child := range children {
			if child.IsDir() {
				paths = append(paths, filepath.Join(partition, child.Name(), core.SessionScheduledJobsFilename))
			}
		}
	}
	out := paths[:0]
	for _, path := range paths {
		info, err := os.Stat(path)
		if err == nil && info.Mode().IsRegular() {
			out = append(out, path)
		}
	}
	return out
}

func readScheduledJobsArtifact(path string) []core.AgentCronJob {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var artifact struct {
		Jobs []core.AgentCronJob `json:"jobs"`
	}
	if json.Unmarshal(data, &artifact) != nil {
		return nil
	}
	return artifact.Jobs
}

// SortCronJobs orders jobs by next run time, with jobs lacking a next run last.
// Timestamp strings use the canonical ISO representation emitted by the store.
func SortCronJobs(jobs []core.AgentCronJob) {
	sort.SliceStable(jobs, func(i, j int) bool {
		left, right := jobs[i].NextRunAt, jobs[j].NextRunAt
		if left == nil {
			return false
		}
		if right == nil {
			return true
		}
		return *left < *right
	})
}

// PageCronJobs returns the requested offset/limit window and the next offset.
// A non-positive limit means all remaining rows; offsets outside the list clamp
// to its end. Returned jobs share no backing array with the input.
func PageCronJobs(jobs []core.AgentCronJob, offset, limit int) ([]core.AgentCronJob, int) {
	if offset < 0 {
		offset = 0
	}
	if offset > len(jobs) {
		offset = len(jobs)
	}
	end := len(jobs)
	if limit > 0 && limit < end-offset {
		end = offset + limit
	}
	page := append([]core.AgentCronJob(nil), jobs[offset:end]...)
	return page, end
}

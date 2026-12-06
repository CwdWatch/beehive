package daemon

import (
	"context"

	"github.com/csmoke66/beehive/internal/core"
)

// workerModelUsageStore sends model bills to the same writer as other worker rows.
// Child attribution and assistant lookup continue to use the session engine store.
type workerModelUsageStore struct {
	core.RlmChildUsageStore
	persist func(string, core.ModelUsage) error
}

func (s workerModelUsageStore) AppendModelUsage(ctx context.Context, sessionID string, usage core.ModelUsage) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.persist(sessionID, usage)
}

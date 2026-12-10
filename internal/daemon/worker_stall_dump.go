package daemon

import (
	"context"
	"fmt"
	"io"
	"os"
	"runtime/pprof"
	"time"
)

// A turn that writes nothing to its transcript for this long is treated as stalled.
var (
	turnStallAfter     = 15 * time.Minute
	turnStallCheckTick = time.Minute
)

// turnStalled reports a busy turn whose transcript has not changed for turnStallAfter.
func turnStalled(busy bool, lastWrite, now time.Time) bool {
	return busy && !lastWrite.IsZero() && now.Sub(lastWrite) >= turnStallAfter
}

// watchForStalledTurn writes one goroutine dump to out per stalled turn, so a hang leaves the
// evidence needed to fix it even when nobody is watching.
func (w *Worker) watchForStalledTurn(ctx context.Context, out io.Writer) {
	ticker := time.NewTicker(turnStallCheckTick)
	defer ticker.Stop()
	var dumpedFor time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		snapshot := w.coreSnapshot()
		busy, path := snapshot.Busy, snapshot.SessionFilePath
		if path == "" {
			continue
		}
		info, err := os.Stat(path)
		if err != nil || !turnStalled(busy, info.ModTime(), time.Now()) || info.ModTime().Equal(dumpedFor) {
			continue
		}
		dumpedFor = info.ModTime()
		fmt.Fprintf(out, "beehive: turn stalled since %s; goroutine dump follows\n", dumpedFor.UTC().Format(time.RFC3339))
		_ = pprof.Lookup("goroutine").WriteTo(out, 2)
	}
}

package daemon

import (
	"bufio"
	"encoding/json"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/db"
	"os"
	"path/filepath"
	"strings"
)

func openTestMailbox(path string) (*core.Mailbox, error) {
	d, err := db.OpenHome(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	id := filepath.Base(path)
	if strings.HasSuffix(path, ".jsonl.mailbox") {
		if f, err := os.Open(strings.TrimSuffix(path, ".mailbox")); err == nil {
			var header struct {
				ID string `json:"id"`
			}
			line, _ := bufio.NewReader(f).ReadBytes('\n')
			_ = f.Close()
			if json.Unmarshal(line, &header) == nil && header.ID != "" {
				id = header.ID
			}
		}
	}
	return core.OpenMailboxDB(d, id)
}

func openTestInputMailbox(store *SessionFile, loadLegacy func() ([]QueuedItem, []QueuedItem, error)) (*core.Mailbox, []QueuedItem, []QueuedItem, error) {
	return openInputMailbox(store, loadLegacy, filepath.Dir(store.Path))
}

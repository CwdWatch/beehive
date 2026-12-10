package daemon

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/db"
)

func init() {
	db.RegisterImporter(db.Importer{Area: "mailbox_legacy_inbox", Run: importLegacyInboxes})
}

// importLegacyInboxes transfers the old unread inbox into its session mailbox.
// A mailbox marker makes the transfer safe to repeat if a rename is interrupted.
func importLegacyInboxes(ctx context.Context, home string, d *db.DB) error {
	root := filepath.Join(home, "session-artifacts")
	return filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if os.IsNotExist(walkErr) && path == root {
			return nil
		}
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() || entry.Name() != core.InboxJournalFile {
			return nil
		}
		dir := filepath.Dir(path)
		messages, err := readLegacySessionInbox(dir)
		if err != nil {
			return err
		}
		if len(messages) != 0 {
			// SessionArtifactDirForLog places artifacts beside the log directory.
			base := filepath.Dir(filepath.Dir(dir))
			matches, err := filepath.Glob(filepath.Join(base, "*", filepath.Base(dir)+".jsonl"))
			if err != nil {
				return err
			}
			if len(matches) == 0 {
				fmt.Fprintf(os.Stderr, "beehive: archived orphan inbox %s (session log missing)\n", path)
				goto archive
			}
			if len(matches) != 1 {
				return fmt.Errorf("inbox %s: expected one session log, found %d", path, len(matches))
			}
			log := matches[0]
			headerLine, readErr := readFirstLineBounded(log, SessionListHeaderReadMaxBytes)
			header, ok := parseSessionHeaderLine(string(headerLine))
			ok = ok && readErr
			if !ok {
				header.ID = strings.TrimSuffix(filepath.Base(log), filepath.Ext(log))
				fmt.Fprintf(os.Stderr, "beehive: inbox session %s has no header; using filename id %s\n", log, header.ID)
			}
			mailbox, err := core.OpenMailboxDB(d, header.ID)
			if err != nil {
				return err
			}
			err = importLegacyInbox(mailbox, log, messages)
			closeErr := mailbox.Close()
			if err != nil {
				return err
			}
			if closeErr != nil {
				return closeErr
			}
		}
	archive:
		rel, err := filepath.Rel(home, path)
		if err != nil {
			return err
		}
		dest := filepath.Join(db.LegacyDir(home, "mailbox_legacy_inbox"), rel)
		if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			return err
		}
		return os.Rename(path, dest)
	})
}

func importLegacyInbox(mailbox *core.Mailbox, log string, messages []core.InboxMessage) error {
	if mailbox.LegacyImported("inbox-journal") {
		return nil
	}
	f, err := os.Open(log)
	if err != nil {
		return err
	}
	defer f.Close()
	read := make(map[string]bool)
	reader := bufio.NewReader(f)
	for {
		line, readErr := reader.ReadBytes('\n')
		var row SessionStoreEntry
		if json.Unmarshal(line, &row) == nil && row.Type == "message" {
			var message struct {
				Role string `json:"role"`
			}
			if json.Unmarshal(row.Fields["message"], &message) == nil && message.Role == "toolResult" {
				var ids []string
				if json.Unmarshal(row.Fields["inputIds"], &ids) == nil {
					for _, id := range ids {
						read[id] = true
					}
				}
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	var inputs []core.Input
	for _, message := range messages {
		meta, _ := message.Meta.(map[string]any)
		id := ""
		if message.Class == core.InboxClassAgentMessage {
			id, _ = meta["id"].(string)
		}
		if message.Class == core.InboxClassHeartbeat {
			id, _ = meta["mailboxInputId"].(string)
		}
		if id == "" {
			sum := sha256.Sum256([]byte(log + ":" + message.ID))
			id = fmt.Sprintf("legacy-inbox:%x", sum)
		}
		if read[id] || mailbox.Withdrawn(id) {
			continue
		}
		notice := core.InboxNotice{Class: message.Class, Sender: message.Sender, Text: message.Text, Meta: message.Meta}
		data, err := json.Marshal(mailboxInboxNotice{Notice: notice, WithoutWake: true, ArrivedAtMS: message.ArrivedAtMS})
		if err != nil {
			return err
		}
		input := core.Input{ID: id, Kind: "inbox", Lane: LaneSteering.String(), Message: data}
		inputs = append(inputs, input)
	}
	return mailbox.RestoreLegacyUnreadMany(inputs, "inbox-journal")
}

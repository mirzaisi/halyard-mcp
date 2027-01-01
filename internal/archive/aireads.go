package archive

import (
	"context"
	"sort"
)

// MaxAIClientName caps the client name stored with a read (halyard-mcp
// reports what the AI client called itself; internal/reader caps it too).
const MaxAIClientName = 120

// RecordAIReads adds one ai_reads row per chat: at (Unix milliseconds) the
// AI client read messages[chat] messages of that chat with tool. Names and
// counts only; the table never holds message text. Chats are written in
// sorted order, so the rows of one answer are in a stable order.
func RecordAIReads(ctx context.Context, ex execer, at int64, client, tool string, messages map[string]int) error {
	if r := []rune(client); len(r) > MaxAIClientName {
		client = string(r[:MaxAIClientName])
	}
	chats := make([]string, 0, len(messages))
	for c := range messages {
		chats = append(chats, c)
	}
	sort.Strings(chats)
	for _, c := range chats {
		if _, err := ex.ExecContext(ctx, `INSERT INTO ai_reads (at, client, chat, tool, messages) VALUES (?, ?, ?, ?, ?)`,
			at, client, c, tool, messages[c]); err != nil {
			return err
		}
	}
	return nil
}

package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"

	synapseadmin "github.com/happyx94/synapse-admin-go"
)

type messageEvent struct {
	EventID        string `json:"event_id"`
	Type           string `json:"type"`
	Sender         string `json:"sender"`
	OriginServerTS int64  `json:"origin_server_ts"`
	Content        struct {
		Body any `json:"body"`
	} `json:"content"`
}

func roomsMessages(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<room-id>"); err != nil {
		return err
	}
	if err := roomID(args[0]); err != nil {
		return err
	}
	dir := str(fs, "dir")
	if dir != "b" && dir != "f" {
		return usagef("--dir must be b or f")
	}
	limit := intFlag(fs, "limit")
	if limit <= 0 {
		return usagef("--limit must be positive")
	}
	opts := &synapseadmin.RoomMessagesOptions{From: str(fs, "from"), Dir: dir, Limit: limit}
	filter := map[string]any{}
	if t := splitList(str(fs, "type")); len(t) > 0 {
		filter["types"] = t
	}
	if s := splitList(str(fs, "sender")); len(s) > 0 {
		filter["senders"] = s
	}
	if len(filter) > 0 {
		opts.Filter = filter
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	page, err := c.Rooms.Messages(ctx, args[0], opts)
	if err != nil {
		return err
	}
	if page.Chunk == nil {
		page.Chunk = []json.RawMessage{}
	}
	if a.json {
		return printJSON(a.env.Stdout, page)
	}
	t := newTable(a.env.Stdout, "TIME", "SENDER", "TYPE", "BODY")
	for _, raw := range page.Chunk {
		var e messageEvent
		if err := json.Unmarshal(raw, &e); err != nil {
			return fmt.Errorf("decoding event: %w", err)
		}
		body := ""
		if s, ok := e.Content.Body.(string); ok {
			if r := []rune(s); len(r) > 120 {
				s = string(r[:117]) + "..."
			}
			body = s
		}
		t.row(msTime(e.OriginServerTS), e.Sender, e.Type, body)
	}
	if err := t.flush(); err != nil {
		return err
	}
	if page.End != "" {
		fmt.Fprintf(a.env.Stderr, "next page: --from %s\n", clean(page.End))
	}
	return nil
}

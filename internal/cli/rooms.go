package cli

import (
	"context"
	"flag"
	"fmt"
	"strings"
	"time"

	synapseadmin "github.com/happyx94/synapse-admin-go"
)

func roomsGroup() *group {
	return &group{
		name:  "rooms",
		short: "list, show, block and delete rooms; purge room history",
		commands: []*command{
			{
				name:  "list",
				short: "List rooms known to the server.",
				flags: func(fs *flag.FlagSet) {
					fs.String("search", "", "match room name, alias or ID")
					fs.String("order-by", "", "sort field, e.g. name, joined_members, state_events")
					fs.String("dir", "", "f (default) or b")
					fs.Var(&triBool{}, "public", "true: only rooms in the directory, false: none of them")
					fs.Var(&triBool{}, "empty", "true: only rooms with no joined members, false: none of them")
					fs.Int("limit", 0, "stop after this many rooms (0: all)")
				},
				run: roomsList,
			},
			{name: "show", args: "<room-id>", short: "Show room details.", run: roomsShow},
			{name: "members", args: "<room-id>", short: "List joined members.", run: roomsMembers},
			{
				name:  "delete",
				args:  "<room-id>",
				short: "Shut down and purge a room. Needs --yes. Prints the delete ID, or with --wait the final status.",
				flags: func(fs *flag.FlagSet) {
					fs.Bool("yes", false, "confirm")
					fs.Bool("block", false, "block future joins to the room")
					fs.Bool("no-purge", false, "keep the room's history in the database")
					fs.Bool("force-purge", false, "purge even if local users could not be kicked")
					fs.String("message", "", "message shown to moved users (with --new-room-user)")
					fs.String("new-room-user", "", "create a new room owned by this user and move local users there")
					fs.String("new-room-name", "", "name for the new room")
					fs.Bool("wait", false, "wait until the deletion finishes")
					fs.Duration("poll", 2*time.Second, "status poll interval with --wait")
				},
				run: roomsDelete,
			},
			{
				name:  "delete-status",
				args:  "<delete-id> | --room <room-id>",
				short: "Show the status of a room deletion.",
				flags: func(fs *flag.FlagSet) {
					fs.String("room", "", "list every deletion Synapse remembers for this room")
				},
				run: roomsDeleteStatus,
			},
			{
				name:  "purge-history",
				args:  "<room-id>",
				short: "Purge old events from a room. Needs --yes and --before or --event. Prints the purge ID, or with --wait the final status.",
				flags: func(fs *flag.FlagSet) {
					fs.Bool("yes", false, "confirm")
					fs.String("before", "", "purge events received before this time: RFC 3339, YYYY-MM-DD, Unix ms, or an age like 90d")
					fs.String("event", "", "purge events before this event ID ($...); the event itself is kept")
					fs.Bool("delete-local", false, "also purge events sent by local users (kept by default)")
					fs.Bool("wait", false, "wait until the purge finishes")
					fs.Duration("poll", 2*time.Second, "status poll interval with --wait")
				},
				run: roomsPurgeHistory,
			},
			{name: "purge-status", args: "<purge-id>", short: "Show the status of a history purge.", run: roomsPurgeStatus},
			{name: "block", args: "<room-id>", short: "Block joins to a room.", run: roomsBlock(true)},
			{name: "unblock", args: "<room-id>", short: "Unblock a room.", run: roomsBlock(false)},
		},
	}
}

func roomsList(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 0, "no arguments"); err != nil {
		return err
	}
	limit := intFlag(fs, "limit")
	if limit < 0 {
		return usagef("--limit must be 0 or more")
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	opts := &synapseadmin.ListRoomsOptions{
		SearchTerm:  str(fs, "search"),
		OrderBy:     str(fs, "order-by"),
		Dir:         str(fs, "dir"),
		PublicRooms: tri(fs, "public"),
		EmptyRooms:  tri(fs, "empty"),
		Limit:       pageSize(limit),
	}
	rooms := []synapseadmin.Room{}
	for r, err := range c.Rooms.All(ctx, opts) {
		if err != nil {
			return err
		}
		rooms = append(rooms, r)
		if limit > 0 && len(rooms) >= limit {
			break
		}
	}
	if a.json {
		return printJSON(a.env.Stdout, rooms)
	}
	t := newTable(a.env.Stdout, "ROOM ID", "NAME", "ALIAS", "MEMBERS", "LOCAL", "PUBLIC", "ENCRYPTION")
	for _, r := range rooms {
		t.row(r.RoomID, r.Name, r.CanonicalAlias, r.JoinedMembers, r.JoinedLocalMembers, yesNo(r.Public), r.Encryption)
	}
	return t.flush()
}

// roomID checks that s looks like a room ID; the admin API doesn't take aliases.
func roomID(s string) error {
	if !strings.HasPrefix(s, "!") {
		return usagef("want a room ID (!...), not %q; aliases aren't accepted here", s)
	}
	return nil
}

func roomsShow(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<room-id>"); err != nil {
		return err
	}
	if err := roomID(args[0]); err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	r, err := c.Rooms.Get(ctx, args[0])
	if err != nil {
		return err
	}
	if a.json {
		return printJSON(a.env.Stdout, r)
	}
	return kv(a.env.Stdout,
		"room", r.RoomID,
		"name", r.Name,
		"topic", r.Topic,
		"alias", r.CanonicalAlias,
		"creator", r.Creator,
		"version", r.Version,
		"type", r.RoomType,
		"members", r.JoinedMembers,
		"local members", r.JoinedLocalMembers,
		"local devices", r.JoinedLocalDevices,
		"public", yesNo(r.Public),
		"federatable", yesNo(r.Federatable),
		"encryption", r.Encryption,
		"join rules", r.JoinRules,
		"guest access", r.GuestAccess,
		"history visibility", r.HistoryVisibility,
		"state events", r.StateEvents,
		"tombstoned", yesNo(r.Tombstoned),
		"replacement", r.ReplacementRoom,
	)
}

func roomsMembers(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<room-id>"); err != nil {
		return err
	}
	if err := roomID(args[0]); err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	m, err := c.Rooms.Members(ctx, args[0])
	if err != nil {
		return err
	}
	if m == nil {
		m = []string{}
	}
	if a.json {
		return printJSON(a.env.Stdout, m)
	}
	for _, u := range m {
		fmt.Fprintln(a.env.Stdout, u)
	}
	return nil
}

func roomsDelete(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<room-id>"); err != nil {
		return err
	}
	room := args[0]
	if err := roomID(room); err != nil {
		return err
	}
	if !boolFlag(fs, "yes") {
		return usagef("deleting %s cannot be undone; pass --yes", room)
	}
	poll := fs.Lookup("poll").Value.(flag.Getter).Get().(time.Duration)
	if poll <= 0 {
		return usagef("--poll must be positive")
	}
	if boolFlag(fs, "no-purge") && boolFlag(fs, "force-purge") {
		return usagef("--no-purge and --force-purge conflict")
	}
	if str(fs, "new-room-user") == "" && (str(fs, "message") != "" || str(fs, "new-room-name") != "") {
		return usagef("--message and --new-room-name only apply with --new-room-user")
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	req := synapseadmin.DeleteRoomRequest{
		Block:         boolFlag(fs, "block"),
		ForcePurge:    boolFlag(fs, "force-purge"),
		Message:       str(fs, "message"),
		NewRoomUserID: str(fs, "new-room-user"),
		RoomName:      str(fs, "new-room-name"),
	}
	if boolFlag(fs, "no-purge") {
		f := false
		req.Purge = &f
	}
	id, err := c.Rooms.Delete(ctx, room, req)
	if err != nil {
		return err
	}
	if !boolFlag(fs, "wait") {
		return a.done(map[string]any{"room_id": room, "delete_id": id}, "%s", id)
	}
	fmt.Fprintf(a.env.Stderr, "delete ID %s, waiting\n", id)
	for {
		st, err := c.Rooms.DeleteStatus(ctx, id)
		if err != nil {
			return err
		}
		if st.Done() {
			if st.RoomID == "" {
				st.RoomID = room
			}
			if err := printDeleteStatus(a, []synapseadmin.DeleteStatus{*st}, true); err != nil {
				return err
			}
			if st.Status == synapseadmin.DeleteStatusFailed {
				return fmt.Errorf("deletion %s failed: %s", id, st.Error)
			}
			return nil
		}
		if err := a.env.Sleep(ctx, poll); err != nil {
			return err
		}
	}
}

func roomsDeleteStatus(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	room := str(fs, "room")
	if (room == "") == (len(args) == 0) || len(args) > 1 {
		return usagef("give a delete ID or --room, not both")
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	var list []synapseadmin.DeleteStatus
	if room != "" {
		if err := roomID(room); err != nil {
			return err
		}
		list, err = c.Rooms.DeleteStatusesForRoom(ctx, room)
		if isNotFound(err) {
			// Synapse answers 404 when it has no delete tasks for the room.
			list, err = nil, nil
		}
		if err != nil {
			return err
		}
		for i := range list {
			if list[i].RoomID == "" {
				list[i].RoomID = room
			}
		}
	} else {
		st, err := c.Rooms.DeleteStatus(ctx, args[0])
		if err != nil {
			return err
		}
		list = []synapseadmin.DeleteStatus{*st}
	}
	if list == nil {
		list = []synapseadmin.DeleteStatus{}
	}
	return printDeleteStatus(a, list, room == "")
}

// printDeleteStatus prints one status (single) or a list.
func printDeleteStatus(a *app, list []synapseadmin.DeleteStatus, single bool) error {
	for i := range list {
		sr := &list[i].ShutdownRoom
		for _, p := range []*[]string{&sr.KickedUsers, &sr.FailedToKickUsers, &sr.LocalAliases} {
			if *p == nil {
				*p = []string{}
			}
		}
	}
	if a.json {
		if single && len(list) == 1 {
			return printJSON(a.env.Stdout, list[0])
		}
		return printJSON(a.env.Stdout, list)
	}
	t := newTable(a.env.Stdout, "DELETE ID", "ROOM ID", "STATUS", "KICKED", "FAILED TO KICK", "NEW ROOM", "ERROR")
	for _, s := range list {
		t.row(s.DeleteID, s.RoomID, s.Status, len(s.ShutdownRoom.KickedUsers),
			len(s.ShutdownRoom.FailedToKickUsers), s.ShutdownRoom.NewRoomID, s.Error)
	}
	return t.flush()
}

func roomsBlock(block bool) func(context.Context, *app, *flag.FlagSet, []string) error {
	return func(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
		if err := wantArgs(args, 1, "<room-id>"); err != nil {
			return err
		}
		if err := roomID(args[0]); err != nil {
			return err
		}
		c, err := a.api()
		if err != nil {
			return err
		}
		if err := c.Rooms.SetBlocked(ctx, args[0], block); err != nil {
			return err
		}
		word := "unblocked"
		if block {
			word = "blocked"
		}
		return a.done(map[string]any{"room_id": args[0], "blocked": block}, "%s %s", word, args[0])
	}
}

// purgeResult is what purge-history and purge-status print with --json.
type purgeResult struct {
	PurgeID string `json:"purge_id"`
	RoomID  string `json:"room_id,omitempty"`
	Status  string `json:"status,omitempty"`
	Error   string `json:"error,omitempty"`
}

func roomsPurgeHistory(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<room-id>"); err != nil {
		return err
	}
	room := args[0]
	if err := roomID(room); err != nil {
		return err
	}
	before, event := strings.TrimSpace(str(fs, "before")), strings.TrimSpace(str(fs, "event"))
	if (before == "") == (event == "") {
		return usagef("give exactly one of --before and --event")
	}
	req := synapseadmin.PurgeHistoryRequest{DeleteLocalEvents: boolFlag(fs, "delete-local")}
	var scope string
	if event != "" {
		if !strings.HasPrefix(event, "$") {
			return usagef("--event wants an event ID ($...), got %q", event)
		}
		req.PurgeUpToEventID = event
		scope = "before event " + event
	} else {
		t, err := parseAgo(before, time.Now())
		if err != nil {
			return usagef("--before: %v", err)
		}
		if t.UnixMilli() < 1e11 {
			// Also catches Unix seconds passed as milliseconds.
			return usagef("--before %q is before 1973; pass Unix milliseconds, not seconds", before)
		}
		req.PurgeUpToTS = t.UnixMilli()
		scope = "received before " + t.UTC().Format(time.RFC3339)
	}
	who := "remote users' events"
	if req.DeleteLocalEvents {
		who = "all events, local users' too,"
	}
	if !boolFlag(fs, "yes") {
		return usagef("this purges %s in %s %s and can't be undone; pass --yes", who, room, scope)
	}
	poll := fs.Lookup("poll").Value.(flag.Getter).Get().(time.Duration)
	if poll <= 0 {
		return usagef("--poll must be positive")
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	id, err := c.Rooms.PurgeHistory(ctx, room, req)
	if err != nil {
		if req.PurgeUpToTS != 0 && isNotFound(err) {
			return fmt.Errorf("nothing to purge: no event in %s is that old (%w)", room, err)
		}
		return err
	}
	if !boolFlag(fs, "wait") {
		return a.done(purgeResult{PurgeID: id, RoomID: room}, "%s", id)
	}
	fmt.Fprintf(a.env.Stderr, "purge ID %s, waiting\n", id)
	for {
		st, err := c.Rooms.PurgeHistoryStatus(ctx, id)
		if err != nil {
			return err
		}
		if st.Done() {
			p := purgeResult{PurgeID: id, RoomID: room, Status: st.Status, Error: st.Error}
			if err := printPurgeStatus(a, p); err != nil {
				return err
			}
			if st.Status == synapseadmin.PurgeStatusFailed {
				return purgeFailed(p)
			}
			if !req.DeleteLocalEvents {
				fmt.Fprintln(a.env.Stderr, "events sent by local users were kept; add --delete-local to purge them too")
			}
			return nil
		}
		if err := a.env.Sleep(ctx, poll); err != nil {
			return err
		}
	}
}

func roomsPurgeStatus(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<purge-id>"); err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	st, err := c.Rooms.PurgeHistoryStatus(ctx, args[0])
	if err != nil {
		return err
	}
	return printPurgeStatus(a, purgeResult{PurgeID: args[0], Status: st.Status, Error: st.Error})
}

// printPurgeStatus prints a purge's state.
func printPurgeStatus(a *app, p purgeResult) error {
	if a.json {
		return printJSON(a.env.Stdout, p)
	}
	pairs := []any{"purge", p.PurgeID}
	if p.RoomID != "" {
		pairs = append(pairs, "room", p.RoomID)
	}
	pairs = append(pairs, "status", p.Status)
	if p.Error != "" {
		pairs = append(pairs, "error", p.Error)
	}
	return kv(a.env.Stdout, pairs...)
}

func purgeFailed(p purgeResult) error {
	if p.Error == "" {
		return fmt.Errorf("purge %s failed", p.PurgeID)
	}
	return fmt.Errorf("purge %s failed: %s", p.PurgeID, p.Error)
}

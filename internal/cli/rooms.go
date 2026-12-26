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
		short: "list, show, block and delete rooms",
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

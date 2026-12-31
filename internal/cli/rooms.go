package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"strconv"
	"strings"
	"time"

	synapseadmin "github.com/happyx94/synapse-admin-go"
)

func roomsGroup() *group {
	g := &group{
		name:  "rooms",
		short: "list, show, join, block, upgrade and delete rooms; read and purge room history; extremities",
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
			{
				name:  "upgrade",
				args:  "<room-id>",
				short: "Replace a room with one of another room version. Needs --yes. Prints the new room ID. From v12 the token's user becomes the new room's creator; keep the old owner on top with --creators.",
				flags: func(fs *flag.FlagSet) {
					fs.Bool("yes", false, "confirm")
					fs.String("to", "", "room version for the new room (default: the server's default)")
					fs.Bool("make-admin", false, "first make the token's user a room admin and join it (needs a local room admin); stays that way if the upgrade fails")
					fs.String("creators", "", "comma-separated extra creators for the new room (room version 12+)")
					fs.Bool("allow-downgrade", false, "allow a lower room version than the current one")
				},
				run: roomsUpgrade,
			},
			{
				name:  "join",
				args:  "<room-id|alias>",
				short: "Join the token's user to a room, accepting an invite if there is one. With --user, force-join that local user instead; for a non-public room the token's user must be in it and allowed to invite.",
				flags: func(fs *flag.FlagSet) {
					fs.String("user", "", "local user to force-join")
					fs.String("via", "", "comma-separated servers to join a room ID through, when this server isn't in it (ignored for aliases)")
				},
				run: roomsJoin,
			},
			{
				name:  "make-admin",
				args:  "<room-id|alias>",
				short: "Give a local user the power level of the room's most powerful local member, sent by that member. Private rooms also get an invite. Defaults to the token's user.",
				flags: func(fs *flag.FlagSet) {
					fs.String("user", "", "local user to promote (default: the token's user)")
				},
				run: roomsMakeAdmin,
			},
			{name: "block", args: "<room-id>", short: "Block joins to a room.", run: roomsBlock(true)},
			{name: "unblock", args: "<room-id>", short: "Unblock a room.", run: roomsBlock(false)},
			{
				name:  "messages",
				args:  "<room-id>",
				short: "Print one page of a room's events, newest first. The token for the next page goes to stderr.",
				flags: func(fs *flag.FlagSet) {
					fs.String("dir", "b", "b (newest first) or f (oldest first)")
					fs.Int("limit", 20, "events per page")
					fs.String("from", "", "page token from an earlier call")
					fs.String("type", "", "comma separated event types to keep, e.g. m.room.message")
					fs.String("sender", "", "comma separated senders to keep")
				},
				run: roomsMessages,
			},
		},
	}
	g.commands = append(g.commands, roomHealthCommands()...)
	return g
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

type upgradeResult struct {
	RoomID          string `json:"room_id"`
	OldVersion      string `json:"old_version"`
	NewVersion      string `json:"new_version"`
	ReplacementRoom string `json:"replacement_room"`
}

func roomsUpgrade(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<room-id>"); err != nil {
		return err
	}
	room := args[0]
	if err := roomID(room); err != nil {
		return err
	}
	var creators []string
	for _, u := range strings.Split(str(fs, "creators"), ",") {
		if u = strings.TrimSpace(u); u == "" {
			continue
		}
		if !strings.HasPrefix(u, "@") || !strings.Contains(u, ":") {
			return usagef("--creators wants user IDs like @alice:example.org, got %q", u)
		}
		creators = append(creators, u)
	}
	to := strings.TrimSpace(str(fs, "to"))
	if !boolFlag(fs, "yes") {
		return usagef("upgrading %s tombstones it and can't be undone; members have to move to the new room; pass --yes", room)
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	rv, err := c.Server.RoomVersions(ctx)
	if err != nil {
		return err
	}
	explicit := to != ""
	if !explicit {
		to = rv.Default
	}
	if !rv.IsAvailable(to) {
		return fmt.Errorf("the server can't create room version %q; it supports %s", to, strings.Join(rv.Sorted(), ", "))
	}
	if !rv.IsStable(to) {
		fmt.Fprintf(a.env.Stderr, "warning: room version %s is marked %s on this server\n", to, clean(rv.Available[to]))
	}
	d, err := c.Rooms.Get(ctx, room)
	if err != nil {
		return err
	}
	if repl, ok, err := tombstone(ctx, c, room); err != nil {
		return err
	} else if ok || d.Tombstoned {
		if repl == "" {
			repl = d.ReplacementRoom
		}
		return fmt.Errorf("%s was already upgraded; its replacement is %s", room, repl)
	}
	if d.Version == to {
		if explicit {
			return fmt.Errorf("%s is already room version %s", room, to)
		}
		return fmt.Errorf("%s is already on the server default, version %s; pass --to", room, to)
	}
	cur, curOK := roomVersionNumber(d.Version)
	if tgt, ok := roomVersionNumber(to); ok && curOK && tgt < cur && !boolFlag(fs, "allow-downgrade") {
		if !explicit {
			return fmt.Errorf("the server default, version %s, is older than %s's version %s; pass --to", to, room, d.Version)
		}
		return fmt.Errorf("version %s is older than %s's version %s; pass --allow-downgrade to do it anyway", to, room, d.Version)
	}
	if tgt, ok := roomVersionNumber(to); ok && tgt < 12 && len(creators) > 0 {
		return usagef("--creators needs room version 12 or later; %s would ignore it", to)
	}
	if tgt, ok := roomVersionNumber(to); (!ok || tgt >= 12) && len(creators) == 0 {
		owner := d.Creator
		if owner == "" {
			owner = "the old owner"
		}
		fmt.Fprintf(a.env.Stderr, "warning: in version %s the token's user becomes the room's creator and outranks %s; add --creators to keep them on top\n", to, owner)
	}
	madeAdmin := false
	if boolFlag(fs, "make-admin") {
		if err := c.Rooms.MakeRoomAdmin(ctx, room, ""); err != nil {
			return fmt.Errorf("make the token's user a room admin: %w", err)
		}
		madeAdmin = true
		if _, err := c.Rooms.JoinSelf(ctx, room); err != nil {
			return fmt.Errorf("join the token's user to the room (it now has power level 100 there): %w", err)
		}
	}
	newID, err := c.Rooms.Upgrade(ctx, room, synapseadmin.UpgradeRoomRequest{NewVersion: to, AdditionalCreators: creators})
	if err != nil {
		if madeAdmin {
			return fmt.Errorf("%w (note: the token's user is now joined to %s with power level 100)", err, room)
		}
		if synapseadmin.IsForbidden(err) {
			return fmt.Errorf("%w (the token's user must be in the room and allowed to send m.room.tombstone; --make-admin can arrange that)", err)
		}
		return err
	}
	fmt.Fprintf(a.env.Stderr, "upgraded %s from version %s to %s; members move when their clients follow the tombstone\n", room, clean(d.Version), to)
	return a.done(upgradeResult{RoomID: room, OldVersion: d.Version, NewVersion: to, ReplacementRoom: newID}, "%s", clean(newID))
}

// tombstone reads the room's current m.room.tombstone, which the admin
// room details only show once background stats catch up.
func tombstone(ctx context.Context, c *synapseadmin.Client, room string) (replacement string, ok bool, err error) {
	st, err := c.Rooms.State(ctx, room)
	if err != nil {
		return "", false, err
	}
	for _, raw := range st {
		var ev struct {
			Type     string  `json:"type"`
			StateKey *string `json:"state_key"`
			Content  struct {
				ReplacementRoom string `json:"replacement_room"`
			} `json:"content"`
		}
		if json.Unmarshal(raw, &ev) == nil && ev.Type == "m.room.tombstone" && ev.StateKey != nil && *ev.StateKey == "" {
			return ev.Content.ReplacementRoom, true, nil
		}
	}
	return "", false, nil
}

// roomVersionNumber parses plain numeric room versions like "11".
func roomVersionNumber(v string) (int, bool) {
	if v == "" || len(v) > 6 || (len(v) > 1 && v[0] == '0') {
		return 0, false
	}
	n, err := strconv.Atoi(v)
	return n, err == nil && n >= 0
}

func roomOrAlias(s string) error {
	if !strings.HasPrefix(s, "!") && !strings.HasPrefix(s, "#") {
		return usagef("want a room ID (!...) or alias (#...), not %q", s)
	}
	return nil
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func roomsJoin(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<room-id|alias>"); err != nil {
		return err
	}
	if err := roomOrAlias(args[0]); err != nil {
		return err
	}
	user, via := str(fs, "user"), splitList(str(fs, "via"))
	c, err := a.api()
	if err != nil {
		return err
	}
	var joined string
	if user != "" {
		joined, err = c.Rooms.JoinUser(ctx, args[0], user, via...)
	} else {
		joined, err = c.Rooms.JoinSelf(ctx, args[0], via...)
	}
	if err != nil {
		if user == "" && synapseadmin.IsForbidden(err) {
			return fmt.Errorf("%w (for a private room run \"hsadm rooms make-admin\" first; it sends an invite)", err)
		}
		return err
	}
	who := user
	if who == "" {
		who = "the token's user"
	}
	out := map[string]any{"room_id": joined}
	if user != "" {
		out["user_id"] = user
	}
	return a.done(out, "joined %s to %s", clean(who), clean(joined))
}

func roomsMakeAdmin(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<room-id|alias>"); err != nil {
		return err
	}
	if err := roomOrAlias(args[0]); err != nil {
		return err
	}
	user := str(fs, "user")
	c, err := a.api()
	if err != nil {
		return err
	}
	if err := c.Rooms.MakeRoomAdmin(ctx, args[0], user); err != nil {
		return err
	}
	who := user
	if who == "" {
		who = "the token's user"
	}
	out := map[string]any{"room_id": args[0], "room_admin": true}
	if user != "" {
		out["user_id"] = user
	}
	return a.done(out, "made %s a room admin in %s", clean(who), clean(args[0]))
}

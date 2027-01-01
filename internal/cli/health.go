package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"strings"
	"time"

	synapseadmin "github.com/happyx94/synapse-admin-go"
)

// statsGroup answers "what is using the space": media per user and the
// largest rooms in the database.
func statsGroup() *group {
	return &group{
		name:  "stats",
		short: "media use per user and the largest rooms in the database",
		commands: []*command{
			{
				name:  "media",
				short: "List local users by the media they uploaded, largest first.",
				flags: func(fs *flag.FlagSet) {
					fs.String("order-by", synapseadmin.MediaStatsOrderMediaLength, "media_length, media_count, user_id or displayname")
					fs.String("dir", "", "f (ascending) or b; default b for media_length and media_count, f otherwise")
					fs.String("since", "", "count only media uploaded since: an age like 30d, RFC 3339, YYYY-MM-DD or Unix ms")
					fs.String("until", "", "count only media uploaded up to this time, same formats")
					fs.String("search", "", "match part of the user ID localpart or display name")
					fs.Int("limit", 20, "stop after this many users (0: all)")
				},
				run: statsMedia,
			},
			{
				name:  "rooms",
				short: "List the 10 rooms using the most database space (PostgreSQL only; media not counted).",
				run:   statsRooms,
			},
		},
	}
}

func statsMedia(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 0, "no arguments"); err != nil {
		return err
	}
	limit := intFlag(fs, "limit")
	if limit < 0 {
		return usagef("--limit must be 0 or more")
	}
	order := str(fs, "order-by")
	switch order {
	case synapseadmin.MediaStatsOrderMediaLength, synapseadmin.MediaStatsOrderMediaCount,
		synapseadmin.MediaStatsOrderUserID, synapseadmin.MediaStatsOrderDisplayName:
	default:
		return usagef("--order-by wants media_length, media_count, user_id or displayname, not %q", order)
	}
	dir := str(fs, "dir")
	switch dir {
	case "f", "b":
	case "":
		// Synapse sorts sizes and counts smallest first; nobody asks for that.
		if order == synapseadmin.MediaStatsOrderMediaLength || order == synapseadmin.MediaStatsOrderMediaCount {
			dir = "b"
		}
	default:
		return usagef("--dir wants f or b, not %q", dir)
	}
	now := time.Now()
	opts := &synapseadmin.UserMediaStatsOptions{
		OrderBy:    order,
		Dir:        dir,
		SearchTerm: str(fs, "search"),
		Limit:      pageSize(limit),
	}
	if s := strings.TrimSpace(str(fs, "since")); s != "" {
		t, err := parseAgo(s, now)
		if err != nil {
			return usagef("--since: %v", err)
		}
		opts.FromTS = t.UnixMilli()
	}
	if s := strings.TrimSpace(str(fs, "until")); s != "" {
		t, err := parseAgo(s, now)
		if err != nil {
			return usagef("--until: %v", err)
		}
		opts.UntilTS = t.UnixMilli()
	}
	if opts.FromTS > 0 && opts.UntilTS > 0 && opts.UntilTS <= opts.FromTS {
		return usagef("--until must be after --since")
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	items := []synapseadmin.UserMediaStats{}
	for u, err := range c.Statistics.AllUsersMedia(ctx, opts) {
		if err != nil {
			return err
		}
		items = append(items, u)
		if limit > 0 && len(items) >= limit {
			break
		}
	}
	if a.json {
		return printJSON(a.env.Stdout, items)
	}
	t := newTable(a.env.Stdout, "USER", "DISPLAY NAME", "FILES", "SIZE")
	for _, u := range items {
		t.row(u.UserID, u.DisplayName, u.MediaCount, humanBytes(u.MediaLength))
	}
	return t.flush()
}

func statsRooms(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 0, "no arguments"); err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	rooms, err := c.Statistics.LargestRooms(ctx)
	if err != nil {
		var e *synapseadmin.Error
		if errors.As(err, &e) && e.StatusCode == http.StatusBadRequest && strings.Contains(e.Message, "PostgreSQL") {
			return fmt.Errorf("%w (room sizes come from PostgreSQL statistics; SQLite servers don't have them)", err)
		}
		return err
	}
	if rooms == nil {
		rooms = []synapseadmin.RoomSize{}
	}
	if a.json {
		return printJSON(a.env.Stdout, rooms)
	}
	t := newTable(a.env.Stdout, "ROOM ID", "ESTIMATED SIZE")
	for _, r := range rooms {
		t.row(r.RoomID, humanBytes(r.EstimatedSize))
	}
	return t.flush()
}

// roomHealthCommands are the forward extremity commands. A room with many
// forward extremities gets slow to send into and to compute state for.
func roomHealthCommands() []*command {
	return []*command{
		{
			name:  "extremities",
			args:  "<room-id|alias>",
			short: "List a room's forward extremities. More than a handful makes the room slow.",
			run:   roomsExtremities,
		},
		{
			name:  "delete-extremities",
			args:  "<room-id|alias>",
			short: "Delete a room's extra forward extremities. Needs --yes. Not for cron jobs: see synapse issue 1760.",
			flags: func(fs *flag.FlagSet) {
				fs.Bool("yes", false, "confirm")
			},
			run: roomsDeleteExtremities,
		},
	}
}

func roomsExtremities(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<room-id|alias>"); err != nil {
		return err
	}
	if err := roomOrAlias(args[0]); err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	ex, err := c.Rooms.ForwardExtremities(ctx, args[0])
	if err != nil {
		return err
	}
	if ex == nil {
		ex = []synapseadmin.ForwardExtremity{}
	}
	if a.json {
		return printJSON(a.env.Stdout, ex)
	}
	t := newTable(a.env.Stdout, "EVENT ID", "DEPTH", "STATE GROUP", "RECEIVED")
	for _, e := range ex {
		t.row(e.EventID, e.Depth, e.StateGroup, msTime(e.ReceivedTS))
	}
	if err := t.flush(); err != nil {
		return err
	}
	_, err = fmt.Fprintf(a.env.Stdout, "%d forward extremities\n", len(ex))
	return err
}

func roomsDeleteExtremities(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<room-id|alias>"); err != nil {
		return err
	}
	if err := roomOrAlias(args[0]); err != nil {
		return err
	}
	if !boolFlag(fs, "yes") {
		return usagef("this deletes forward extremities and cannot be undone; pass --yes")
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	n, err := c.Rooms.DeleteForwardExtremities(ctx, args[0])
	if err != nil {
		return err
	}
	return a.done(map[string]any{"room": args[0], "deleted": n}, "deleted %d forward extremities in %s", n, clean(args[0]))
}

// userCleanupCommands find users by their email, phone or SSO ID, and remove
// everything one local user uploaded.
func userCleanupCommands() []*command {
	return []*command{
		{
			name:  "find",
			short: "Find the user bound to an email, a phone number or an SSO ID. Exit code 3 when nobody matches.",
			flags: func(fs *flag.FlagSet) {
				fs.String("email", "", "email address")
				fs.String("msisdn", "", "phone number in international format without +, e.g. 15551234567")
				fs.String("provider", "", "SSO provider ID from homeserver.yaml, with --external-id")
				fs.String("external-id", "", "the user's ID at --provider")
			},
			run: usersFind,
		},
		{
			name:  "available",
			args:  "<localpart>",
			short: "Check whether a localpart can be registered. Exit code 3 when it is taken.",
			run:   usersAvailable,
		},
		{
			name:  "delete-media",
			args:  "<user>",
			short: "Delete media a local user uploaded, newest first by default. Needs --yes; up to --limit files, or all with --all.",
			flags: func(fs *flag.FlagSet) {
				fs.Bool("yes", false, "confirm")
				fs.Int("limit", 100, "delete at most this many files")
				fs.Bool("all", false, "keep going until the user has no deletable media left")
				fs.String("order-by", "", "created_ts, media_length, last_access_ts, upload_name, media_type, media_id, quarantined_by or safe_from_quarantine; smallest first unless --dir b")
				fs.String("dir", "", "f (ascending) or b; with no --order-by or --dir, newest first")
			},
			run: usersDeleteMedia,
		},
	}
}

func usersFind(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 0, "no arguments; use --email, --msisdn or --provider with --external-id"); err != nil {
		return err
	}
	email, msisdn := strings.TrimSpace(str(fs, "email")), strings.TrimSpace(str(fs, "msisdn"))
	provider, ext := strings.TrimSpace(str(fs, "provider")), str(fs, "external-id")
	n := 0
	for _, s := range []string{email, msisdn, provider + ext} {
		if s != "" {
			n++
		}
	}
	if n != 1 {
		return usagef("pass one of --email, --msisdn, or --provider with --external-id")
	}
	if (provider == "") != (ext == "") {
		return usagef("--provider and --external-id go together")
	}
	if msisdn != "" {
		// Synapse stores phone numbers as digits only.
		msisdn = strings.Map(func(r rune) rune {
			if strings.ContainsRune("+ -().", r) {
				return -1
			}
			return r
		}, msisdn)
		if msisdn == "" || strings.Trim(msisdn, "0123456789") != "" {
			return usagef("--msisdn wants a phone number in international format, e.g. 15551234567")
		}
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	var id string
	out := map[string]any{}
	switch {
	case email != "":
		// Synapse stores email addresses lower case.
		email = strings.ToLower(email)
		id, err = c.Users.FindByThreepid(ctx, "email", email)
		out["medium"], out["address"] = "email", email
	case msisdn != "":
		id, err = c.Users.FindByThreepid(ctx, "msisdn", msisdn)
		out["medium"], out["address"] = "msisdn", msisdn
	default:
		id, err = c.Users.FindByExternalID(ctx, provider, ext)
		out["auth_provider"], out["external_id"] = provider, ext
	}
	if err != nil {
		return err
	}
	out["user_id"] = id
	return a.done(out, "%s", clean(id))
}

// usersAvailable checks a localpart with Synapse's username availability
// endpoint. A taken name exits 3, which scripts can test for directly.
func usersAvailable(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<localpart>"); err != nil {
		return err
	}
	local := args[0]
	if local == "" {
		return usagef("want a localpart like bob, not an empty string")
	}
	if strings.HasPrefix(local, "@") || strings.Contains(local, ":") {
		return usagef("want a localpart like bob, not %q; pass the part before the domain", local)
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	available, err := c.Users.UsernameAvailable(ctx, local)
	if err != nil {
		return err
	}
	if a.json {
		if err := printJSON(a.env.Stdout, map[string]any{"username": local, "available": available}); err != nil {
			return err
		}
		if !available {
			return errTaken{}
		}
		return nil
	}
	if available {
		fmt.Fprintln(a.env.Stdout, "available")
		return nil
	}
	fmt.Fprintln(a.env.Stdout, "taken")
	return errTaken{}
}

func usersDeleteMedia(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<user>"); err != nil {
		return err
	}
	limit := intFlag(fs, "limit")
	all := boolFlag(fs, "all")
	if limit < 1 {
		return usagef("--limit must be 1 or more")
	}
	if all && flagSet(fs, "limit") {
		return usagef("use --limit or --all, not both")
	}
	if !strings.HasPrefix(args[0], "@") || !strings.Contains(args[0], ":") {
		return usagef("want a user ID like @alice:example.org, not %q", args[0])
	}
	dir := str(fs, "dir")
	if dir != "" && dir != "f" && dir != "b" {
		return usagef("--dir wants f or b, not %q", dir)
	}
	switch order := str(fs, "order-by"); order {
	case "", "media_id", "upload_name", "created_ts", "last_access_ts", "media_length", "media_type",
		"quarantined_by", "safe_from_quarantine":
	default:
		return usagef("--order-by: unknown column %q", order)
	}
	if !boolFlag(fs, "yes") {
		what := fmt.Sprintf("up to %d files", limit)
		if all {
			what = "every file"
		}
		return usagef("this deletes %s %s uploaded and cannot be undone; pass --yes", what, args[0])
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	deleted := []string{}
	seen := map[string]bool{}
	for {
		// Batches of 100 keep each request short: Synapse removes the files
		// from disk before it answers. Each call deletes the first page of
		// what is left, so the next call starts from the top again.
		batch := 100
		if left := limit - len(deleted); !all && left < batch {
			batch = left
		}
		d, err := c.Users.DeleteMedia(ctx, args[0], &synapseadmin.ListUserMediaOptions{
			Limit:   batch,
			OrderBy: str(fs, "order-by"),
			Dir:     dir,
		})
		if err != nil {
			if len(deleted) > 0 {
				return fmt.Errorf("%w (%d deleted before it)", err, len(deleted))
			}
			return err
		}
		fresh := 0
		for _, id := range d.DeletedMedia {
			if !seen[id] {
				seen[id] = true
				deleted = append(deleted, id)
				fresh++
			}
		}
		// Stop when nothing new went: either the user has no media left or
		// the server keeps reporting the same files.
		if fresh == 0 || (!all && len(deleted) >= limit) {
			break
		}
	}
	return a.done(synapseadmin.DeletedMedia{DeletedMedia: deleted, Total: len(deleted)},
		"deleted %d files uploaded by %s", len(deleted), clean(args[0]))
}

// serverTasksCommand lists Synapse's scheduled tasks, such as room shutdowns
// and user redactions.
func serverTasksCommand() *command {
	return &command{
		name:  "tasks",
		short: "List background tasks Synapse still remembers, such as room deletions and redactions (Synapse 1.130+).",
		flags: func(fs *flag.FlagSet) {
			fs.String("action", "", "comma separated action names, e.g. shutdown_and_purge_room,redact_all_events")
			fs.String("status", "", "comma separated: scheduled, active, complete, cancelled, failed")
			fs.String("resource", "", "only tasks for this room or user ID")
			fs.String("before", "", "only tasks timestamped before: an age like 2h, RFC 3339, YYYY-MM-DD or Unix ms")
		},
		run: serverTasks,
	}
}

func serverTasks(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 0, "no arguments"); err != nil {
		return err
	}
	opts := &synapseadmin.ScheduledTasksOptions{
		Actions:    splitList(str(fs, "action")),
		Statuses:   splitList(str(fs, "status")),
		ResourceID: strings.TrimSpace(str(fs, "resource")),
	}
	for _, s := range opts.Statuses {
		switch s {
		case synapseadmin.TaskStatusScheduled, synapseadmin.TaskStatusActive, synapseadmin.TaskStatusComplete,
			synapseadmin.TaskStatusCancelled, synapseadmin.TaskStatusFailed:
		default:
			return usagef("--status wants scheduled, active, complete, cancelled or failed, not %q", s)
		}
	}
	if s := strings.TrimSpace(str(fs, "before")); s != "" {
		t, err := parseAgo(s, time.Now())
		if err != nil {
			return usagef("--before: %v", err)
		}
		opts.MaxTimestampMS = t.UnixMilli()
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	tasks, err := c.ScheduledTasks.List(ctx, opts)
	if err != nil {
		return err
	}
	if tasks == nil {
		tasks = []synapseadmin.ScheduledTask{}
	}
	if a.json {
		return printJSON(a.env.Stdout, tasks)
	}
	t := newTable(a.env.Stdout, "ID", "ACTION", "STATUS", "RESOURCE", "TIME", "ERROR")
	for _, k := range tasks {
		t.row(k.ID, k.Action, k.Status, k.ResourceID, msTime(k.TimestampMS), k.Error)
	}
	return t.flush()
}

// flagSet reports whether name was given on the command line.
func flagSet(fs *flag.FlagSet, name string) bool {
	set := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			set = true
		}
	})
	return set
}

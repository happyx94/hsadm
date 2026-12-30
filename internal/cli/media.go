package cli

import (
	"context"
	"flag"
	"fmt"
	"strings"
	"time"

	synapseadmin "github.com/happyx94/synapse-admin-go"
)

func mediaGroup() *group {
	g := &group{
		name:  "media",
		short: "inspect, quarantine and delete media",
		commands: []*command{
			{name: "info", args: "<mxc-uri>", short: "Show stored details for one upload.", run: mediaInfo},
			{
				name:  "list",
				args:  "--room <room-id> | --user <user>",
				short: "List media in a room, or uploaded by a user.",
				flags: func(fs *flag.FlagSet) {
					fs.String("room", "", "room ID")
					fs.String("user", "", "user ID")
					fs.Int("limit", 0, "with --user: stop after this many items (0: all)")
					fs.String("order-by", "", "with --user: sort field, e.g. created_ts, media_length")
					fs.String("dir", "", "with --user: f or b")
				},
				run: mediaList,
			},
			{name: "quarantine", args: "<mxc-uri>...", short: "Quarantine uploads.", run: mediaQuarantine(true)},
			{name: "unquarantine", args: "<mxc-uri>...", short: "Remove uploads from quarantine.", run: mediaQuarantine(false)},
			{name: "quarantine-room", args: "<room-id>", short: "Quarantine all local media in a room.", run: mediaQuarantineRoom},
			{name: "quarantine-user", args: "<user>", short: "Quarantine all media uploaded by a user.", run: mediaQuarantineUser},
			{name: "protect", args: "<media-id>...", short: "Protect local uploads from quarantine.", run: mediaProtect(true)},
			{name: "unprotect", args: "<media-id>...", short: "Undo protect.", run: mediaProtect(false)},
			{
				name:  "delete",
				args:  "<mxc-uri>...",
				short: "Delete local uploads. Needs --yes.",
				flags: func(fs *flag.FlagSet) {
					fs.Bool("yes", false, "confirm")
				},
				run: mediaDelete,
			},
			{
				name:  "delete-before",
				short: "Delete local media last accessed before a time. Needs --yes.",
				flags: func(fs *flag.FlagSet) {
					fs.String("before", "", "RFC 3339, YYYY-MM-DD, Unix ms or an age like 90d (required)")
					fs.Int64("size-gt", 0, "only files larger than this many bytes")
					fs.Bool("include-avatars", false, "also delete media used as avatars")
					fs.Bool("yes", false, "confirm")
				},
				run: mediaDeleteBefore,
			},
			{
				name:  "purge-remote",
				short: "Purge cached remote media last accessed before a time. Needs --yes.",
				flags: func(fs *flag.FlagSet) {
					fs.String("before", "", "RFC 3339, YYYY-MM-DD, Unix ms or an age like 30d (required)")
					fs.Bool("yes", false, "confirm")
				},
				run: mediaPurgeRemote,
			},
		},
	}
	g.commands = append(g.commands, mediaQuarantineChangesCommand())
	return g
}

type mxc struct{ server, id, uri string }

func parseMXCs(args []string) ([]mxc, error) {
	if len(args) == 0 {
		return nil, usagef("want at least one mxc:// URI")
	}
	out := make([]mxc, 0, len(args))
	for _, s := range args {
		server, id, err := synapseadmin.ParseMXC(s)
		if err != nil {
			return nil, usagef("%v", err)
		}
		out = append(out, mxc{server, id, s})
	}
	return out, nil
}

func mediaInfo(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<mxc-uri>"); err != nil {
		return err
	}
	m, err := parseMXCs(args)
	if err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	info, err := c.Media.Info(ctx, m[0].server, m[0].id)
	if err != nil {
		return err
	}
	if a.json {
		return printJSON(a.env.Stdout, info)
	}
	return kv(a.env.Stdout,
		"media", info.MediaID,
		"origin", info.MediaOrigin,
		"uploader", info.UserID,
		"type", info.MediaType,
		"size", humanBytes(info.MediaLength),
		"name", info.UploadName,
		"created", msTime(info.CreatedTS),
		"last access", msTime(info.LastAccessTS),
		"quarantined by", info.QuarantinedBy,
		"protected", yesNo(info.SafeFromQuarantine),
		"authenticated", yesNo(info.Authenticated),
		"sha256", info.SHA256,
	)
}

func mediaList(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	room, user := str(fs, "room"), str(fs, "user")
	if len(args) != 0 || (room == "") == (user == "") {
		return usagef("give exactly one of --room or --user")
	}
	if user != "" {
		return usersMedia(ctx, a, fs, []string{user})
	}
	if intFlag(fs, "limit") != 0 || str(fs, "order-by") != "" || str(fs, "dir") != "" {
		return usagef("--limit, --order-by and --dir only apply with --user")
	}
	if err := roomID(room); err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	rm, err := c.Media.InRoom(ctx, room)
	if err != nil {
		return err
	}
	type item struct {
		Origin string `json:"origin"`
		MXC    string `json:"mxc"`
	}
	items := []item{}
	for _, u := range rm.Local {
		items = append(items, item{"local", u})
	}
	for _, u := range rm.Remote {
		items = append(items, item{"remote", u})
	}
	if a.json {
		return printJSON(a.env.Stdout, items)
	}
	t := newTable(a.env.Stdout, "ORIGIN", "MXC URI")
	for _, it := range items {
		t.row(it.Origin, it.MXC)
	}
	return t.flush()
}

func mediaQuarantine(on bool) func(context.Context, *app, *flag.FlagSet, []string) error {
	return func(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
		items, err := parseMXCs(args)
		if err != nil {
			return err
		}
		c, err := a.api()
		if err != nil {
			return err
		}
		done := []string{}
		for _, m := range items {
			if on {
				err = c.Media.Quarantine(ctx, m.server, m.id)
			} else {
				err = c.Media.Unquarantine(ctx, m.server, m.id)
			}
			if err != nil {
				return fmt.Errorf("%s: %w (%d done before it)", m.uri, err, len(done))
			}
			done = append(done, m.uri)
			if !a.json {
				word := "unquarantined"
				if on {
					word = "quarantined"
				}
				fmt.Fprintf(a.env.Stdout, "%s %s\n", word, m.uri)
			}
		}
		if a.json {
			return printJSON(a.env.Stdout, map[string]any{"media": done, "quarantined": on})
		}
		return nil
	}
}

func mediaQuarantineRoom(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<room-id>"); err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	n, err := c.Media.QuarantineRoom(ctx, args[0])
	if err != nil {
		return err
	}
	return a.done(map[string]any{"room_id": args[0], "num_quarantined": n}, "quarantined %d item(s) in %s", n, args[0])
}

func mediaQuarantineUser(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<user>"); err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	n, err := c.Media.QuarantineUser(ctx, args[0])
	if err != nil {
		return err
	}
	return a.done(map[string]any{"user_id": args[0], "num_quarantined": n}, "quarantined %d item(s) from %s", n, args[0])
}

func mediaProtect(on bool) func(context.Context, *app, *flag.FlagSet, []string) error {
	return func(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
		if len(args) == 0 {
			return usagef("want at least one media ID")
		}
		c, err := a.api()
		if err != nil {
			return err
		}
		done := []string{}
		for _, id := range args {
			if strings.HasPrefix(id, "mxc://") {
				_, mid, err := synapseadmin.ParseMXC(id)
				if err != nil {
					return usagef("%v", err)
				}
				id = mid
			}
			if on {
				err = c.Media.Protect(ctx, id)
			} else {
				err = c.Media.Unprotect(ctx, id)
			}
			if err != nil {
				return fmt.Errorf("%s: %w (%d done before it)", id, err, len(done))
			}
			done = append(done, id)
			if !a.json {
				word := "unprotected"
				if on {
					word = "protected"
				}
				fmt.Fprintf(a.env.Stdout, "%s %s\n", word, id)
			}
		}
		if a.json {
			return printJSON(a.env.Stdout, map[string]any{"media_ids": done, "protected": on})
		}
		return nil
	}
}

func mediaDelete(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	items, err := parseMXCs(args)
	if err != nil {
		return err
	}
	if !boolFlag(fs, "yes") {
		return usagef("deleting media cannot be undone; pass --yes")
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	deleted := []string{}
	for _, m := range items {
		d, err := c.Media.Delete(ctx, m.server, m.id)
		if err != nil {
			return fmt.Errorf("%s: %w (%d deleted before it)", m.uri, err, len(deleted))
		}
		deleted = append(deleted, d.DeletedMedia...)
		if !a.json {
			fmt.Fprintf(a.env.Stdout, "deleted %s\n", m.uri)
		}
	}
	if a.json {
		return printJSON(a.env.Stdout, synapseadmin.DeletedMedia{DeletedMedia: deleted, Total: len(deleted)})
	}
	return nil
}

func mediaDeleteBefore(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 0, "no arguments"); err != nil {
		return err
	}
	before := str(fs, "before")
	if before == "" {
		return usagef("--before is required")
	}
	t, err := parseAgo(before, time.Now())
	if err != nil {
		return usagef("--before: %v", err)
	}
	size := fs.Lookup("size-gt").Value.(flag.Getter).Get().(int64)
	if size < 0 {
		return usagef("--size-gt must be 0 or more")
	}
	if !boolFlag(fs, "yes") {
		return usagef("this deletes every local upload last accessed before %s; pass --yes", t.UTC().Format(time.RFC3339))
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	opts := synapseadmin.DeleteBeforeOptions{BeforeTS: t.UnixMilli(), SizeGT: size}
	if boolFlag(fs, "include-avatars") {
		f := false
		opts.KeepProfiles = &f
	}
	d, err := c.Media.DeleteBefore(ctx, opts)
	if err != nil {
		return err
	}
	if d.DeletedMedia == nil {
		d.DeletedMedia = []string{}
	}
	return a.done(d, "deleted %d item(s)", d.Total)
}

func mediaPurgeRemote(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 0, "no arguments"); err != nil {
		return err
	}
	before := str(fs, "before")
	if before == "" {
		return usagef("--before is required")
	}
	t, err := parseAgo(before, time.Now())
	if err != nil {
		return usagef("--before: %v", err)
	}
	if !boolFlag(fs, "yes") {
		return usagef("this purges remote media cached before %s; pass --yes", t.UTC().Format(time.RFC3339))
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	n, err := c.Media.PurgeRemoteCache(ctx, t.UnixMilli())
	if err != nil {
		return err
	}
	return a.done(map[string]any{"deleted": n}, "purged %d remote item(s)", n)
}

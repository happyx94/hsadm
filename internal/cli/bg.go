package cli

import (
	"context"
	"encoding/base64"
	"flag"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	synapseadmin "github.com/happyx94/synapse-admin-go"
)

func bgGroup() *group {
	return &group{
		name:    "background-updates",
		aliases: []string{"bg"},
		short:   "check, pause and start database background updates",
		commands: []*command{
			{name: "status", short: "Show whether updates run and which are in progress.", run: bgStatus},
			{name: "enable", short: "Let background updates run.", run: bgSet(true)},
			{name: "disable", short: "Pause background updates until enabled or restart.", run: bgSet(false)},
			{name: "start", args: "<job-name>", short: "Start a job: populate_stats_process_rooms or regenerate_directory.", run: bgStart},
			{
				name:  "resign",
				short: "Re-sign locally sent events with the current signing key (Synapse 1.152+). Needs --yes.",
				flags: func(fs *flag.FlagSet) {
					fs.String("old-key", "", `only events signed by this key, "ed25519:<key_id> <base64 public key>"`)
					fs.String("before", "", "only events received before this time: RFC 3339, YYYY-MM-DD, Unix ms, or an age like 30d (older than 30 days)")
					fs.Bool("yes", false, "confirm")
				},
				run: bgResign,
			},
		},
	}
}

func bgStatus(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 0, "no arguments"); err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	st, err := c.BackgroundUpdates.Status(ctx)
	if err != nil {
		return err
	}
	if st.CurrentUpdates == nil {
		st.CurrentUpdates = map[string]synapseadmin.BackgroundUpdate{}
	}
	if a.json {
		return printJSON(a.env.Stdout, st)
	}
	fmt.Fprintf(a.env.Stdout, "enabled: %s\n", yesNo(st.Enabled))
	if len(st.CurrentUpdates) == 0 {
		fmt.Fprintln(a.env.Stdout, "no updates in progress")
		return nil
	}
	dbs := make([]string, 0, len(st.CurrentUpdates))
	for db := range st.CurrentUpdates {
		dbs = append(dbs, db)
	}
	sort.Strings(dbs)
	t := newTable(a.env.Stdout, "DATABASE", "UPDATE", "ITEMS", "DURATION", "ITEMS/MS")
	for _, db := range dbs {
		u := st.CurrentUpdates[db]
		t.row(db, u.Name, u.TotalItemCount, fmt.Sprintf("%.0fms", u.TotalDurationMs), fmt.Sprintf("%.3f", u.AverageItemsPerMs))
	}
	return t.flush()
}

func bgSet(on bool) func(context.Context, *app, *flag.FlagSet, []string) error {
	return func(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
		if err := wantArgs(args, 0, "no arguments"); err != nil {
			return err
		}
		c, err := a.api()
		if err != nil {
			return err
		}
		got, err := c.BackgroundUpdates.SetEnabled(ctx, on)
		if err != nil {
			return err
		}
		return a.done(map[string]any{"enabled": got}, "enabled: %s", yesNo(got))
	}
}

func bgStart(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<job-name>"); err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	if args[0] == synapseadmin.JobEventResign {
		return usagef(`use "hsadm bg resign" for event_resign (it needs --yes)`)
	}
	if err := c.BackgroundUpdates.StartJob(ctx, args[0]); err != nil {
		return err
	}
	return a.done(map[string]any{"job_name": args[0], "started": true}, "started %s", args[0])
}

func bgResign(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 0, "no arguments"); err != nil {
		return err
	}
	var opts synapseadmin.EventResignOptions
	if k := strings.TrimSpace(str(fs, "old-key")); k != "" {
		norm, err := checkSigningKey(k)
		if err != nil {
			return usagef("--old-key: %v", err)
		}
		opts.OldKey = norm
	}
	scope := "every locally sent event"
	if b := str(fs, "before"); b != "" {
		t, err := parseAgo(b, time.Now())
		if err != nil {
			return usagef("--before: %v", err)
		}
		if t.UnixMilli() < 1e11 {
			// Also catches Unix seconds passed as milliseconds.
			return usagef("--before %q is before 1973; pass Unix milliseconds, not seconds", b)
		}
		opts.BeforeTS = t.UnixMilli()
		scope += " received before " + t.UTC().Format(time.RFC3339)
	}
	if opts.OldKey != "" {
		scope += " signed by " + strings.Fields(opts.OldKey)[0]
	}
	if !boolFlag(fs, "yes") {
		return usagef("this re-signs %s and can't be undone; pass --yes", scope)
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	if err := c.BackgroundUpdates.StartEventResign(ctx, opts); err != nil {
		if strings.Contains(err.Error(), "already in queue") {
			return fmt.Errorf("an event_resign job is already queued or running; see \"hsadm bg status\" (%w)", err)
		}
		return err
	}
	out := map[string]any{"job_name": synapseadmin.JobEventResign, "started": true}
	if opts.OldKey != "" {
		out["old_key"] = opts.OldKey
	}
	if opts.BeforeTS > 0 {
		out["before_ts"] = opts.BeforeTS
	}
	return a.done(out, "started %s for %s; watch it with \"hsadm bg status\"", synapseadmin.JobEventResign, scope)
}

// checkSigningKey checks the "ed25519:<key_id> <base64 public key>" form
// Synapse expects for old_key and returns it with single spacing. Synapse
// only decodes the key inside the background job, where a bad one fails the
// job over and over, so check it fully here.
func checkSigningKey(k string) (string, error) {
	bad := fmt.Errorf(`want "ed25519:<key_id> <base64 public key>", got %q`, k)
	parts := strings.Fields(k)
	if len(parts) != 2 {
		return "", bad
	}
	id, ok := strings.CutPrefix(parts[0], "ed25519:")
	if !ok || !keyIDRe.MatchString(id) {
		return "", bad
	}
	raw, err := decodeUnpaddedBase64(parts[1])
	if err != nil {
		return "", fmt.Errorf("public key is not base64: %v", err)
	}
	if len(raw) != 32 {
		return "", fmt.Errorf("public key is %d bytes, an ed25519 key is 32", len(raw))
	}
	return parts[0] + " " + parts[1], nil
}

var keyIDRe = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

func serverGroup() *group {
	return &group{
		name:  "server",
		short: "server version, room versions, notices and background tasks",
		commands: []*command{
			{name: "version", short: "Show the Synapse version.", run: serverVersion},
			{name: "room-versions", short: "List the room versions the server can create.", run: serverRoomVersions},
			{
				name:  "notice",
				args:  "<user> <text>",
				short: "Send a server notice to a local user.",
				run:   serverNotice,
			},
			serverTasksCommand(),
		},
	}
}

func serverVersion(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 0, "no arguments"); err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	v, err := c.Server.Version(ctx)
	if err != nil {
		return err
	}
	return a.done(map[string]any{"server_version": v}, "%s", v)
}

func serverRoomVersions(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 0, "no arguments"); err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	rv, err := c.Server.RoomVersions(ctx)
	if err != nil {
		return err
	}
	if a.json {
		return printJSON(a.env.Stdout, rv)
	}
	t := newTable(a.env.Stdout, "VERSION", "STABILITY", "DEFAULT")
	for _, v := range rv.Sorted() {
		def := ""
		if v == rv.Default {
			def = "yes"
		}
		t.row(clean(v), clean(rv.Available[v]), def)
	}
	return t.flush()
}

func serverNotice(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 2, "<user> <text>"); err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	id, err := c.Server.SendNotice(ctx, args[0], args[1])
	if err != nil {
		return err
	}
	return a.done(map[string]any{"user_id": args[0], "event_id": id}, "%s", id)
}

// decodeUnpaddedBase64 accepts standard base64 with or without padding, as
// Matrix keys are usually written without it.
func decodeUnpaddedBase64(s string) ([]byte, error) {
	return base64.RawStdEncoding.DecodeString(strings.TrimRight(s, "="))
}

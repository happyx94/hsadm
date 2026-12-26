package cli

import (
	"context"
	"flag"
	"fmt"
	"sort"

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
	if err := c.BackgroundUpdates.StartJob(ctx, args[0]); err != nil {
		return err
	}
	return a.done(map[string]any{"job_name": args[0], "started": true}, "started %s", args[0])
}

func serverGroup() *group {
	return &group{
		name:  "server",
		short: "server version and notices",
		commands: []*command{
			{name: "version", short: "Show the Synapse version.", run: serverVersion},
			{
				name:  "notice",
				args:  "<user> <text>",
				short: "Send a server notice to a local user.",
				run:   serverNotice,
			},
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

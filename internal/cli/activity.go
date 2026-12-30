package cli

import (
	"context"
	"flag"
	"fmt"
	"strings"
	"time"

	synapseadmin "github.com/happyx94/synapse-admin-go"
)

func userActivityCommands() []*command {
	return []*command{
		{
			name:  "login-as",
			args:  "<user>",
			short: "Print an access token for a local user. No device is created. End it with a client logout using the token.",
			flags: func(fs *flag.FlagSet) {
				fs.Duration("valid-for", time.Hour, "token lifetime; 0 makes a token that never expires")
			},
			run: usersLoginAs,
		},
		{
			name:  "activity",
			args:  "<user>",
			short: "Count invites a user sent and rooms they joined since a time (Synapse 1.122+).",
			flags: func(fs *flag.FlagSet) {
				fs.String("since", "24h", "an age like 7d or 2h, RFC 3339, YYYY-MM-DD or Unix ms")
			},
			run: usersActivity,
		},
	}
}

func usersLoginAs(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<user>"); err != nil {
		return err
	}
	d := fs.Lookup("valid-for").Value.(flag.Getter).Get().(time.Duration)
	if d < 0 {
		return usagef("--valid-for must be 0 or more")
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	var until int64
	if d > 0 {
		until = time.Now().Add(d).UnixMilli()
	}
	tok, err := c.Users.LoginAs(ctx, args[0], until)
	if err != nil {
		return err
	}
	if a.json {
		return printJSON(a.env.Stdout, struct {
			UserID       string `json:"user_id"`
			AccessToken  string `json:"access_token"`
			ValidUntilMS int64  `json:"valid_until_ms,omitempty"`
		}{args[0], tok, until})
	}
	_, err = fmt.Fprintln(a.env.Stdout, tok)
	return err
}

func usersActivity(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<user>"); err != nil {
		return err
	}
	since, err := parseAgo(strings.TrimSpace(str(fs, "since")), time.Now())
	if err != nil {
		return usagef("--since: %v", err)
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	from := since.UnixMilli()
	invites, err := c.Users.SentInviteCount(ctx, args[0], from)
	if err != nil {
		return err
	}
	joined, err := c.Users.CumulativeJoinedRoomCount(ctx, args[0], from)
	if err != nil {
		return err
	}
	if a.json {
		return printJSON(a.env.Stdout, struct {
			UserID      string `json:"user_id"`
			SinceMS     int64  `json:"since_ms"`
			InvitesSent int    `json:"invites_sent"`
			RoomsJoined int    `json:"rooms_joined"`
		}{args[0], from, invites, joined})
	}
	return kv(a.env.Stdout, "since", msTime(from), "invites sent", invites, "rooms joined", joined)
}

func mediaQuarantineChangesCommand() *command {
	return &command{
		name:  "quarantine-changes",
		short: "List quarantine and unquarantine records, oldest first, up to 100 per page (Synapse 1.152+). Prints the position to pass as --from next time.",
		flags: func(fs *flag.FlagSet) {
			fs.Int64("from", 0, "position from an earlier run (default: the start)")
			fs.Bool("all", false, "follow pages until caught up")
		},
		run: mediaQuarantineChanges,
	}
}

func mediaQuarantineChanges(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 0, "no arguments"); err != nil {
		return err
	}
	from := fs.Lookup("from").Value.(flag.Getter).Get().(int64)
	if from < 0 {
		return usagef("--from must be 0 or more")
	}
	all := boolFlag(fs, "all")
	c, err := a.api()
	if err != nil {
		return err
	}
	changes := []synapseadmin.QuarantineChange{}
	next := from
	for {
		p, err := c.Media.QuarantineChanges(ctx, next)
		if err != nil {
			return err
		}
		changes = append(changes, p.Changes...)
		done := len(p.Changes) == 0 || p.NextBatch <= next
		next = max(next, p.NextBatch)
		if !all || done {
			break
		}
	}
	if a.json {
		return printJSON(a.env.Stdout, struct {
			Changes   []synapseadmin.QuarantineChange `json:"changes"`
			NextBatch int64                           `json:"next_batch"`
		}{changes, next})
	}
	t := newTable(a.env.Stdout, "MXC", "QUARANTINED")
	for _, ch := range changes {
		t.row("mxc://"+ch.Origin+"/"+ch.MediaID, yesNo(ch.Quarantined))
	}
	if err := t.flush(); err != nil {
		return err
	}
	_, err = fmt.Fprintf(a.env.Stdout, "next: --from %d\n", next)
	return err
}

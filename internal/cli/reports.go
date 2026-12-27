package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"strconv"
	"strings"

	synapseadmin "github.com/happyx94/synapse-admin-go"
)

func reportsGroup() *group {
	listFlags := func(fs *flag.FlagSet) {
		fs.String("reporter", "", "only reports filed by users whose ID contains this text (_ and % are wildcards)")
		fs.String("room", "", "only reports in rooms whose ID contains this text (_ and % are wildcards)")
		fs.String("sender", "", "only reports about events sent by this exact user ID")
		fs.String("dir", "", "b (newest first, default) or f")
		fs.Int("limit", 0, "stop after this many reports (0: all)")
	}
	userListFlags := func(fs *flag.FlagSet) {
		fs.String("reporter", "", "only reports filed by users whose ID contains this text (_ and % are wildcards)")
		fs.String("target", "", "only reports about users whose ID contains this text (_ and % are wildcards)")
		fs.String("dir", "", "b (newest first, default) or f")
		fs.Int("limit", 0, "stop after this many reports (0: all)")
	}
	yes := func(fs *flag.FlagSet) { fs.Bool("yes", false, "confirm") }
	return &group{
		name:  "reports",
		short: "list, show and delete abuse reports about events and users",
		commands: []*command{
			{name: "list", short: "List event reports.", flags: listFlags, run: reportsList},
			{name: "show", args: "<report-id>", short: "Show an event report and the reported event.", run: reportsShow},
			{name: "delete", args: "<report-id>", short: "Delete an event report. The event stays. Needs --yes.", flags: yes, run: reportsDelete},
			{name: "users", short: "List user reports (Synapse 1.152+).", flags: userListFlags, run: reportsUsers},
			{name: "user-show", args: "<report-id>", short: "Show a user report.", run: reportsUserShow},
			{name: "user-delete", args: "<report-id>", short: "Delete a user report. Needs --yes.", flags: yes, run: reportsUserDelete},
		},
	}
}

func reportID(s string) (int64, error) {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		return 0, usagef("want a report ID (a number), not %q", s)
	}
	return n, nil
}

func listLimit(fs *flag.FlagSet) (int, error) {
	limit := intFlag(fs, "limit")
	if limit < 0 {
		return 0, usagef("--limit must be 0 or more")
	}
	return limit, nil
}

func checkDir(fs *flag.FlagSet) (string, error) {
	d := str(fs, "dir")
	if d != "" && d != "b" && d != "f" {
		return "", usagef("--dir must be b or f")
	}
	return d, nil
}

func score(s *int) string {
	if s == nil {
		return ""
	}
	return strconv.Itoa(*s)
}

func reportsList(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 0, "no arguments"); err != nil {
		return err
	}
	limit, err := listLimit(fs)
	if err != nil {
		return err
	}
	dir, err := checkDir(fs)
	if err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	opts := &synapseadmin.ListEventReportsOptions{
		UserID:      str(fs, "reporter"),
		RoomID:      str(fs, "room"),
		EventSender: str(fs, "sender"),
		Dir:         dir,
		Limit:       pageSize(limit),
	}
	reports := []synapseadmin.EventReport{}
	for r, err := range c.EventReports.All(ctx, opts) {
		if err != nil {
			return err
		}
		reports = append(reports, r)
		if limit > 0 && len(reports) >= limit {
			break
		}
	}
	if a.json {
		return printJSON(a.env.Stdout, reports)
	}
	t := newTable(a.env.Stdout, "ID", "RECEIVED", "ROOM", "SENDER", "REPORTER", "SCORE", "REASON")
	for _, r := range reports {
		room := r.CanonicalAlias
		if room == "" {
			room = r.RoomID
		}
		t.row(r.ID, msTime(r.ReceivedTS), room, r.Sender, r.UserID, score(r.Score), shorten(r.Reason, 60))
	}
	return t.flush()
}

// shorten cuts s to n runes for table cells; show and --json keep it whole.
func shorten(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-3]) + "..."
}

func reportsShow(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<report-id>"); err != nil {
		return err
	}
	id, err := reportID(args[0])
	if err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	d, err := c.EventReports.Get(ctx, id)
	if err != nil {
		if isNotFound(err) {
			return fmt.Errorf("%w (a report whose event was purged still shows in list but can't be shown; delete still works)", err)
		}
		return err
	}
	if a.json {
		return printJSON(a.env.Stdout, d)
	}
	var ev struct {
		Type    string          `json:"type"`
		Content json.RawMessage `json:"content"`
		TS      int64           `json:"origin_server_ts"`
	}
	_ = json.Unmarshal(d.Event, &ev)
	content := strings.TrimSpace(string(ev.Content))
	sent := ""
	if ev.TS > 0 {
		sent = msTime(ev.TS)
	}
	return kv(a.env.Stdout,
		"id", d.ID,
		"received", msTime(d.ReceivedTS),
		"reporter", d.UserID,
		"score", score(d.Score),
		"reason", d.Reason,
		"room", d.RoomID,
		"room name", d.Name,
		"alias", d.CanonicalAlias,
		"event", d.EventID,
		"sender", d.Sender,
		"event type", ev.Type,
		"sent", sent,
		"content", shorten(content, 500),
	)
}

func reportsDelete(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<report-id>"); err != nil {
		return err
	}
	id, err := reportID(args[0])
	if err != nil {
		return err
	}
	if !boolFlag(fs, "yes") {
		return usagef("pass --yes to delete event report %d", id)
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	if err := c.EventReports.Delete(ctx, id); err != nil {
		return err
	}
	return a.done(map[string]any{"id": id, "deleted": true}, "deleted event report %d", id)
}

func reportsUsers(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 0, "no arguments"); err != nil {
		return err
	}
	limit, err := listLimit(fs)
	if err != nil {
		return err
	}
	dir, err := checkDir(fs)
	if err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	opts := &synapseadmin.ListUserReportsOptions{
		UserID:       str(fs, "reporter"),
		TargetUserID: str(fs, "target"),
		Dir:          dir,
		Limit:        pageSize(limit),
	}
	reports := []synapseadmin.UserReport{}
	for r, err := range c.UserReports.All(ctx, opts) {
		if err != nil {
			return userReportsErr(err)
		}
		reports = append(reports, r)
		if limit > 0 && len(reports) >= limit {
			break
		}
	}
	if a.json {
		return printJSON(a.env.Stdout, reports)
	}
	t := newTable(a.env.Stdout, "ID", "RECEIVED", "TARGET", "REPORTER", "REASON")
	for _, r := range reports {
		t.row(r.ID, msTime(r.ReceivedTS), r.TargetUserID, r.UserID, shorten(r.Reason, 60))
	}
	return t.flush()
}

// userReportsErr adds a version hint to M_UNRECOGNIZED, which servers before
// 1.152 send for the user report endpoints.
func userReportsErr(err error) error {
	if synapseadmin.HasErrCode(err, synapseadmin.ErrCodeUnrecognized) {
		return fmt.Errorf("%w (user reports need Synapse 1.152 or later)", err)
	}
	return err
}

func reportsUserShow(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<report-id>"); err != nil {
		return err
	}
	id, err := reportID(args[0])
	if err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	r, err := c.UserReports.Get(ctx, id)
	if err != nil {
		return userReportsErr(err)
	}
	if a.json {
		return printJSON(a.env.Stdout, r)
	}
	return kv(a.env.Stdout,
		"id", r.ID,
		"received", msTime(r.ReceivedTS),
		"target", r.TargetUserID,
		"reporter", r.UserID,
		"reason", r.Reason,
	)
}

func reportsUserDelete(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<report-id>"); err != nil {
		return err
	}
	id, err := reportID(args[0])
	if err != nil {
		return err
	}
	if !boolFlag(fs, "yes") {
		return usagef("pass --yes to delete user report %d", id)
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	if err := c.UserReports.Delete(ctx, id); err != nil {
		return userReportsErr(err)
	}
	return a.done(map[string]any{"id": id, "deleted": true}, "deleted user report %d", id)
}

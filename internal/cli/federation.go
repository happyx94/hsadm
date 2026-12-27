package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strconv"
	"time"

	synapseadmin "github.com/happyx94/synapse-admin-go"
)

func federationGroup() *group {
	listFlags := func(fs *flag.FlagSet) {
		fs.String("search", "", "only servers whose name contains this text, any case (_ and % are wildcards)")
		fs.String("order-by", "", "sort field: destination (default), retry_last_ts, retry_interval, failure_ts, last_successful_stream_ordering")
		fs.String("dir", "", "f (default) or b")
		fs.Bool("failing", false, "only servers whose last attempt failed (sorted by last try, newest first, unless --order-by is set)")
		fs.Int("limit", 0, "stop after this many servers (0: all)")
	}
	roomFlags := func(fs *flag.FlagSet) {
		fs.String("dir", "", "f (default) or b, by room ID")
		fs.Int("limit", 0, "stop after this many rooms (0: all)")
	}
	return &group{
		name:  "federation",
		short: "servers this one federates with, their retry state and shared rooms",
		commands: []*command{
			{name: "destinations list", short: "List the servers this one has talked to over federation.", flags: listFlags, run: fedList},
			{name: "destinations get", args: "<server>", short: "Show the retry state of one server.", run: fedGet},
			{name: "destinations rooms", args: "<server>", short: "List rooms this server has sent events to <server> in.", flags: roomFlags, run: fedRooms},
			{name: "destinations reset", args: "<server>", short: "Clear the retry wait for a failing server.", run: fedReset},
		},
	}
}

func serverArg(args []string) (string, error) {
	if err := wantArgs(args, 1, "<server>"); err != nil {
		return "", err
	}
	if args[0] == "" {
		return "", usagef("want a server name, for example matrix.org")
	}
	return args[0], nil
}

// nextTry is when Synapse will next try a failing server.
func nextTry(d synapseadmin.Destination) int64 {
	if !d.Failing() {
		return 0
	}
	return d.RetryLastTS + d.RetryInterval
}

func msPtr(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

func ordering(p *int64) string {
	if p == nil {
		return ""
	}
	return strconv.FormatInt(*p, 10)
}

func fedList(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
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
	failing := boolFlag(fs, "failing")
	opts := &synapseadmin.ListDestinationsOptions{
		Destination: str(fs, "search"),
		OrderBy:     str(fs, "order-by"),
		Dir:         dir,
		Limit:       pageSize(limit),
	}
	// With --failing, sort failing servers first (healthy ones have
	// retry_last_ts 0) and stop at the first healthy one, unless the caller
	// picked an order, in which case every page gets filtered.
	sorted := false
	if failing {
		opts.Limit = 100
		if opts.OrderBy == "" && dir != "f" {
			opts.OrderBy, opts.Dir, sorted = synapseadmin.DestinationOrderRetryLastTS, "b", true
		}
	}
	dests := []synapseadmin.Destination{}
	for d, err := range c.Federation.AllDestinations(ctx, opts) {
		if err != nil {
			return err
		}
		if failing && !d.Failing() {
			if sorted {
				break
			}
			continue
		}
		dests = append(dests, d)
		if limit > 0 && len(dests) >= limit {
			break
		}
	}
	if a.json {
		return printJSON(a.env.Stdout, dests)
	}
	t := newTable(a.env.Stdout, "DESTINATION", "FAILING SINCE", "LAST TRY", "NEXT TRY", "STREAM POS")
	for _, d := range dests {
		t.row(d.Destination, msTime(msPtr(d.FailureTS)), msTime(d.RetryLastTS), msTime(nextTry(d)), ordering(d.LastSuccessfulStreamOrdering))
	}
	return t.flush()
}

func fedGet(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	server, err := serverArg(args)
	if err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	d, err := c.Federation.GetDestination(ctx, server)
	if err != nil {
		return notKnown(err, server)
	}
	if a.json {
		return printJSON(a.env.Stdout, d)
	}
	interval := ""
	if d.RetryInterval > 0 {
		interval = (time.Duration(d.RetryInterval) * time.Millisecond).String()
	}
	return kv(a.env.Stdout,
		"destination", d.Destination,
		"failing", yesNo(d.Failing()),
		"failing since", msTime(msPtr(d.FailureTS)),
		"last try", msTime(d.RetryLastTS),
		"retry interval", interval,
		"next try", msTime(nextTry(*d)),
		"stream position", ordering(d.LastSuccessfulStreamOrdering),
	)
}

func fedRooms(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	server, err := serverArg(args)
	if err != nil {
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
	opts := &synapseadmin.ListDestinationRoomsOptions{Dir: dir, Limit: pageSize(limit)}
	rooms := []synapseadmin.DestinationRoom{}
	for r, err := range c.Federation.AllDestinationRooms(ctx, server, opts) {
		if err != nil {
			return notKnown(err, server)
		}
		rooms = append(rooms, r)
		if limit > 0 && len(rooms) >= limit {
			break
		}
	}
	if a.json {
		return printJSON(a.env.Stdout, rooms)
	}
	t := newTable(a.env.Stdout, "ROOM", "STREAM POS")
	for _, r := range rooms {
		t.row(r.RoomID, r.StreamOrdering)
	}
	return t.flush()
}

func fedReset(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	server, err := serverArg(args)
	if err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	if err := c.Federation.ResetConnection(ctx, server); err != nil {
		var ae *synapseadmin.Error
		if errors.As(err, &ae) && ae.StatusCode == 400 && ae.ErrCode == synapseadmin.ErrCodeUnknown {
			return fmt.Errorf("%w (%s isn't failing, so there is no retry wait to reset)", err, server)
		}
		return notKnown(err, server)
	}
	return a.done(map[string]any{"destination": server, "reset": true},
		"reset retry timing for %s; the next send to it goes out right away", server)
}

// notKnown adds a hint to Synapse's bare "Unknown destination".
func notKnown(err error, server string) error {
	if isNotFound(err) {
		return fmt.Errorf("%w (this server has never talked to %s)", err, server)
	}
	return err
}

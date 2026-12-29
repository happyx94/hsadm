package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	synapseadmin "github.com/happyx94/synapse-admin-go"
)

// userExtraCommands are the users commands added in hsadm 0.8.
func userExtraCommands() []*command {
	return []*command{
		{name: "suspend", args: "<user> <true|false>", short: "Suspend or unsuspend a local user. Suspended users can read but not send, join or invite.", run: usersSuspend},
		{
			name:  "redact",
			args:  "<user>",
			short: "Redact a user's messages, encrypted messages and joins in all their rooms, or only in --rooms. Needs --yes. Prints the redact ID, or with --wait the final status.",
			flags: func(fs *flag.FlagSet) {
				fs.String("rooms", "", "comma separated room IDs (default: every room the user is in or banned from)")
				fs.String("reason", "", "reason shown on each redaction")
				fs.Int("limit", 0, "events to look at per room, newest first (default 1000)")
				fs.Bool("as-admin", false, "send the redactions as the admin instead of as the user")
				fs.String("since", "", "only events sent after this: an age like 7d or 2h, RFC 3339, YYYY-MM-DD or Unix ms (Synapse 1.157+)")
				fs.String("until", "", "only events sent before this, same formats as --since (Synapse 1.157+)")
				fs.Bool("yes", false, "confirm")
				fs.Bool("wait", false, "wait until the job finishes")
				fs.Duration("poll", 2*time.Second, "status poll interval with --wait")
			},
			run: usersRedact,
		},
		{name: "redact-status", args: "<redact-id>", short: "Show the state of a redaction job.", run: usersRedactStatus},
		{name: "ratelimit", args: "<user>", short: "Show a user's message rate limit override.", run: usersRatelimit},
		{
			name:  "set-ratelimit",
			args:  "<user> <messages-per-second> <burst-count>",
			short: "Override a user's message rate limit. 0 messages per second turns off all rate limits for the user.",
			run:   usersSetRatelimit,
		},
		{name: "clear-ratelimit", args: "<user>", short: "Remove a user's override so the server limits apply again.", run: usersClearRatelimit},
		{
			name:  "register",
			args:  "<localpart>",
			short: "Register a user with the server's registration_shared_secret. Works without an admin token.",
			flags: func(fs *flag.FlagSet) {
				fs.String("secret-file", "", "file holding the shared secret (env SYNAPSE_SHARED_SECRET or SYNAPSE_SHARED_SECRET_FILE)")
				fs.Bool("password-stdin", false, "read the password from the first line of stdin (required)")
				fs.Bool("admin", false, "make the user a server admin")
				fs.String("displayname", "", "display name")
				fs.String("user-type", "", "user type, e.g. bot or support")
				fs.String("token-out", "", "log the user in and write the access token to this new file (mode 0600)")
			},
			run: usersRegister,
		},
		{name: "memberships", args: "<user>", short: "List every room the user has a membership in, with its state.", run: usersMemberships},
		{name: "pushers", args: "<user>", short: "List a local user's pushers.", run: usersPushers},
		{name: "account-data", args: "<user>", short: "Print a local user's account data as JSON.", run: usersAccountData},
		{name: "create-device", args: "<user> <device-id>", short: "Create a device for a user. Does nothing if it exists.", run: usersCreateDevice},
		{
			name:  "delete-devices",
			args:  "<user> <device-id>...",
			short: "Delete devices and log them out. Needs --yes.",
			flags: func(fs *flag.FlagSet) {
				fs.Bool("yes", false, "confirm")
			},
			run: usersDeleteDevices,
		},
	}
}

func usersSuspend(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 2, "<user> <true|false>"); err != nil {
		return err
	}
	on, err := boolArg(args[1])
	if err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	if err := c.Users.SetSuspended(ctx, args[0], on); err != nil {
		return err
	}
	return a.done(map[string]any{"user_id": args[0], "suspended": on}, "%s suspended: %s", args[0], yesNo(on))
}

type redactResult struct {
	RedactID         string            `json:"redact_id"`
	UserID           string            `json:"user_id,omitempty"`
	Status           string            `json:"status,omitempty"`
	FailedRedactions map[string]string `json:"failed_redactions,omitempty"`
	Error            string            `json:"error,omitempty"`
}

func usersRedact(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<user>"); err != nil {
		return err
	}
	user := args[0]
	req := synapseadmin.RedactRequest{
		Rooms:    splitList(str(fs, "rooms")),
		Reason:   str(fs, "reason"),
		Limit:    intFlag(fs, "limit"),
		UseAdmin: boolFlag(fs, "as-admin"),
	}
	for _, r := range req.Rooms {
		if err := roomID(r); err != nil {
			return err
		}
	}
	if req.Limit < 0 {
		return usagef("--limit must be 0 or more")
	}
	now := time.Now()
	for _, f := range []struct {
		name string
		dst  **int64
	}{{"since", &req.AfterTS}, {"until", &req.BeforeTS}} {
		v := strings.TrimSpace(str(fs, f.name))
		if v == "" {
			continue
		}
		t, err := parseAgo(v, now)
		if err != nil {
			return usagef("--%s: %v", f.name, err)
		}
		ms := t.UnixMilli()
		*f.dst = &ms
	}
	if req.AfterTS != nil && req.BeforeTS != nil && *req.AfterTS > *req.BeforeTS {
		return usagef("--since is after --until")
	}
	scope := "every room they are in or banned from"
	if len(req.Rooms) > 0 {
		scope = fmt.Sprintf("%d room(s)", len(req.Rooms))
	}
	if req.AfterTS != nil {
		scope += ", sent after " + time.UnixMilli(*req.AfterTS).UTC().Format(time.RFC3339)
	}
	if req.BeforeTS != nil {
		scope += ", sent before " + time.UnixMilli(*req.BeforeTS).UTC().Format(time.RFC3339)
	}
	if !boolFlag(fs, "yes") {
		return usagef("this redacts %s's events in %s and can't be undone; pass --yes", user, scope)
	}
	poll := fs.Lookup("poll").Value.(flag.Getter).Get().(time.Duration)
	if poll <= 0 {
		return usagef("--poll must be positive")
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	if req.AfterTS != nil || req.BeforeTS != nil {
		// Older servers ignore the time window and would redact everything.
		v, err := c.Server.Version(ctx)
		if err != nil {
			return err
		}
		if !versionAtLeast(v, 1, 157) {
			return usagef("--since and --until need Synapse 1.157 or newer, this server runs %s; older servers would ignore them and redact everything", clean(v))
		}
	}
	id, err := c.Users.Redact(ctx, user, req)
	if err != nil {
		return err
	}
	if !boolFlag(fs, "wait") {
		return a.done(redactResult{RedactID: id, UserID: user}, "%s", clean(id))
	}
	fmt.Fprintf(a.env.Stderr, "redact ID %s, waiting\n", clean(id))
	for {
		st, err := c.Users.RedactStatus(ctx, id)
		if err != nil {
			return err
		}
		if st.Done() {
			return printRedactStatus(a, redactResult{RedactID: id, UserID: user, Status: st.Status, FailedRedactions: st.FailedRedactions, Error: st.Error})
		}
		if err := a.env.Sleep(ctx, poll); err != nil {
			return err
		}
	}
}

func usersRedactStatus(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<redact-id>"); err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	st, err := c.Users.RedactStatus(ctx, args[0])
	if err != nil {
		return err
	}
	return printRedactStatus(a, redactResult{RedactID: args[0], Status: st.Status, FailedRedactions: st.FailedRedactions, Error: st.Error})
}

// printRedactStatus prints a redaction job's state. A failed job, or one that
// left events unredacted, exits with 1.
func printRedactStatus(a *app, r redactResult) error {
	if a.json {
		if err := printJSON(a.env.Stdout, r); err != nil {
			return err
		}
	} else {
		pairs := []any{"redact", r.RedactID}
		if r.UserID != "" {
			pairs = append(pairs, "user", r.UserID)
		}
		pairs = append(pairs, "status", r.Status)
		if r.Error != "" {
			pairs = append(pairs, "error", clean(r.Error))
		}
		if len(r.FailedRedactions) > 0 {
			pairs = append(pairs, "failed", strconv.Itoa(len(r.FailedRedactions)))
		}
		if err := kv(a.env.Stdout, pairs...); err != nil {
			return err
		}
		ids := make([]string, 0, len(r.FailedRedactions))
		for id := range r.FailedRedactions {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			fmt.Fprintf(a.env.Stdout, "  %s: %s\n", clean(id), clean(r.FailedRedactions[id]))
		}
	}
	switch {
	case r.Status == synapseadmin.RedactStatusFailed:
		return errors.New("redaction failed")
	case len(r.FailedRedactions) > 0:
		return fmt.Errorf("%d event(s) could not be redacted", len(r.FailedRedactions))
	}
	return nil
}

func usersRatelimit(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<user>"); err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	o, err := c.Users.RatelimitOverride(ctx, args[0])
	if err != nil {
		return err
	}
	if a.json {
		if o == nil {
			return printJSON(a.env.Stdout, map[string]any{"user_id": args[0], "override": nil})
		}
		return printJSON(a.env.Stdout, map[string]any{"user_id": args[0], "override": o})
	}
	if o == nil {
		_, err := fmt.Fprintf(a.env.Stdout, "%s: no override, server limits apply\n", args[0])
		return err
	}
	return printRatelimit(a, args[0], o)
}

func printRatelimit(a *app, user string, o *synapseadmin.RatelimitOverride) error {
	// Synapse skips every rate limit when messages_per_second is 0,
	// whatever the burst count.
	if o.MessagesPerSecond == 0 {
		_, err := fmt.Fprintf(a.env.Stdout, "%s: not rate limited\n", user)
		return err
	}
	_, err := fmt.Fprintf(a.env.Stdout, "%s: %d messages/s, burst %d\n", user, o.MessagesPerSecond, o.BurstCount)
	return err
}

func usersSetRatelimit(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 3, "<user> <messages-per-second> <burst-count>"); err != nil {
		return err
	}
	var o synapseadmin.RatelimitOverride
	for i, dst := range []*int{&o.MessagesPerSecond, &o.BurstCount} {
		n, err := strconv.Atoi(args[i+1])
		if err != nil || n < 0 {
			return usagef("want a whole number of 0 or more, got %q", args[i+1])
		}
		*dst = n
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	got, err := c.Users.SetRatelimitOverride(ctx, args[0], o)
	if err != nil {
		return err
	}
	if a.json {
		return printJSON(a.env.Stdout, map[string]any{"user_id": args[0], "override": got})
	}
	return printRatelimit(a, args[0], got)
}

func usersClearRatelimit(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<user>"); err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	if err := c.Users.DeleteRatelimitOverride(ctx, args[0]); err != nil {
		return err
	}
	return a.done(map[string]any{"user_id": args[0], "override": nil}, "%s: override removed, server limits apply", args[0])
}

// sharedSecret reads the registration shared secret from --secret-file, then
// SYNAPSE_SHARED_SECRET, then SYNAPSE_SHARED_SECRET_FILE.
func (a *app) sharedSecret(fs *flag.FlagSet) (string, error) {
	path := str(fs, "secret-file")
	if path == "" {
		if s := strings.TrimSpace(a.env.Getenv("SYNAPSE_SHARED_SECRET")); s != "" {
			return s, nil
		}
		path = a.env.Getenv("SYNAPSE_SHARED_SECRET_FILE")
	}
	if path == "" {
		return "", errors.New("no shared secret: set SYNAPSE_SHARED_SECRET or SYNAPSE_SHARED_SECRET_FILE, or pass --secret-file")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("reading secret file: %w", err)
	}
	s := strings.TrimSpace(string(b))
	if s == "" {
		return "", fmt.Errorf("secret file %s is empty", path)
	}
	return s, nil
}

func usersRegister(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<localpart>"); err != nil {
		return err
	}
	local := args[0]
	if strings.HasPrefix(local, "@") || strings.Contains(local, ":") {
		return usagef("want a localpart such as alice, not a full user ID (%q)", local)
	}
	if !boolFlag(fs, "password-stdin") {
		return usagef("pass --password-stdin and pipe the password")
	}
	tokenOut := str(fs, "token-out")
	base, err := a.baseURL()
	if err != nil {
		return err
	}
	secret, err := a.sharedSecret(fs)
	if err != nil {
		return err
	}
	pw, err := a.readSecret("password")
	if err != nil {
		return err
	}
	var out *os.File
	if tokenOut != "" {
		// O_EXCL refuses existing files and symlinks, and the token never
		// lands in a file with loose permissions.
		f, err := os.OpenFile(tokenOut, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return fmt.Errorf("token file: %w", err)
		}
		out = f
	}
	removeOut := func() {
		if out != nil {
			out.Close()
			os.Remove(tokenOut)
		}
	}
	r := synapseadmin.SharedSecretRegistration{
		Username:     local,
		Password:     pw,
		Admin:        boolFlag(fs, "admin"),
		DisplayName:  str(fs, "displayname"),
		UserType:     str(fs, "user-type"),
		InhibitLogin: out == nil,
	}
	u, err := synapseadmin.RegisterWithSharedSecret(ctx, base, secret, r, a.clientOptions()...)
	if err != nil {
		removeOut()
		return err
	}
	if out != nil && u.AccessToken == "" {
		removeOut()
		return fmt.Errorf("registered %s but the server issued no access token (does it require approval for new accounts?)", clean(u.UserID))
	}
	if out != nil {
		_, werr := fmt.Fprintln(out, u.AccessToken)
		if cerr := out.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			os.Remove(tokenOut)
			return fmt.Errorf("registered %s but could not write the token file: %w", clean(u.UserID), werr)
		}
	}
	res := map[string]any{"user_id": u.UserID, "admin": r.Admin}
	if u.DeviceID != "" {
		res["device_id"] = u.DeviceID
	}
	if out != nil {
		res["token_file"] = tokenOut
	}
	if a.json {
		return printJSON(a.env.Stdout, res)
	}
	fmt.Fprintf(a.env.Stdout, "registered %s (admin: %s)\n", clean(u.UserID), yesNo(r.Admin))
	if out != nil {
		fmt.Fprintf(a.env.Stdout, "access token written to %s\n", tokenOut)
	}
	return nil
}

func usersMemberships(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<user>"); err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	m, err := c.Users.Memberships(ctx, args[0])
	if err != nil {
		return err
	}
	if m == nil {
		m = map[string]string{}
	}
	if a.json {
		return printJSON(a.env.Stdout, m)
	}
	rooms := make([]string, 0, len(m))
	for r := range m {
		rooms = append(rooms, r)
	}
	sort.Strings(rooms)
	t := newTable(a.env.Stdout, "ROOM", "MEMBERSHIP")
	for _, r := range rooms {
		t.row(r, m[r])
	}
	return t.flush()
}

func usersPushers(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<user>"); err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	ps, err := c.Users.Pushers(ctx, args[0])
	if err != nil {
		return err
	}
	if ps == nil {
		ps = []synapseadmin.Pusher{}
	}
	if a.json {
		return printJSON(a.env.Stdout, ps)
	}
	t := newTable(a.env.Stdout, "KIND", "APP", "DEVICE", "ENABLED", "TARGET")
	for _, p := range ps {
		target := p.Data.URL
		if p.Kind == "email" {
			target = p.Pushkey
		}
		t.row(p.Kind, p.AppID, p.DeviceDisplayName, yesNo(p.Enabled), target)
	}
	return t.flush()
}

func usersAccountData(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<user>"); err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	ad, err := c.Users.AccountData(ctx, args[0])
	if err != nil {
		return err
	}
	if ad.Global == nil {
		ad.Global = map[string]json.RawMessage{}
	}
	if ad.Rooms == nil {
		ad.Rooms = map[string]map[string]json.RawMessage{}
	}
	// Account data is free-form JSON, so it is always printed as JSON.
	return printJSON(a.env.Stdout, ad)
}

func usersCreateDevice(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 2, "<user> <device-id>"); err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	if err := c.Users.CreateDevice(ctx, args[0], args[1]); err != nil {
		return err
	}
	return a.done(map[string]any{"user_id": args[0], "device_id": args[1]}, "%s has device %s", args[0], args[1])
}

func usersDeleteDevices(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if len(args) < 2 {
		return usagef("want <user> <device-id>...")
	}
	user, devices := args[0], args[1:]
	if !boolFlag(fs, "yes") {
		return usagef("this deletes %d device(s) of %s and logs them out; pass --yes", len(devices), user)
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	if err := c.Users.DeleteDevices(ctx, user, devices); err != nil {
		return err
	}
	return a.done(map[string]any{"user_id": user, "deleted": devices}, "deleted %d device(s) of %s", len(devices), user)
}

// versionAtLeast reports whether a Synapse version string such as
// "1.167.1" or "1.157.0rc1" is at least major.minor.
func versionAtLeast(v string, major, minor int) bool {
	parts := strings.SplitN(strings.TrimSpace(v), ".", 3)
	if len(parts) < 2 {
		return false
	}
	maj, err := strconv.Atoi(parts[0])
	if err != nil {
		return false
	}
	digits := parts[1]
	if i := strings.IndexFunc(digits, func(r rune) bool { return r < '0' || r > '9' }); i >= 0 {
		digits = digits[:i]
	}
	min, err := strconv.Atoi(digits)
	if err != nil {
		return false
	}
	return maj > major || maj == major && min >= minor
}

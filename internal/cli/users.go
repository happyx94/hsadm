package cli

import (
	"context"
	"flag"
	"fmt"
	"sort"

	synapseadmin "github.com/happyx94/synapse-admin-go"
)

func usersGroup() *group {
	g := &group{
		name:  "users",
		short: "list, show, create, lock, suspend, redact, register users; devices, rate limits",
		commands: []*command{
			{
				name:  "list",
				short: "List local users (deactivated ones too with --deactivated, or only them with --only-deactivated).",
				flags: func(fs *flag.FlagSet) {
					fs.String("name", "", "match localpart or display name")
					fs.String("user-id", "", "match user ID")
					fs.Var(&triBool{}, "admins", "true: only admins, false: no admins")
					fs.Var(&triBool{}, "guests", "false: leave out guests")
					fs.Bool("deactivated", false, "include deactivated users")
					fs.Bool("only-deactivated", false, "list only deactivated users")
					fs.Bool("locked", false, "include locked users")
					fs.String("order-by", "", "sort field, e.g. name, creation_ts, last_seen_ts")
					fs.String("dir", "", "f (ascending, default) or b")
					fs.Int("limit", 0, "stop after this many users (0: all)")
				},
				run: usersList,
			},
			{name: "show", args: "<user>", short: "Show one user.", run: usersShow},
			{
				name:  "create",
				args:  "<user>",
				short: "Create a user. Fails if the user exists.",
				flags: func(fs *flag.FlagSet) {
					fs.Bool("password-stdin", false, "read the password from the first line of stdin")
					fs.Bool("admin", false, "make the user a server admin")
					fs.String("displayname", "", "display name")
					fs.String("user-type", "", "user type, e.g. bot or support")
				},
				run: usersCreate,
			},
			{
				name:  "deactivate",
				args:  "<user>",
				short: "Deactivate a user. Needs --yes.",
				flags: func(fs *flag.FlagSet) {
					fs.Bool("erase", false, "also mark the user as erased (GDPR)")
					fs.Bool("yes", false, "confirm")
				},
				run: usersDeactivate,
			},
			{
				name:  "reset-password",
				args:  "<user>",
				short: "Set a new password, read from the first line of stdin.",
				flags: func(fs *flag.FlagSet) {
					fs.Bool("keep-devices", false, "do not log out the user's devices")
				},
				run: usersResetPassword,
			},
			{name: "set-admin", args: "<user> <true|false>", short: "Grant or revoke server admin.", run: usersSetAdmin},
			{name: "lock", args: "<user> <true|false>", short: "Lock or unlock a local user. While locked, every API call fails with M_USER_LOCKED; sessions are kept.", run: usersLock},
			{name: "shadow-ban", args: "<user> <true|false>", short: "Shadow-ban or un-shadow-ban a local user.", run: usersShadowBan},
			{name: "whois", args: "<user>", short: "Show a user's recent IPs and user agents.", run: usersWhois},
			{name: "devices", args: "<user>", short: "List a user's devices.", run: usersDevices},
			{name: "rooms", args: "<user>", short: "List rooms the user has joined.", run: usersRooms},
			{
				name:  "media",
				args:  "<user>",
				short: "List media uploaded by a user, newest first.",
				flags: func(fs *flag.FlagSet) {
					fs.String("order-by", "", "sort field, e.g. created_ts, media_length")
					fs.String("dir", "", "f or b")
					fs.Int("limit", 0, "stop after this many items (0: all)")
				},
				run: usersMedia,
			},
		},
	}
	g.commands = append(g.commands, userExtraCommands()...)
	g.commands = append(g.commands, userActivityCommands()...)
	g.commands = append(g.commands, userCleanupCommands()...)
	return g
}

func str(fs *flag.FlagSet, name string) string { return fs.Lookup(name).Value.String() }

func boolFlag(fs *flag.FlagSet, name string) bool {
	return fs.Lookup(name).Value.(flag.Getter).Get().(bool)
}

func intFlag(fs *flag.FlagSet, name string) int {
	return fs.Lookup(name).Value.(flag.Getter).Get().(int)
}

func tri(fs *flag.FlagSet, name string) *bool { return fs.Lookup(name).Value.(*triBool).v }

func usersList(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 0, "no arguments"); err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	limit := intFlag(fs, "limit")
	if limit < 0 {
		return usagef("--limit must be 0 or more")
	}
	if boolFlag(fs, "deactivated") && boolFlag(fs, "only-deactivated") {
		return usagef("use --deactivated or --only-deactivated, not both")
	}
	opts := &synapseadmin.ListUsersOptions{
		OnlyDeactivated: boolFlag(fs, "only-deactivated"),
		Name:            str(fs, "name"),
		UserID:          str(fs, "user-id"),
		Admins:          tri(fs, "admins"),
		Guests:          tri(fs, "guests"),
		Deactivated:     boolFlag(fs, "deactivated"),
		Locked:          boolFlag(fs, "locked"),
		OrderBy:         str(fs, "order-by"),
		Dir:             str(fs, "dir"),
		Limit:           pageSize(limit),
	}
	users := []synapseadmin.User{}
	for u, err := range c.Users.All(ctx, opts) {
		if err != nil {
			return err
		}
		users = append(users, u)
		if limit > 0 && len(users) >= limit {
			break
		}
	}
	if a.json {
		return printJSON(a.env.Stdout, users)
	}
	t := newTable(a.env.Stdout, "USER", "DISPLAY NAME", "ADMIN", "DEACTIVATED", "CREATED", "LAST SEEN")
	for _, u := range users {
		t.row(u.Name, u.DisplayName, yesNo(u.Admin), yesNo(u.Deactivated), msTime(u.CreationTS), msTime(u.LastSeenTS))
	}
	return t.flush()
}

// pageSize picks a page size for an overall limit.
func pageSize(limit int) int {
	if limit > 0 && limit < 100 {
		return limit
	}
	return 100
}

func usersShow(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<user>"); err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	u, err := c.Users.Get(ctx, args[0])
	if err != nil {
		return err
	}
	if a.json {
		return printJSON(a.env.Stdout, u)
	}
	return printUser(a, u)
}

func printUser(a *app, u *synapseadmin.User) error {
	threepids := ""
	for i, t := range u.Threepids {
		if i > 0 {
			threepids += ", "
		}
		threepids += t.Medium + ":" + t.Address
	}
	return kv(a.env.Stdout,
		"user", u.Name,
		"display name", u.DisplayName,
		"avatar", u.AvatarURL,
		"admin", yesNo(u.Admin),
		"deactivated", yesNo(u.Deactivated),
		"erased", yesNo(u.Erased),
		"locked", yesNo(u.Locked),
		"suspended", yesNo(u.Suspended),
		"shadow banned", yesNo(u.ShadowBanned),
		"guest", yesNo(u.IsGuest),
		"user type", u.UserType,
		"appservice", u.AppserviceID,
		"threepids", threepids,
		"created", msTime(u.CreationTS),
		"last seen", msTime(u.LastSeenTS),
	)
}

func usersCreate(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<user>"); err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	var upd synapseadmin.UserUpdate
	if boolFlag(fs, "password-stdin") {
		pw, err := a.readSecret("password")
		if err != nil {
			return err
		}
		upd.Password = &pw
	}
	if boolFlag(fs, "admin") {
		t := true
		upd.Admin = &t
	}
	if dn := str(fs, "displayname"); dn != "" {
		upd.DisplayName = &dn
	}
	if ut := str(fs, "user-type"); ut != "" {
		upd.UserType = synapseadmin.Value(ut)
	}
	if _, err := c.Users.Get(ctx, args[0]); err == nil {
		return fmt.Errorf("%s already exists", args[0])
	} else if !isNotFound(err) {
		return err
	}
	u, created, err := c.Users.Put(ctx, args[0], upd)
	if err != nil {
		return err
	}
	if !created {
		return fmt.Errorf("%s was created by someone else meanwhile, and the given settings (password, admin, display name) were applied to it", args[0])
	}
	if a.json {
		return printJSON(a.env.Stdout, u)
	}
	fmt.Fprintf(a.env.Stdout, "created %s\n", u.Name)
	return nil
}

func usersDeactivate(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<user>"); err != nil {
		return err
	}
	if !boolFlag(fs, "yes") {
		return usagef("deactivating %s cannot be undone; pass --yes", args[0])
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	erase := boolFlag(fs, "erase")
	if err := c.Users.Deactivate(ctx, args[0], erase); err != nil {
		return err
	}
	return a.done(map[string]any{"user_id": args[0], "deactivated": true, "erased": erase}, "deactivated %s", args[0])
}

func usersResetPassword(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<user>"); err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	pw, err := a.readSecret("password")
	if err != nil {
		return err
	}
	logout := !boolFlag(fs, "keep-devices")
	if err := c.Users.ResetPassword(ctx, args[0], pw, logout); err != nil {
		return err
	}
	return a.done(map[string]any{"user_id": args[0], "password_reset": true, "logged_out": logout}, "password reset for %s", args[0])
}

// boolArg parses the true|false second argument.
func boolArg(s string) (bool, error) {
	switch s {
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	return false, usagef("second argument must be true or false")
}

func usersLock(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 2, "<user> <true|false>"); err != nil {
		return err
	}
	lock, err := boolArg(args[1])
	if err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	// PUT /v2/users creates missing users, so check first.
	if _, err := c.Users.Get(ctx, args[0]); err != nil {
		return err
	}
	_, created, err := c.Users.Put(ctx, args[0], synapseadmin.UserUpdate{Locked: &lock})
	if err != nil {
		return err
	}
	if created {
		return fmt.Errorf("%s did not exist anymore, so Synapse created it (no password, locked: %s); deactivate it with \"hsadm users deactivate %s --yes\" if that is unwanted", args[0], yesNo(lock), args[0])
	}
	return a.done(map[string]any{"user_id": args[0], "locked": lock}, "%s locked: %s", args[0], yesNo(lock))
}

func usersShadowBan(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 2, "<user> <true|false>"); err != nil {
		return err
	}
	ban, err := boolArg(args[1])
	if err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	if err := c.Users.SetShadowBan(ctx, args[0], ban); err != nil {
		return err
	}
	return a.done(map[string]any{"user_id": args[0], "shadow_banned": ban}, "%s shadow banned: %s", args[0], yesNo(ban))
}

func usersWhois(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<user>"); err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	w, err := c.Users.Whois(ctx, args[0])
	if err != nil {
		return err
	}
	if w.Devices == nil {
		w.Devices = map[string]synapseadmin.WhoisDevice{}
	}
	if a.json {
		return printJSON(a.env.Stdout, w)
	}
	// Synapse groups everything under one empty device key, so list
	// connections flat, newest first.
	var conns []synapseadmin.Connection
	for _, d := range w.Devices {
		for _, s := range d.Sessions {
			conns = append(conns, s.Connections...)
		}
	}
	sort.SliceStable(conns, func(i, j int) bool {
		if conns[i].LastSeen != conns[j].LastSeen {
			return conns[i].LastSeen > conns[j].LastSeen
		}
		return conns[i].IP < conns[j].IP
	})
	t := newTable(a.env.Stdout, "IP", "LAST SEEN", "USER AGENT")
	for _, c := range conns {
		t.row(c.IP, msTime(c.LastSeen), c.UserAgent)
	}
	return t.flush()
}

func usersSetAdmin(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 2, "<user> <true|false>"); err != nil {
		return err
	}
	admin, err := boolArg(args[1])
	if err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	if err := c.Users.SetAdmin(ctx, args[0], admin); err != nil {
		return err
	}
	return a.done(map[string]any{"user_id": args[0], "admin": admin}, "%s admin: %s", args[0], yesNo(admin))
}

func usersDevices(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<user>"); err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	devs, err := c.Users.Devices(ctx, args[0])
	if err != nil {
		return err
	}
	if devs == nil {
		devs = []synapseadmin.Device{}
	}
	if a.json {
		return printJSON(a.env.Stdout, devs)
	}
	t := newTable(a.env.Stdout, "DEVICE", "NAME", "LAST SEEN", "LAST IP")
	for _, d := range devs {
		t.row(d.DeviceID, d.DisplayName, msTime(d.LastSeenTS), d.LastSeenIP)
	}
	return t.flush()
}

func usersRooms(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<user>"); err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	rooms, err := c.Users.JoinedRooms(ctx, args[0])
	if err != nil {
		return err
	}
	if rooms == nil {
		rooms = []string{}
	}
	if a.json {
		return printJSON(a.env.Stdout, rooms)
	}
	for _, r := range rooms {
		fmt.Fprintln(a.env.Stdout, r)
	}
	return nil
}

func usersMedia(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<user>"); err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	limit := intFlag(fs, "limit")
	if limit < 0 {
		return usagef("--limit must be 0 or more")
	}
	opts := &synapseadmin.ListUserMediaOptions{
		OrderBy: str(fs, "order-by"),
		Dir:     str(fs, "dir"),
		Limit:   pageSize(limit),
	}
	items := []synapseadmin.UserMedia{}
	for m, err := range c.Users.AllMedia(ctx, args[0], opts) {
		if err != nil {
			return err
		}
		items = append(items, m)
		if limit > 0 && len(items) >= limit {
			break
		}
	}
	if a.json {
		return printJSON(a.env.Stdout, items)
	}
	t := newTable(a.env.Stdout, "MEDIA ID", "TYPE", "SIZE", "NAME", "CREATED", "QUARANTINED BY")
	for _, m := range items {
		t.row(m.MediaID, m.MediaType, humanBytes(m.MediaLength), m.UploadName, msTime(m.CreatedTS), m.QuarantinedBy)
	}
	return t.flush()
}

// done prints a result object with --json, otherwise a short line.
func (a *app) done(obj any, format string, args ...any) error {
	if a.json {
		return printJSON(a.env.Stdout, obj)
	}
	_, err := fmt.Fprintf(a.env.Stdout, format+"\n", args...)
	return err
}

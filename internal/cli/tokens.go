package cli

import (
	"context"
	"flag"
	"strconv"
	"time"

	synapseadmin "github.com/happyx94/synapse-admin-go"
)

func tokensGroup() *group {
	return &group{
		name:    "tokens",
		aliases: []string{"registration-tokens"},
		short:   "manage registration tokens",
		commands: []*command{
			{
				name:  "list",
				short: "List registration tokens.",
				flags: func(fs *flag.FlagSet) {
					fs.Var(&triBool{}, "valid", "true: only usable tokens, false: only used up or expired")
				},
				run: tokensList,
			},
			{name: "show", args: "<token>", short: "Show one token.", run: tokensShow},
			{
				name:  "create",
				short: "Create a token. Synapse generates one unless --token is set.",
				flags: func(fs *flag.FlagSet) {
					fs.String("token", "", "token string (A-Z a-z 0-9 . _ ~ -)")
					fs.Int("length", 0, "length of a generated token, 1 to 64")
					fs.Int("uses", 0, "number of allowed uses (0: unlimited)")
					fs.String("expires", "", "expiry: RFC 3339, YYYY-MM-DD, Unix ms or a duration like 7d")
				},
				run: tokensCreate,
			},
			{
				name:  "update",
				args:  "<token>",
				short: "Change allowed uses or expiry.",
				flags: func(fs *flag.FlagSet) {
					fs.String("uses", "", "number of allowed uses, or unlimited")
					fs.String("expires", "", "new expiry (as for create), or never")
				},
				run: tokensUpdate,
			},
			{
				name:  "delete",
				args:  "<token>",
				short: "Delete a token. Needs --yes.",
				flags: func(fs *flag.FlagSet) {
					fs.Bool("yes", false, "confirm")
				},
				run: tokensDelete,
			},
		},
	}
}

func tokensList(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 0, "no arguments"); err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	list, err := c.RegistrationTokens.List(ctx, tri(fs, "valid"))
	if err != nil {
		return err
	}
	if list == nil {
		list = []synapseadmin.RegistrationToken{}
	}
	return printTokens(a, list)
}

func printTokens(a *app, list []synapseadmin.RegistrationToken) error {
	if a.json {
		return printJSON(a.env.Stdout, list)
	}
	t := newTable(a.env.Stdout, "TOKEN", "USES ALLOWED", "PENDING", "COMPLETED", "EXPIRES")
	for _, tok := range list {
		uses := "unlimited"
		if tok.UsesAllowed != nil {
			uses = strconv.Itoa(*tok.UsesAllowed)
		}
		exp := "never"
		if tok.ExpiryTime != nil {
			exp = msTime(*tok.ExpiryTime)
		}
		t.row(tok.Token, uses, tok.Pending, tok.Completed, exp)
	}
	return t.flush()
}

func printToken(a *app, tok *synapseadmin.RegistrationToken) error {
	if a.json {
		return printJSON(a.env.Stdout, tok)
	}
	return printTokens(a, []synapseadmin.RegistrationToken{*tok})
}

func tokensShow(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<token>"); err != nil {
		return err
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	tok, err := c.RegistrationTokens.Get(ctx, args[0])
	if err != nil {
		return err
	}
	return printToken(a, tok)
}

func tokensCreate(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 0, "no arguments"); err != nil {
		return err
	}
	req := synapseadmin.NewRegistrationToken{Token: str(fs, "token"), Length: intFlag(fs, "length")}
	if req.Token != "" && req.Length != 0 {
		return usagef("--token and --length conflict")
	}
	if req.Length < 0 || req.Length > 64 {
		return usagef("--length must be 1 to 64")
	}
	if n := intFlag(fs, "uses"); n < 0 {
		return usagef("--uses must be 0 or more")
	} else if n > 0 {
		req.UsesAllowed = &n
	}
	if s := str(fs, "expires"); s != "" {
		t, err := parseWhen(s, time.Now())
		if err != nil {
			return usagef("--expires: %v", err)
		}
		ms := t.UnixMilli()
		req.ExpiryTime = &ms
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	tok, err := c.RegistrationTokens.Create(ctx, req)
	if err != nil {
		return err
	}
	return printToken(a, tok)
}

func tokensUpdate(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<token>"); err != nil {
		return err
	}
	var upd synapseadmin.RegistrationTokenUpdate
	uses, exp := str(fs, "uses"), str(fs, "expires")
	if uses == "" && exp == "" {
		return usagef("nothing to change: pass --uses and/or --expires")
	}
	switch uses {
	case "":
	case "unlimited":
		upd.UsesAllowed = synapseadmin.Null[int]()
	default:
		n, err := strconv.Atoi(uses)
		if err != nil || n < 0 {
			return usagef("--uses must be a number or unlimited")
		}
		upd.UsesAllowed = synapseadmin.Value(n)
	}
	switch exp {
	case "":
	case "never":
		upd.ExpiryTime = synapseadmin.Null[int64]()
	default:
		t, err := parseWhen(exp, time.Now())
		if err != nil {
			return usagef("--expires: %v", err)
		}
		upd.ExpiryTime = synapseadmin.Value(t.UnixMilli())
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	tok, err := c.RegistrationTokens.Update(ctx, args[0], upd)
	if err != nil {
		return err
	}
	return printToken(a, tok)
}

func tokensDelete(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error {
	if err := wantArgs(args, 1, "<token>"); err != nil {
		return err
	}
	if !boolFlag(fs, "yes") {
		return usagef("pass --yes to delete token %s", args[0])
	}
	c, err := a.api()
	if err != nil {
		return err
	}
	if err := c.RegistrationTokens.Delete(ctx, args[0]); err != nil {
		return err
	}
	return a.done(map[string]any{"token": args[0], "deleted": true}, "deleted token %s", args[0])
}

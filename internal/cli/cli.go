// Package cli implements the hsadm commands.
package cli

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime/debug"
	"sort"
	"strings"
	"time"

	synapseadmin "github.com/happyx94/synapse-admin-go"
)

// Version is set at build time with -ldflags "-X github.com/happyx94/hsadm/internal/cli.Version=...".
var Version = ""

// Exit codes.
const (
	exitOK       = 0
	exitError    = 1
	exitUsage    = 2
	exitNotFound = 3
)

// errTaken means the command ran and answered "no", which exits 3 like a
// missing object (users available prints "taken" and exits 3).
type errTaken struct{}

func (errTaken) Error() string { return "taken" }

// Env is everything a command touches outside the process.
type Env struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	Getenv func(string) string
	// HTTPClient overrides the client used to reach Synapse (tests).
	HTTPClient *http.Client
	// Sleep overrides time.Sleep while polling (tests).
	Sleep func(context.Context, time.Duration) error
}

// usageError makes Run print the command's usage and exit with 2.
type usageError struct{ msg string }

func (e *usageError) Error() string { return e.msg }

func usagef(format string, a ...any) error { return &usageError{fmt.Sprintf(format, a...)} }

// app holds global options and lazily built state for one invocation.
type app struct {
	env       Env
	url       string
	tokenFile string
	json      bool
	timeout   time.Duration
	client    *synapseadmin.Client
}

// command is one leaf such as "users list".
type command struct {
	name  string
	args  string // positional args for usage text
	short string
	flags func(fs *flag.FlagSet) // registers command flags
	run   func(ctx context.Context, a *app, fs *flag.FlagSet, args []string) error
}

type group struct {
	name     string
	aliases  []string
	short    string
	commands []*command
}

func groups() []*group {
	return []*group{usersGroup(), roomsGroup(), tokensGroup(), mediaGroup(), reportsGroup(), federationGroup(), statsGroup(), bgGroup(), serverGroup()}
}

const topUsage = `hsadm talks to the Synapse admin API.

Usage:
  hsadm [global flags] <group> <command> [flags] [args]

Groups:
%s
Global flags (also accepted after the group or the command):
  --url URL          homeserver base URL (env SYNAPSE_URL)
  --token-file PATH  file holding an admin access token (env SYNAPSE_TOKEN_FILE)
  --json             print JSON instead of tables
  --timeout DUR      per request timeout (default 30s)

The token is read from SYNAPSE_TOKEN, or from the token file. There is no
flag that takes the token itself, so it never lands in shell history.

Run "hsadm <group>" to list its commands, "hsadm <group> <command> -h" for flags.
Exit codes: 0 ok, 1 error, 2 usage, 3 not found.
`

// Run executes hsadm with args (without the program name) and returns the exit code.
func Run(ctx context.Context, args []string, env Env) int {
	if env.Getenv == nil {
		env.Getenv = func(string) string { return "" }
	}
	if env.Stdin == nil {
		env.Stdin = strings.NewReader("")
	}
	if env.Sleep == nil {
		env.Sleep = sleepCtx
	}
	a := &app{env: env, timeout: 30 * time.Second}

	global := flag.NewFlagSet("hsadm", flag.ContinueOnError)
	global.SetOutput(io.Discard)
	a.globalFlags(global)
	showVersion := global.Bool("version", false, "")
	if err := global.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			a.printTop(env.Stdout)
			return exitOK
		}
		fmt.Fprintf(env.Stderr, "hsadm: %v\n", err)
		return exitUsage
	}
	if *showVersion {
		fmt.Fprintln(env.Stdout, "hsadm", version())
		return exitOK
	}
	rest := global.Args()
	if len(rest) == 0 {
		a.printTop(env.Stderr)
		return exitUsage
	}
	if rest[0] == "help" {
		a.printTop(env.Stdout)
		return exitOK
	}
	if rest[0] == "version" {
		fmt.Fprintln(env.Stdout, "hsadm", version())
		return exitOK
	}
	g := findGroup(rest[0])
	if g == nil {
		fmt.Fprintf(env.Stderr, "hsadm: unknown group %q\n\n", rest[0])
		a.printTop(env.Stderr)
		return exitUsage
	}
	// Global flags may also sit between the group and the command
	// ("hsadm users --json list").
	mid := flag.NewFlagSet("hsadm "+g.name, flag.ContinueOnError)
	mid.SetOutput(io.Discard)
	a.globalFlags(mid)
	if err := mid.Parse(rest[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printGroup(env.Stdout, g)
			return exitOK
		}
		fmt.Fprintf(env.Stderr, "hsadm: %v\n\n", err)
		printGroup(env.Stderr, g)
		return exitUsage
	}
	rest = append([]string{rest[0]}, mid.Args()...)
	if len(rest) < 2 {
		printGroup(env.Stderr, g)
		return exitUsage
	}
	if rest[1] == "help" || rest[1] == "-h" || rest[1] == "--help" {
		printGroup(env.Stdout, g)
		return exitOK
	}
	cmd, used := findCommand(g, rest[1:])
	if cmd == nil {
		switch {
		case used > 0 && len(rest) > 2 && (rest[2] == "help" || rest[2] == "-h" || rest[2] == "--help"):
			printGroup(env.Stdout, g)
			return exitOK
		case used > 0 && len(rest) > 2:
			fmt.Fprintf(env.Stderr, "hsadm: unknown command %q in %s\n\n", rest[1]+" "+rest[2], g.name)
		case used > 0:
			fmt.Fprintf(env.Stderr, "hsadm: want a command after %q in %s\n\n", rest[1], g.name)
		default:
			fmt.Fprintf(env.Stderr, "hsadm: unknown command %q in %s\n\n", rest[1], g.name)
		}
		printGroup(env.Stderr, g)
		return exitUsage
	}

	fs := flag.NewFlagSet("hsadm "+g.name+" "+cmd.name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	a.globalFlags(fs)
	if cmd.flags != nil {
		cmd.flags(fs)
	}
	pos, err := parseInterspersed(fs, rest[1+used:])
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printCommand(env.Stdout, g, cmd, fs)
			return exitOK
		}
		fmt.Fprintf(env.Stderr, "hsadm: %v\n\n", err)
		printCommand(env.Stderr, g, cmd, fs)
		return exitUsage
	}
	err = cmd.run(ctx, a, fs, pos)
	if err == nil {
		return exitOK
	}
	var taken errTaken
	if errors.As(err, &taken) {
		return exitNotFound
	}
	var ue *usageError
	if errors.As(err, &ue) {
		fmt.Fprintf(env.Stderr, "hsadm: %s\n\n", clean(ue.msg))
		printCommand(env.Stderr, g, cmd, fs)
		return exitUsage
	}
	fmt.Fprintf(env.Stderr, "hsadm: %s\n", clean(err.Error()))
	if isNotFound(err) {
		return exitNotFound
	}
	return exitError
}

// isNotFound is true for Synapse's M_NOT_FOUND only, not for any 404 (a proxy
// that doesn't route /_synapse/admin also answers 404).
func isNotFound(err error) bool {
	return synapseadmin.HasErrCode(err, synapseadmin.ErrCodeNotFound)
}

func (a *app) globalFlags(fs *flag.FlagSet) {
	fs.StringVar(&a.url, "url", a.url, "homeserver base URL (env SYNAPSE_URL)")
	fs.StringVar(&a.tokenFile, "token-file", a.tokenFile, "file holding an admin access token (env SYNAPSE_TOKEN_FILE)")
	fs.BoolVar(&a.json, "json", a.json, "print JSON instead of tables")
	fs.DurationVar(&a.timeout, "timeout", a.timeout, "per request timeout")
}

func (a *app) printTop(w io.Writer) {
	var b strings.Builder
	for _, g := range groups() {
		name := g.name
		if len(g.aliases) > 0 {
			name += " (" + strings.Join(g.aliases, ", ") + ")"
		}
		fmt.Fprintf(&b, "  %-28s %s\n", name, g.short)
	}
	fmt.Fprintf(w, topUsage, b.String())
}

func printGroup(w io.Writer, g *group) {
	fmt.Fprintf(w, "Usage: hsadm %s [global flags] <command> [flags] [args]\n\nCommands:\n", g.name)
	for _, c := range g.commands {
		fmt.Fprintf(w, "  %-22s %s\n", c.name, c.short)
	}
}

func printCommand(w io.Writer, g *group, c *command, fs *flag.FlagSet) {
	fmt.Fprintf(w, "Usage: hsadm %s %s [flags] %s\n\n%s\n", g.name, c.name, c.args, c.short)
	var lines []string
	fs.VisitAll(func(f *flag.Flag) {
		switch f.Name {
		case "url", "token-file", "json", "timeout":
			return
		}
		name, usage := flag.UnquoteUsage(f)
		line := "  --" + f.Name
		if name != "" {
			line += " " + name
		}
		lines = append(lines, fmt.Sprintf("%-26s %s", line, usage))
	})
	if len(lines) > 0 {
		sort.Strings(lines)
		fmt.Fprintf(w, "\nFlags:\n%s\n", strings.Join(lines, "\n"))
	}
}

// findCommand matches the start of args against g's commands, which can be
// one word ("list") or two ("destinations list"), and returns how many args
// the name took. With no match it returns a nil command, and used is 1 when
// args[0] starts a two word name, so the caller can say a word is missing.
func findCommand(g *group, args []string) (cmd *command, used int) {
	for _, c := range g.commands {
		if c.name == args[0] {
			return c, 1
		}
	}
	for _, c := range g.commands {
		first, second, ok := strings.Cut(c.name, " ")
		if !ok || first != args[0] {
			continue
		}
		if len(args) > 1 && args[1] == second {
			return c, 2
		}
		used = 1
	}
	return nil, used
}

func findGroup(name string) *group {
	for _, g := range groups() {
		if g.name == name {
			return g
		}
		for _, al := range g.aliases {
			if al == name {
				return g
			}
		}
	}
	return nil
}

// parseInterspersed parses flags that may appear before, between or after
// positional args. Everything after a literal "--" is positional.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var tail []string
	for i, s := range args {
		if s == "--" {
			tail = append([]string(nil), args[i+1:]...)
			args = args[:i]
			break
		}
	}
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			break
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
	return append(pos, tail...), nil
}

func version() string {
	if Version != "" {
		return Version
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return "dev"
}

// api returns the Synapse client, built on first use from flags and env.
func (a *app) api() (*synapseadmin.Client, error) {
	if a.client != nil {
		return a.client, nil
	}
	base, err := a.baseURL()
	if err != nil {
		return nil, err
	}
	tok, err := a.token()
	if err != nil {
		return nil, err
	}
	c, err := synapseadmin.New(base, tok, a.clientOptions()...)
	if err != nil {
		return nil, err
	}
	a.client = c
	return c, nil
}

func (a *app) baseURL() (string, error) {
	base := a.url
	if base == "" {
		base = a.env.Getenv("SYNAPSE_URL")
	}
	if base == "" {
		return "", errors.New("no homeserver URL: set SYNAPSE_URL or pass --url")
	}
	return base, nil
}

// clientOptions returns the HTTP settings every request uses.
func (a *app) clientOptions() []synapseadmin.Option {
	hc := a.env.HTTPClient
	if hc == nil {
		hc = &http.Client{}
	}
	cp := *hc
	if a.timeout > 0 {
		cp.Timeout = a.timeout
	}
	// Never follow a redirect to another scheme or host: the client would
	// carry the admin token along (Go keeps it for same-host redirects, even
	// https to http).
	cp.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		first := via[0].URL
		if req.URL.Scheme != first.Scheme || req.URL.Host != first.Host {
			return fmt.Errorf("refusing redirect from %s://%s to %s://%s", first.Scheme, first.Host, req.URL.Scheme, req.URL.Host)
		}
		return nil
	}
	return []synapseadmin.Option{
		synapseadmin.WithHTTPClient(&cp),
		synapseadmin.WithUserAgent("hsadm/" + version()),
	}
}

func (a *app) token() (string, error) {
	if t := strings.TrimSpace(a.env.Getenv("SYNAPSE_TOKEN")); t != "" && a.tokenFile == "" {
		return t, nil
	}
	path := a.tokenFile
	if path == "" {
		path = a.env.Getenv("SYNAPSE_TOKEN_FILE")
	}
	if path == "" {
		return "", errors.New("no access token: set SYNAPSE_TOKEN or SYNAPSE_TOKEN_FILE, or pass --token-file")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("reading token file: %w", err)
	}
	t := strings.TrimSpace(string(b))
	if t == "" {
		return "", fmt.Errorf("token file %s is empty", path)
	}
	if strings.ContainsAny(t, " \t\r\n") {
		return "", fmt.Errorf("token file %s should hold only the token", path)
	}
	return t, nil
}

// readSecret reads one line from stdin, for passwords.
func (a *app) readSecret(what string) (string, error) {
	if f, ok := a.env.Stdin.(*os.File); ok {
		if st, err := f.Stat(); err == nil && st.Mode()&os.ModeCharDevice != 0 {
			return "", fmt.Errorf("pipe the %s on stdin (typing it here would echo it)", what)
		}
	}
	r := bufio.NewReader(a.env.Stdin)
	line, err := r.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("reading %s from stdin: %w", what, err)
	}
	line = strings.TrimRight(line, "\r\n")
	if line == "" {
		return "", fmt.Errorf("no %s on stdin", what)
	}
	return line, nil
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// args checks the positional arg count.
func wantArgs(args []string, n int, what string) error {
	if len(args) != n {
		for _, a := range args {
			if a == "true" || a == "false" {
				return usagef("want %s, got %d argument(s); filters like --admins take --admins=%s", what, len(args), a)
			}
		}
		return usagef("want %s, got %d argument(s)", what, len(args))
	}
	return nil
}

// triBool is a flag that is unset, true or false.
type triBool struct{ v *bool }

func (t *triBool) String() string {
	if t == nil || t.v == nil {
		return ""
	}
	return fmt.Sprint(*t.v)
}

func (t *triBool) Set(s string) error {
	switch s {
	case "true":
		v := true
		t.v = &v
	case "false":
		v := false
		t.v = &v
	default:
		return fmt.Errorf("want true or false, got %q", s)
	}
	return nil
}

func (t *triBool) IsBoolFlag() bool { return true }

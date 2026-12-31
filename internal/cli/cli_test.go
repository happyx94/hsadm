package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const testToken = "syt_test_token_value"

type req struct {
	method, path, query, body, auth string
}

// fake is a minimal Synapse admin API. Routes are "METHOD /escaped/path".
type fake struct {
	t      *testing.T
	mu     sync.Mutex
	reqs   []req
	routes map[string]func(w http.ResponseWriter, r *http.Request)
	srv    *httptest.Server
}

func newFake(t *testing.T) *fake {
	f := &fake{t: t, routes: map[string]func(http.ResponseWriter, *http.Request){}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.reqs = append(f.reqs, req{r.Method, r.URL.EscapedPath(), r.URL.RawQuery, string(b), r.Header.Get("Authorization")})
		h := f.routes[r.Method+" "+r.URL.EscapedPath()]
		f.mu.Unlock()
		r.Body = io.NopCloser(bytes.NewReader(b))
		if h == nil {
			w.WriteHeader(404)
			io.WriteString(w, `{"errcode":"M_NOT_FOUND","error":"no route"}`)
			return
		}
		h(w, r)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fake) on(route string, status int, body string) {
	f.routes[route] = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		io.WriteString(w, body)
	}
}

func (f *fake) requests() []req {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]req(nil), f.reqs...)
}

type result struct {
	code           int
	stdout, stderr string
}

func (f *fake) run(t *testing.T, stdin string, args ...string) result {
	t.Helper()
	env := map[string]string{"SYNAPSE_URL": f.srv.URL, "SYNAPSE_TOKEN": testToken}
	return runWith(t, env, stdin, args...)
}

func runWith(t *testing.T, env map[string]string, stdin string, args ...string) result {
	t.Helper()
	var out, errb bytes.Buffer
	code := Run(context.Background(), args, Env{
		Stdin:  strings.NewReader(stdin),
		Stdout: &out,
		Stderr: &errb,
		Getenv: func(k string) string { return env[k] },
		Sleep:  func(context.Context, time.Duration) error { return nil },
	})
	return result{code, out.String(), errb.String()}
}

func TestUsageAndVersion(t *testing.T) {
	cases := []struct {
		args []string
		code int
	}{
		{nil, exitUsage},
		{[]string{"help"}, exitOK},
		{[]string{"--help"}, exitOK},
		{[]string{"nope"}, exitUsage},
		{[]string{"users"}, exitUsage},
		{[]string{"users", "nope"}, exitUsage},
		{[]string{"users", "show"}, exitUsage},
		{[]string{"users", "show", "-h"}, exitOK},
		{[]string{"users", "list", "--bogus"}, exitUsage},
	}
	for _, c := range cases {
		r := runWith(t, nil, "", c.args...)
		if r.code != c.code {
			t.Errorf("%v: code %d, want %d (stderr %q)", c.args, r.code, c.code, r.stderr)
		}
	}
	r := runWith(t, nil, "", "version")
	if r.code != 0 || !strings.HasPrefix(r.stdout, "hsadm ") {
		t.Fatalf("version: %+v", r)
	}
	r = runWith(t, nil, "", "--version")
	if r.code != 0 || !strings.HasPrefix(r.stdout, "hsadm ") {
		t.Fatalf("--version: %+v", r)
	}
}

func TestConfigErrors(t *testing.T) {
	r := runWith(t, nil, "", "server", "version")
	if r.code != exitError || !strings.Contains(r.stderr, "SYNAPSE_URL") {
		t.Fatalf("no url: %+v", r)
	}
	r = runWith(t, map[string]string{"SYNAPSE_URL": "https://example.org"}, "", "server", "version")
	if r.code != exitError || !strings.Contains(r.stderr, "SYNAPSE_TOKEN") {
		t.Fatalf("no token: %+v", r)
	}
	empty := filepath.Join(t.TempDir(), "tok")
	os.WriteFile(empty, []byte("\n"), 0o600)
	r = runWith(t, map[string]string{"SYNAPSE_URL": "https://example.org"}, "", "server", "version", "--token-file", empty)
	if r.code != exitError || !strings.Contains(r.stderr, "empty") {
		t.Fatalf("empty token file: %+v", r)
	}
}

func TestTokenFileWinsOverEnvAndIsTrimmed(t *testing.T) {
	f := newFake(t)
	f.on("GET /_synapse/admin/v1/server_version", 200, `{"server_version":"1.167.1"}`)
	path := filepath.Join(t.TempDir(), "tok")
	os.WriteFile(path, []byte("from_file\n"), 0o600)
	r := runWith(t, map[string]string{"SYNAPSE_URL": f.srv.URL, "SYNAPSE_TOKEN": "from_env"}, "",
		"--token-file", path, "server", "version")
	if r.code != 0 || strings.TrimSpace(r.stdout) != "1.167.1" {
		t.Fatalf("%+v", r)
	}
	if got := f.requests()[0].auth; got != "Bearer from_file" {
		t.Fatalf("auth = %q", got)
	}
	// SYNAPSE_TOKEN_FILE from env also works.
	r = runWith(t, map[string]string{"SYNAPSE_URL": f.srv.URL, "SYNAPSE_TOKEN_FILE": path}, "", "server", "version")
	if r.code != 0 {
		t.Fatalf("%+v", r)
	}
}

func TestErrorsDoNotLeakToken(t *testing.T) {
	f := newFake(t)
	f.on("GET /_synapse/admin/v1/server_version", 401, `{"errcode":"M_UNKNOWN_TOKEN","error":"Invalid access token passed."}`)
	r := f.run(t, "", "server", "version")
	if r.code != exitError || !strings.Contains(r.stderr, "M_UNKNOWN_TOKEN") {
		t.Fatalf("%+v", r)
	}
	if strings.Contains(r.stderr+r.stdout, testToken) {
		t.Fatal("token printed")
	}
}

func TestUsersListPaginatesAndLimits(t *testing.T) {
	f := newFake(t)
	f.routes["GET /_synapse/admin/v2/users"] = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("from") == "" {
			io.WriteString(w, `{"users":[{"name":"@a:example.org","admin":true,"creation_ts":1700000000000},{"name":"@b:example.org"}],"next_token":"2","total":3}`)
			return
		}
		io.WriteString(w, `{"users":[{"name":"@c:example.org","deactivated":true}],"total":3}`)
	}
	r := f.run(t, "", "users", "list", "--json", "--deactivated", "--admins=false")
	if r.code != 0 {
		t.Fatalf("%+v", r)
	}
	var users []map[string]any
	if err := json.Unmarshal([]byte(r.stdout), &users); err != nil || len(users) != 3 {
		t.Fatalf("users = %v, %v (%s)", users, err, r.stdout)
	}
	q := f.requests()[0].query
	if !strings.Contains(q, "deactivated=true") || !strings.Contains(q, "admins=false") {
		t.Fatalf("query = %q", q)
	}

	f.reqs = nil
	r = f.run(t, "", "users", "list", "--limit", "1")
	if r.code != 0 || len(f.requests()) != 1 || !strings.Contains(f.requests()[0].query, "limit=1") {
		t.Fatalf("limit: %+v %v", r, f.requests())
	}
	lines := strings.Split(strings.TrimSpace(r.stdout), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "USER") || !strings.Contains(lines[1], "@a:example.org") ||
		!strings.Contains(lines[1], "2023-11-14") {
		t.Fatalf("table:\n%s", r.stdout)
	}
}

func TestEmptyListIsJSONArray(t *testing.T) {
	f := newFake(t)
	f.on("GET /_synapse/admin/v2/users", 200, `{"users":[],"total":0}`)
	r := f.run(t, "", "users", "list", "--json")
	if r.code != 0 || strings.TrimSpace(r.stdout) != "[]" {
		t.Fatalf("%+v", r)
	}
}

func TestUsersShowNotFoundExit3(t *testing.T) {
	f := newFake(t)
	r := f.run(t, "", "users", "show", "@nobody:example.org")
	if r.code != exitNotFound {
		t.Fatalf("%+v", r)
	}
	if p := f.requests()[0].path; p != "/_synapse/admin/v2/users/@nobody:example.org" {
		t.Fatalf("path %q", p)
	}
}

func TestFlagsAfterArgs(t *testing.T) {
	f := newFake(t)
	f.on("GET /_synapse/admin/v2/users/@a:example.org", 200, `{"name":"@a:example.org","displayname":"A"}`)
	r := f.run(t, "", "users", "show", "@a:example.org", "--json")
	if r.code != 0 || !strings.Contains(r.stdout, `"displayname": "A"`) {
		t.Fatalf("%+v", r)
	}
	r = f.run(t, "", "users", "show", "@a:example.org")
	if r.code != 0 || !strings.Contains(r.stdout, "display name:") {
		t.Fatalf("%+v", r)
	}
	// "--" ends flags.
	r = f.run(t, "", "users", "show", "--", "--json")
	if r.code != exitNotFound {
		t.Fatalf("after --: %+v", r)
	}
}

func TestUsersCreate(t *testing.T) {
	f := newFake(t)
	f.on("PUT /_synapse/admin/v2/users/@new:example.org", 201, `{"name":"@new:example.org","admin":true}`)
	r := f.run(t, "s3cret pass\n", "users", "create", "@new:example.org", "--password-stdin", "--admin", "--displayname", "New")
	if r.code != 0 || !strings.Contains(r.stdout, "created @new:example.org") {
		t.Fatalf("%+v", r)
	}
	reqs := f.requests()
	if len(reqs) != 2 || reqs[0].method != "GET" || reqs[1].method != "PUT" {
		t.Fatalf("reqs %v", reqs)
	}
	var body map[string]any
	json.Unmarshal([]byte(reqs[1].body), &body)
	if body["password"] != "s3cret pass" || body["admin"] != true || body["displayname"] != "New" {
		t.Fatalf("body %v", body)
	}
	if strings.Contains(r.stdout+r.stderr, "s3cret") {
		t.Fatal("password printed")
	}

	f.on("GET /_synapse/admin/v2/users/@old:example.org", 200, `{"name":"@old:example.org"}`)
	r = f.run(t, "", "users", "create", "@old:example.org")
	if r.code != exitError || !strings.Contains(r.stderr, "already exists") {
		t.Fatalf("exists: %+v", r)
	}
	r = f.run(t, "", "users", "create", "@x:example.org", "--password-stdin")
	if r.code != exitError || !strings.Contains(r.stderr, "no password") {
		t.Fatalf("no stdin: %+v", r)
	}
}

func TestResetPassword(t *testing.T) {
	f := newFake(t)
	f.on("POST /_synapse/admin/v1/reset_password/@a:example.org", 200, `{}`)
	r := f.run(t, "new pw\r\n", "users", "reset-password", "@a:example.org", "--keep-devices")
	if r.code != 0 {
		t.Fatalf("%+v", r)
	}
	var body map[string]any
	json.Unmarshal([]byte(f.requests()[0].body), &body)
	if body["new_password"] != "new pw" || body["logout_devices"] != false {
		t.Fatalf("body %v", body)
	}
	r = f.run(t, "", "users", "reset-password", "@a:example.org")
	if r.code != exitError || len(f.requests()) != 1 {
		t.Fatalf("empty stdin: %+v", r)
	}
}

func TestDestructiveNeedsYes(t *testing.T) {
	f := newFake(t)
	for _, args := range [][]string{
		{"users", "deactivate", "@a:example.org"},
		{"rooms", "delete", "!r:example.org"},
		{"tokens", "delete", "abc"},
		{"media", "delete", "mxc://example.org/abc"},
		{"media", "delete-before", "--before", "90d"},
		{"media", "purge-remote", "--before", "30d"},
		{"rooms", "purge-history", "!r:example.org", "--before", "90d"},
		{"rooms", "purge-history", "!r:example.org", "--event", "$e"},
		{"rooms", "upgrade", "!r:example.org"},
		{"rooms", "upgrade", "!r:example.org", "--to", "11"},
	} {
		r := f.run(t, "", args...)
		if r.code != exitUsage || !strings.Contains(r.stderr, "--yes") {
			t.Errorf("%v: %+v", args, r)
		}
	}
	if n := len(f.requests()); n != 0 {
		t.Fatalf("%d requests made without --yes", n)
	}
}

func TestDeactivate(t *testing.T) {
	f := newFake(t)
	f.on("POST /_synapse/admin/v1/deactivate/@a:example.org", 200, `{"id_server_unbind_result":"success"}`)
	r := f.run(t, "", "users", "deactivate", "@a:example.org", "--erase", "--yes", "--json")
	if r.code != 0 || !strings.Contains(r.stdout, `"erased": true`) {
		t.Fatalf("%+v", r)
	}
	if !strings.Contains(f.requests()[0].body, `"erase":true`) {
		t.Fatalf("body %s", f.requests()[0].body)
	}
}

func TestRoomsDeleteWait(t *testing.T) {
	f := newFake(t)
	f.on("DELETE /_synapse/admin/v2/rooms/%21r:example.org", 200, `{"delete_id":"del1"}`)
	n := 0
	f.routes["GET /_synapse/admin/v2/rooms/delete_status/del1"] = func(w http.ResponseWriter, r *http.Request) {
		n++
		st := "active"
		if n >= 3 {
			st = "complete"
		}
		io.WriteString(w, `{"delete_id":"del1","room_id":"!r:example.org","status":"`+st+`","shutdown_room":{"kicked_users":["@a:example.org"]}}`)
	}
	r := f.run(t, "", "rooms", "delete", "!r:example.org", "--yes", "--block", "--no-purge", "--wait")
	if r.code != 0 || n != 3 || !strings.Contains(r.stdout, "complete") {
		t.Fatalf("n=%d %+v", n, r)
	}
	var body map[string]any
	json.Unmarshal([]byte(f.requests()[0].body), &body)
	if body["block"] != true || body["purge"] != false {
		t.Fatalf("body %v", body)
	}

	f.routes["GET /_synapse/admin/v2/rooms/delete_status/del1"] = func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"delete_id":"del1","status":"failed","error":"boom"}`)
	}
	r = f.run(t, "", "rooms", "delete", "!r:example.org", "--yes", "--wait", "--json")
	if r.code != exitError || !strings.Contains(r.stderr, "boom") || !strings.Contains(r.stdout, `"status": "failed"`) {
		t.Fatalf("failed: %+v", r)
	}

	r = f.run(t, "", "rooms", "delete", "#alias:example.org", "--yes")
	if r.code != exitUsage {
		t.Fatalf("alias: %+v", r)
	}
	r = f.run(t, "", "rooms", "delete", "!r:example.org", "--yes")
	if r.code != 0 || strings.TrimSpace(r.stdout) != "del1" {
		t.Fatalf("no wait: %+v", r)
	}
}

func TestRoomsListAndDeleteStatusByRoom(t *testing.T) {
	f := newFake(t)
	f.routes["GET /_synapse/admin/v1/rooms"] = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("from") == "" {
			io.WriteString(w, `{"rooms":[{"room_id":"!a:example.org","name":"A","joined_members":2}],"next_batch":1,"total_rooms":2}`)
			return
		}
		io.WriteString(w, `{"rooms":[{"room_id":"!b:example.org","name":"B"}],"total_rooms":2}`)
	}
	r := f.run(t, "", "rooms", "list", "--search", "a", "--public=true")
	if r.code != 0 || !strings.Contains(r.stdout, "!a:example.org") || !strings.Contains(r.stdout, "!b:example.org") {
		t.Fatalf("%+v", r)
	}
	if q := f.requests()[0].query; !strings.Contains(q, "search_term=a") || !strings.Contains(q, "public_rooms=true") {
		t.Fatalf("query %q", q)
	}
	f.on("GET /_synapse/admin/v2/rooms/%21a:example.org/delete_status", 200, `{"results":[{"delete_id":"d1","status":"complete"},{"delete_id":"d2","status":"failed"}]}`)
	r = f.run(t, "", "rooms", "delete-status", "--room", "!a:example.org", "--json")
	var list []map[string]any
	if r.code != 0 || json.Unmarshal([]byte(r.stdout), &list) != nil || len(list) != 2 || list[0]["room_id"] != "!a:example.org" {
		t.Fatalf("%+v", r)
	}
	r = f.run(t, "", "rooms", "delete-status")
	if r.code != exitUsage {
		t.Fatalf("no args: %+v", r)
	}
}

func TestTokens(t *testing.T) {
	f := newFake(t)
	f.on("POST /_synapse/admin/v1/registration_tokens/new", 200, `{"token":"abcd","uses_allowed":5,"pending":0,"completed":0,"expiry_time":null}`)
	r := f.run(t, "", "tokens", "create", "--uses", "5", "--expires", "7d")
	if r.code != 0 || !strings.Contains(r.stdout, "abcd") || !strings.Contains(r.stdout, "never") {
		t.Fatalf("%+v", r)
	}
	var body map[string]any
	json.Unmarshal([]byte(f.requests()[0].body), &body)
	exp, _ := body["expiry_time"].(float64)
	want := float64(time.Now().Add(7 * 24 * time.Hour).UnixMilli())
	if body["uses_allowed"] != float64(5) || exp < want-60000 || exp > want+60000 {
		t.Fatalf("body %v", body)
	}

	f.on("PUT /_synapse/admin/v1/registration_tokens/abcd", 200, `{"token":"abcd","uses_allowed":null,"pending":0,"completed":1,"expiry_time":null}`)
	r = f.run(t, "", "tokens", "update", "abcd", "--uses", "unlimited", "--expires", "never", "--json")
	if r.code != 0 || !strings.Contains(r.stdout, `"uses_allowed": null`) {
		t.Fatalf("%+v", r)
	}
	if b := f.requests()[1].body; !strings.Contains(b, `"uses_allowed":null`) || !strings.Contains(b, `"expiry_time":null`) {
		t.Fatalf("update body %s", b)
	}
	r = f.run(t, "", "tokens", "update", "abcd")
	if r.code != exitUsage {
		t.Fatalf("empty update: %+v", r)
	}
	r = f.run(t, "", "tokens", "create", "--token", "x", "--length", "8")
	if r.code != exitUsage {
		t.Fatalf("conflict: %+v", r)
	}
}

func TestMedia(t *testing.T) {
	f := newFake(t)
	f.on("POST /_synapse/admin/v1/media/quarantine/example.org/aaa", 200, `{}`)
	f.on("POST /_synapse/admin/v1/media/quarantine/other.org/bbb", 200, `{}`)
	r := f.run(t, "", "media", "quarantine", "mxc://example.org/aaa", "mxc://other.org/bbb")
	if r.code != 0 || strings.Count(r.stdout, "quarantined") != 2 {
		t.Fatalf("%+v", r)
	}
	r = f.run(t, "", "media", "quarantine", "https://example.org/aaa")
	if r.code != exitUsage {
		t.Fatalf("bad mxc: %+v", r)
	}

	f.on("GET /_synapse/admin/v1/users/@a:example.org/media", 200, `{"media":[{"media_id":"m1","media_length":2048,"upload_name":"cat.png"}],"total":1}`)
	r = f.run(t, "", "media", "list", "--user", "@a:example.org")
	if r.code != 0 || !strings.Contains(r.stdout, "2.0 KiB") || !strings.Contains(r.stdout, "cat.png") {
		t.Fatalf("user media: %+v", r)
	}
	f.on("GET /_synapse/admin/v1/room/%21r:example.org/media", 200, `{"local":["mxc://example.org/l1"],"remote":[]}`)
	r = f.run(t, "", "media", "list", "--room", "!r:example.org", "--json")
	if r.code != 0 || !strings.Contains(r.stdout, `"origin": "local"`) || !strings.Contains(r.stdout, `"mxc": "mxc://example.org/l1"`) {
		t.Fatalf("room media: %+v", r)
	}
	r = f.run(t, "", "media", "list")
	if r.code != exitUsage {
		t.Fatalf("no target: %+v", r)
	}

	f.on("POST /_synapse/admin/v1/media/delete", 200, `{"deleted_media":["x"],"total":1}`)
	r = f.run(t, "", "media", "delete-before", "--before", "2024-01-01", "--size-gt", "10", "--include-avatars", "--yes")
	if r.code != 0 || !strings.Contains(r.stdout, "deleted 1") {
		t.Fatalf("delete-before: %+v", r)
	}
	q := f.requests()[len(f.requests())-1].query
	if !strings.Contains(q, "before_ts=1704067200000") || !strings.Contains(q, "keep_profiles=false") || !strings.Contains(q, "size_gt=10") {
		t.Fatalf("query %q", q)
	}
}

func TestBackgroundUpdates(t *testing.T) {
	f := newFake(t)
	f.on("GET /_synapse/admin/v1/background_updates/status", 200, `{"enabled":true,"current_updates":{"main":{"name":"populate_x","total_item_count":50,"total_duration_ms":1000,"average_items_per_ms":0.05}}}`)
	r := f.run(t, "", "bg", "status")
	if r.code != 0 || !strings.Contains(r.stdout, "enabled: yes") || !strings.Contains(r.stdout, "populate_x") {
		t.Fatalf("%+v", r)
	}
	f.on("POST /_synapse/admin/v1/background_updates/enabled", 200, `{"enabled":false}`)
	r = f.run(t, "", "background-updates", "disable", "--json")
	if r.code != 0 || !strings.Contains(r.stdout, `"enabled": false`) || !strings.Contains(f.requests()[1].body, `"enabled":false`) {
		t.Fatalf("%+v", r)
	}
}

func TestCleanStripsControlChars(t *testing.T) {
	f := newFake(t)
	f.on("GET /_synapse/admin/v1/rooms/%21r:example.org", 200, `{"room_id":"!r:example.org","name":"evil\u001b[2Jname","topic":"line1\nline2\u0007"}`)
	r := f.run(t, "", "rooms", "show", "!r:example.org")
	if r.code != 0 || strings.ContainsAny(r.stdout, "\x1b\x07") || strings.Contains(r.stdout, "line1\nline2") {
		t.Fatalf("%q", r.stdout)
	}
	r = f.run(t, "", "rooms", "show", "!r:example.org", "--json")
	if !strings.Contains(r.stdout, `\u001b`) {
		t.Fatalf("JSON should keep the raw value escaped: %s", r.stdout)
	}
}

func TestNotFoundOnlyForMNotFound(t *testing.T) {
	f := newFake(t)
	f.on("GET /_synapse/admin/v2/users/@a:example.org", 404, `{"errcode":"M_UNRECOGNIZED","error":"Unrecognized request"}`)
	if r := f.run(t, "", "users", "show", "@a:example.org"); r.code != exitError {
		t.Fatalf("M_UNRECOGNIZED: %+v", r)
	}
	f.on("GET /_synapse/admin/v2/users/@b:example.org", 404, `<html>nginx</html>`)
	if r := f.run(t, "", "users", "show", "@b:example.org"); r.code != exitError {
		t.Fatalf("proxy 404: %+v", r)
	}
	// users create must not PUT when the pre-check 404 isn't M_NOT_FOUND.
	f.reqs = nil
	if r := f.run(t, "", "users", "create", "@b:example.org"); r.code != exitError || len(f.requests()) != 1 {
		t.Fatalf("create after proxy 404: %+v %v", r, f.requests())
	}
}

func TestDeleteStatusNoTasks(t *testing.T) {
	f := newFake(t)
	f.on("GET /_synapse/admin/v2/rooms/%21r:example.org/delete_status", 404, `{"errcode":"M_NOT_FOUND","error":"No delete task for room_id"}`)
	r := f.run(t, "", "rooms", "delete-status", "--room", "!r:example.org", "--json")
	if r.code != 0 || strings.TrimSpace(r.stdout) != "[]" {
		t.Fatalf("%+v", r)
	}
}

func TestRoomAliasRejected(t *testing.T) {
	f := newFake(t)
	for _, args := range [][]string{
		{"rooms", "show", "#a:example.org"},
		{"rooms", "members", "#a:example.org"},
		{"rooms", "block", "#a:example.org"},
		{"media", "list", "--room", "#a:example.org"},
		{"media", "list", "--room", "!a:example.org", "--limit", "3"},
		{"rooms", "delete", "!a:example.org", "--yes", "--message", "bye"},
		{"users", "list", "true"},
	} {
		if r := f.run(t, "", args...); r.code != exitUsage {
			t.Errorf("%v: %+v", args, r)
		}
	}
	if len(f.requests()) != 0 {
		t.Fatalf("requests made: %v", f.requests())
	}
}

func TestRedirectToOtherHostRefused(t *testing.T) {
	other := newFake(t)
	other.on("GET /_synapse/admin/v1/server_version", 200, `{"server_version":"x"}`)
	f := newFake(t)
	f.routes["GET /_synapse/admin/v1/server_version"] = func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.srv.URL+r.URL.Path, http.StatusFound)
	}
	r := f.run(t, "", "server", "version")
	if r.code != exitError || !strings.Contains(r.stderr, "refusing redirect") {
		t.Fatalf("%+v", r)
	}
	if len(other.requests()) != 0 {
		t.Fatal("token sent to other host")
	}
}

func TestHelpGoesToStdout(t *testing.T) {
	for _, args := range [][]string{{"help"}, {"--help"}, {"users", "help"}, {"users", "list", "-h"}} {
		r := runWith(t, nil, "", args...)
		if r.code != 0 || r.stdout == "" {
			t.Errorf("%v: %+v", args, r)
		}
	}
}

func TestParseWhen(t *testing.T) {
	now := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	cases := map[string]time.Time{
		"2026-01-01":           time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		"2026-01-01T05:00:00Z": time.Date(2026, 1, 1, 5, 0, 0, 0, time.UTC),
		"1767225600000":        time.UnixMilli(1767225600000),
		"2d":                   now.Add(-48 * time.Hour),
		"90m":                  now.Add(-90 * time.Minute),
		"0.5d":                 now.Add(-12 * time.Hour),
		"36500d":               now.Add(-36500 * 24 * time.Hour),
	}
	for in, want := range cases {
		got, err := parseAgo(in, now)
		if err != nil || !got.Equal(want) {
			t.Errorf("parseAgo(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	if got, _ := parseWhen("1d", now); !got.Equal(now.Add(24 * time.Hour)) {
		t.Errorf("parseWhen 1d = %v", got)
	}
	for _, bad := range []string{"", "soon", "-3d", "-1h", "12.5.3", "3xd", "0", "0d", "1e12d", "0s", "36501d", "NaNd", "nand", "+Infd", "30D", " 30d", "2026-02-30"} {
		if _, err := parseAgo(bad, now); err == nil {
			t.Errorf("parseAgo(%q) accepted", bad)
		}
		if _, err := parseWhen(bad, now); err == nil {
			t.Errorf("parseWhen(%q) accepted", bad)
		}
	}
}

func TestGlobalFlagsAfterGroup(t *testing.T) {
	f := newFake(t)
	f.on("GET /_synapse/admin/v2/users/@a:example.org", 200, `{"name":"@a:example.org","displayname":"A"}`)
	r := f.run(t, "", "users", "--json", "show", "@a:example.org")
	if r.code != 0 || !strings.Contains(r.stdout, `"displayname": "A"`) {
		t.Fatalf("%+v", r)
	}
	// --url between group and command wins over SYNAPSE_URL.
	r = runWith(t, map[string]string{"SYNAPSE_URL": "http://192.0.2.1:1", "SYNAPSE_TOKEN": testToken}, "",
		"users", "--url", f.srv.URL, "--timeout=5s", "show", "@a:example.org")
	if r.code != 0 || !strings.Contains(r.stdout, "display name:") {
		t.Fatalf("--url after group: %+v", r)
	}
	for _, c := range []struct {
		args []string
		code int
	}{
		{[]string{"users", "--json"}, exitUsage},
		{[]string{"users", "-h"}, exitOK},
		{[]string{"users", "--json", "help"}, exitOK},
		{[]string{"users", "--bogus", "show"}, exitUsage},
		{[]string{"users", "--url"}, exitUsage},
	} {
		r := runWith(t, nil, "", c.args...)
		if r.code != c.code {
			t.Errorf("%v: code %d, want %d (stderr %q)", c.args, r.code, c.code, r.stderr)
		}
	}
}

func TestBgResign(t *testing.T) {
	f := newFake(t)
	f.on("POST /_synapse/admin/v1/background_updates/start_job", 200, `{}`)
	key := "ed25519:old XGX0JRS2Af3be3knz2fBiRbApjm2Dh61gXDJA8kcJNI"

	r := f.run(t, "", "bg", "resign")
	if r.code != exitUsage || !strings.Contains(r.stderr, "--yes") || len(f.requests()) != 0 {
		t.Fatalf("no --yes: %+v", r)
	}
	for _, bad := range []string{"old", "ed25519: abc", "ed25519:k", "ed25519:k not*base64", "curve:k abcd",
		"ed25519:k YWJj", "ed25519:bad-id XGX0JRS2Af3be3knz2fBiRbApjm2Dh61gXDJA8kcJNI", "ed25519: XGX0JRS2Af3be3knz2fBiRbApjm2Dh61gXDJA8kcJNI"} {
		r = f.run(t, "", "bg", "resign", "--old-key", bad, "--yes")
		if r.code != exitUsage || !strings.Contains(r.stderr, "--old-key") {
			t.Fatalf("bad key %q: %+v", bad, r)
		}
	}
	for _, b := range []string{"nonsense", "1969-12-31", "1970-01-01T00:00:00Z", "1700000000"} {
		r = f.run(t, "", "bg", "resign", "--before", b, "--yes")
		if r.code != exitUsage {
			t.Fatalf("bad before %q: %+v", b, r)
		}
	}
	r = f.run(t, "", "bg", "start", "event_resign")
	if r.code != exitUsage || !strings.Contains(r.stderr, "bg resign") {
		t.Fatalf("start event_resign: %+v", r)
	}
	if len(f.requests()) != 0 {
		t.Fatalf("sent requests on usage errors: %+v", f.requests())
	}

	r = f.run(t, "", "bg", "resign", "--yes")
	if r.code != 0 || !strings.Contains(r.stdout, "started event_resign") {
		t.Fatalf("%+v", r)
	}
	var body map[string]any
	json.Unmarshal([]byte(f.requests()[0].body), &body)
	if len(body) != 1 || body["job_name"] != "event_resign" {
		t.Fatalf("body %v", body)
	}

	r = f.run(t, "", "bg", "resign", "--old-key", key, "--before", "2026-01-02", "--yes", "--json")
	if r.code != 0 {
		t.Fatalf("%+v", r)
	}
	body = nil
	json.Unmarshal([]byte(f.requests()[1].body), &body)
	want := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC).UnixMilli()
	if body["old_key"] != key || body["before_ts"] != float64(want) {
		t.Fatalf("body %v", body)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(r.stdout), &out); err != nil || out["started"] != true || out["before_ts"] != float64(want) {
		t.Fatalf("json out %q", r.stdout)
	}
	// Padded base64 is fine too, and odd spacing is normalized.
	r = f.run(t, "", "bg", "resign", "--old-key", " ed25519:old\t\tXGX0JRS2Af3be3knz2fBiRbApjm2Dh61gXDJA8kcJNI= ", "--yes")
	if r.code != 0 {
		t.Fatalf("padded: %+v", r)
	}
	body = nil
	reqs := f.requests()
	json.Unmarshal([]byte(reqs[len(reqs)-1].body), &body)
	if body["old_key"] != key+"=" {
		t.Fatalf("normalized key %v", body["old_key"])
	}
	f.on("POST /_synapse/admin/v1/background_updates/start_job", 400, `{"errcode":"M_UNKNOWN","error":"Job event_resign is already in queue of background updates."}`)
	r = f.run(t, "", "bg", "resign", "--yes")
	if r.code != exitError || !strings.Contains(r.stderr, "already queued") {
		t.Fatalf("queued: %+v", r)
	}
}

func TestUsersLock(t *testing.T) {
	f := newFake(t)
	r := f.run(t, "", "users", "lock", "@gone:example.org", "true")
	if r.code != exitNotFound {
		t.Fatalf("missing user: %+v", r)
	}
	for _, q := range f.requests() {
		if q.method == "PUT" {
			t.Fatalf("PUT sent for missing user")
		}
	}
	f.on("GET /_synapse/admin/v2/users/@a:example.org", 200, `{"name":"@a:example.org"}`)
	f.on("PUT /_synapse/admin/v2/users/@a:example.org", 200, `{"name":"@a:example.org","locked":true}`)
	r = f.run(t, "", "users", "lock", "@a:example.org", "true")
	reqs := f.requests()
	if r.code != 0 || !strings.Contains(r.stdout, "locked: yes") || reqs[len(reqs)-1].body != `{"locked":true}` {
		t.Fatalf("%+v %+v", r, reqs[len(reqs)-1])
	}
	r = f.run(t, "", "users", "lock", "@a:example.org", "false", "--json")
	reqs = f.requests()
	if r.code != 0 || !strings.Contains(r.stdout, `"locked": false`) || reqs[len(reqs)-1].body != `{"locked":false}` {
		t.Fatalf("%+v", r)
	}
	if r = f.run(t, "", "users", "lock", "@a:example.org", "yes"); r.code != exitUsage {
		t.Fatalf("bad bool: %+v", r)
	}
	f.on("PUT /_synapse/admin/v2/users/@a:example.org", 201, `{"name":"@a:example.org","locked":true}`)
	if r = f.run(t, "", "users", "lock", "@a:example.org", "true"); r.code != exitError || !strings.Contains(r.stderr, "deactivate") {
		t.Fatalf("created: %+v", r)
	}
}

func TestUsersShadowBan(t *testing.T) {
	f := newFake(t)
	f.on("POST /_synapse/admin/v1/users/@a:example.org/shadow_ban", 200, `{}`)
	f.on("DELETE /_synapse/admin/v1/users/@a:example.org/shadow_ban", 200, `{}`)
	r := f.run(t, "", "users", "shadow-ban", "@a:example.org", "true")
	if r.code != 0 || !strings.Contains(r.stdout, "shadow banned: yes") || f.requests()[0].method != "POST" {
		t.Fatalf("%+v", r)
	}
	r = f.run(t, "", "users", "shadow-ban", "@a:example.org", "false", "--json")
	if r.code != 0 || !strings.Contains(r.stdout, `"shadow_banned": false`) || f.requests()[1].method != "DELETE" {
		t.Fatalf("%+v", r)
	}
}

func TestUsersWhois(t *testing.T) {
	f := newFake(t)
	// Synapse puts every connection under one empty device key.
	f.on("GET /_synapse/admin/v1/whois/@a:example.org", 200, `{"user_id":"@a:example.org","devices":{
		"":{"sessions":[{"connections":[
			{"ip":"203.0.113.1","last_seen":1000,"user_agent":"old\u001b[31m"},
			{"ip":"203.0.113.2","last_seen":2000,"user_agent":"new"}]}]}}}`)
	r := f.run(t, "", "users", "whois", "@a:example.org")
	if r.code != 0 || strings.Contains(r.stdout, "\x1b") {
		t.Fatalf("%+v", r)
	}
	lines := strings.Split(strings.TrimSpace(r.stdout), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[1], "203.0.113.2") || !strings.HasPrefix(lines[2], "203.0.113.1") {
		t.Fatalf("order: %q", r.stdout)
	}
	f.on("GET /_synapse/admin/v1/whois/@b:example.org", 200, `{"user_id":"@b:example.org","devices":{"":{"sessions":[{"connections":[]}]}}}`)
	r = f.run(t, "", "users", "whois", "@b:example.org")
	if r.code != 0 || !strings.HasPrefix(r.stdout, "IP") || strings.Count(strings.TrimSpace(r.stdout), "\n") != 0 {
		t.Fatalf("%+v", r)
	}
	f.on("GET /_synapse/admin/v1/whois/@c:example.org", 200, `{"user_id":"@c:example.org"}`)
	r = f.run(t, "", "users", "whois", "@c:example.org", "--json")
	if r.code != 0 || !strings.Contains(r.stdout, `"devices": {}`) {
		t.Fatalf("%+v", r)
	}
}

func TestRoomsPurgeHistory(t *testing.T) {
	f := newFake(t)
	route := "POST /_synapse/admin/v1/purge_history/%21r:example.org"
	f.on(route, 200, `{"purge_id":"pg1"}`)
	n := 0
	f.routes["GET /_synapse/admin/v1/purge_history_status/pg1"] = func(w http.ResponseWriter, r *http.Request) {
		n++
		st := "active"
		if n >= 2 {
			st = "complete"
		}
		io.WriteString(w, `{"status":"`+st+`"}`)
	}

	before := time.Now().Add(-90 * 24 * time.Hour).UnixMilli()
	r := f.run(t, "", "rooms", "purge-history", "!r:example.org", "--before", "90d", "--yes", "--wait", "--json")
	if r.code != 0 || n != 2 || !strings.Contains(r.stderr, "--delete-local") {
		t.Fatalf("n=%d %+v", n, r)
	}
	var out map[string]any
	json.Unmarshal([]byte(r.stdout), &out)
	if out["purge_id"] != "pg1" || out["room_id"] != "!r:example.org" || out["status"] != "complete" {
		t.Fatalf("out %v", out)
	}
	var body map[string]any
	json.Unmarshal([]byte(f.requests()[0].body), &body)
	ts, _ := body["purge_up_to_ts"].(float64)
	if d := int64(ts) - before; d < -5000 || d > 5000 || len(body) != 1 {
		t.Fatalf("body %v (want ts near %d)", body, before)
	}

	r = f.run(t, "", "rooms", "purge-history", "!r:example.org", "--event", "$ev1", "--delete-local", "--yes")
	if r.code != 0 || strings.TrimSpace(r.stdout) != "pg1" {
		t.Fatalf("by event: %+v", r)
	}
	r = f.run(t, "", "rooms", "purge-history", "!r:example.org", "--event", "$ev1", "--yes", "--json")
	if r.code != 0 || strings.Contains(r.stdout, "status") || !strings.Contains(r.stdout, `"purge_id": "pg1"`) {
		t.Fatalf("by event json: %+v", r)
	}
	reqs := f.requests()
	body = nil
	json.Unmarshal([]byte(reqs[len(reqs)-2].body), &body)
	if body["purge_up_to_event_id"] != "$ev1" || body["delete_local_events"] != true || len(body) != 2 {
		t.Fatalf("event body %v", body)
	}

	f.routes["GET /_synapse/admin/v1/purge_history_status/pg1"] = func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"status":"failed","error":"boom"}`)
	}
	// Like delete-status, reading a failed purge is not itself an error.
	r = f.run(t, "", "rooms", "purge-status", "pg1")
	if r.code != 0 || !strings.Contains(r.stdout, "failed") || !strings.Contains(r.stdout, "boom") {
		t.Fatalf("failed status: %+v", r)
	}
	r = f.run(t, "", "rooms", "purge-history", "!r:example.org", "--before", "2024-01-01", "--yes", "--wait")
	if r.code != exitError || !strings.Contains(r.stderr, "boom") || strings.Contains(r.stderr, "--delete-local") {
		t.Fatalf("failed wait: %+v", r)
	}

	f.on(route, 404, `{"errcode":"M_NOT_FOUND","error":"there is no event to be purged"}`)
	r = f.run(t, "", "rooms", "purge-history", "!r:example.org", "--before", "2024-01-01", "--yes")
	if r.code != exitNotFound || !strings.Contains(r.stderr, "nothing to purge") {
		t.Fatalf("nothing to purge: %+v", r)
	}
	r = f.run(t, "", "rooms", "purge-status", "gone")
	if r.code != exitNotFound {
		t.Fatalf("unknown purge: %+v", r)
	}

	sent := len(f.requests())
	for _, args := range [][]string{
		{"rooms", "purge-history", "!r:example.org", "--yes"},
		{"rooms", "purge-history", "!r:example.org", "--before", "1d", "--event", "$e", "--yes"},
		{"rooms", "purge-history", "!r:example.org", "--event", "ev", "--yes"},
		{"rooms", "purge-history", "!r:example.org", "--before", "1700000000", "--yes"},
		{"rooms", "purge-history", "!r:example.org", "--before", "soon", "--yes"},
		{"rooms", "purge-history", "#a:example.org", "--before", "1d", "--yes"},
		{"rooms", "purge-history", "!r:example.org", "--before", "1d", "--yes", "--wait", "--poll", "0s"},
		{"rooms", "purge-status"},
	} {
		if r := f.run(t, "", args...); r.code != exitUsage {
			t.Errorf("%v: %+v", args, r)
		}
	}
	if got := len(f.requests()); got != sent {
		t.Fatalf("%d requests from bad usage", got-sent)
	}
}

const capsJSON = `{"capabilities":{"m.room_versions":{"default":"10","available":{"9":"stable","10":"stable","11":"stable","12":"stable","org.matrix.msc9999":"unstable"}}}}`

func TestServerRoomVersions(t *testing.T) {
	f := newFake(t)
	f.on("GET /_matrix/client/v3/capabilities", 200, capsJSON)
	r := f.run(t, "", "server", "room-versions")
	if r.code != 0 {
		t.Fatalf("%+v", r)
	}
	lines := strings.Split(strings.TrimSpace(r.stdout), "\n")
	if len(lines) != 6 || !strings.HasPrefix(lines[1], "9 ") || !strings.Contains(lines[2], "yes") ||
		!strings.HasPrefix(lines[5], "org.matrix.msc9999") || !strings.Contains(lines[5], "unstable") {
		t.Fatalf("table:\n%s", r.stdout)
	}
	r = f.run(t, "", "server", "room-versions", "--json")
	if out := mustMap(t, r.stdout); out["default"] != "10" {
		t.Fatalf("json %+v", r)
	}
}

func TestRoomsUpgrade(t *testing.T) {
	f := newFake(t)
	f.on("GET /_matrix/client/v3/capabilities", 200, capsJSON)
	f.on("GET /_synapse/admin/v1/rooms/%21r:example.org", 200, `{"room_id":"!r:example.org","version":"9","creator":"@owner:example.org"}`)
	f.on("GET /_synapse/admin/v1/rooms/%21r:example.org/state", 200, `{"state":[{"type":"m.room.create","state_key":"","content":{}}]}`)
	f.on("POST /_matrix/client/v3/rooms/%21r:example.org/upgrade", 200, `{"replacement_room":"!new:example.org"}`)

	// Default version, plain text, no v12 warning below 12.
	r := f.run(t, "", "rooms", "upgrade", "!r:example.org", "--yes")
	if r.code != 0 || strings.TrimSpace(r.stdout) != "!new:example.org" || !strings.Contains(r.stderr, "from version 9 to 10") || strings.Contains(r.stderr, "warning") {
		t.Fatalf("%+v", r)
	}
	reqs := f.requests()
	body := mustMap(t, reqs[len(reqs)-1].body)
	if body["new_version"] != "10" || len(body) != 1 {
		t.Fatalf("body %v", body)
	}

	// Explicit version, creators, --make-admin, JSON.
	f.on("POST /_synapse/admin/v1/rooms/%21r:example.org/make_room_admin", 200, `{}`)
	f.on("POST /_matrix/client/v3/join/%21r:example.org", 200, `{"room_id":"!r:example.org"}`)
	n := len(f.requests())
	r = f.run(t, "", "rooms", "upgrade", "!r:example.org", "--to", "12", "--creators", "@a:example.org, @b:example.org", "--make-admin", "--yes", "--json")
	if r.code != 0 || strings.Contains(r.stderr, "warning") {
		t.Fatalf("%+v", r)
	}
	var out upgradeResult
	if err := json.Unmarshal([]byte(r.stdout), &out); err != nil {
		t.Fatal(err)
	}
	if out != (upgradeResult{"!r:example.org", "9", "12", "!new:example.org"}) {
		t.Fatalf("out %+v", out)
	}
	var paths []string
	for _, q := range f.requests()[n:] {
		paths = append(paths, q.method+" "+q.path)
	}
	want := []string{
		"GET /_matrix/client/v3/capabilities",
		"GET /_synapse/admin/v1/rooms/%21r:example.org",
		"GET /_synapse/admin/v1/rooms/%21r:example.org/state",
		"POST /_synapse/admin/v1/rooms/%21r:example.org/make_room_admin",
		"POST /_matrix/client/v3/join/%21r:example.org",
		"POST /_matrix/client/v3/rooms/%21r:example.org/upgrade",
	}
	if strings.Join(paths, "|") != strings.Join(want, "|") {
		t.Fatalf("requests:\n%s", strings.Join(paths, "\n"))
	}
	reqs = f.requests()
	body = mustMap(t, reqs[len(reqs)-1].body)
	if cr, _ := body["additional_creators"].([]any); body["new_version"] != "12" || len(cr) != 2 || cr[1] != "@b:example.org" {
		t.Fatalf("upgrade body %v", body)
	}

	// v12 without creators warns and names the old owner.
	r = f.run(t, "", "rooms", "upgrade", "!r:example.org", "--to", "12", "--yes")
	if r.code != 0 || !strings.Contains(r.stderr, "outranks @owner:example.org") {
		t.Fatalf("v12 warning %+v", r)
	}
	// Unstable version warns but goes ahead.
	r = f.run(t, "", "rooms", "upgrade", "!r:example.org", "--to", "org.matrix.msc9999", "--yes")
	if r.code != 0 || !strings.Contains(r.stderr, "marked unstable") {
		t.Fatalf("unstable %+v", r)
	}

	// Refusals that make no upgrade call.
	f.on("GET /_synapse/admin/v1/rooms/%21v11:example.org", 200, `{"room_id":"!v11:example.org","version":"11"}`)
	f.on("GET /_synapse/admin/v1/rooms/%21v11:example.org/state", 200, `{"state":[]}`)
	f.on("GET /_synapse/admin/v1/rooms/%21v10:example.org", 200, `{"room_id":"!v10:example.org","version":"10"}`)
	f.on("GET /_synapse/admin/v1/rooms/%21v10:example.org/state", 200, `{"state":[]}`)
	// Tombstone already in state, though the admin details lag behind.
	f.on("GET /_synapse/admin/v1/rooms/%21t:example.org", 200, `{"room_id":"!t:example.org","version":"9","tombstoned":false}`)
	f.on("GET /_synapse/admin/v1/rooms/%21t:example.org/state", 200, `{"state":[{"type":"m.room.tombstone","state_key":"","content":{"replacement_room":"!n:example.org"}}]}`)
	n = len(f.requests())
	for _, c := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"!r:example.org", "--to", "99"}, exitError, "supports 9, 10, 11, 12, org.matrix.msc9999"},
		{[]string{"!r:example.org", "--to", "9"}, exitError, "already room version 9"},
		{[]string{"!r:example.org", "--creators", "bob"}, exitUsage, "--creators"},
		{[]string{"!r:example.org", "--to", "11", "--creators", "@a:example.org"}, exitUsage, "needs room version 12"},
		{[]string{"!v11:example.org"}, exitError, "older than !v11:example.org's version 11; pass --to"},
		{[]string{"!v11:example.org", "--to", "9"}, exitError, "--allow-downgrade"},
		{[]string{"!v10:example.org"}, exitError, "already on the server default"},
		{[]string{"!t:example.org"}, exitError, "replacement is !n:example.org"},
	} {
		r := f.run(t, "", append([]string{"rooms", "upgrade", "--yes"}, c.args...)...)
		if r.code != c.code || !strings.Contains(r.stderr, c.want) {
			t.Errorf("%v: %+v", c.args, r)
		}
	}
	for _, q := range f.requests()[n:] {
		if strings.HasSuffix(q.path, "/upgrade") {
			t.Fatalf("upgrade sent on a refused run")
		}
	}

	// --allow-downgrade goes through.
	f.on("POST /_matrix/client/v3/rooms/%21v11:example.org/upgrade", 200, `{"replacement_room":"!down:example.org"}`)
	if r := f.run(t, "", "rooms", "upgrade", "!v11:example.org", "--to", "9", "--allow-downgrade", "--yes"); r.code != 0 || strings.TrimSpace(r.stdout) != "!down:example.org" {
		t.Fatalf("allow-downgrade %+v", r)
	}

	// Forbidden without --make-admin gets a hint; with it, a note about the leftover power.
	f.on("POST /_matrix/client/v3/rooms/%21r:example.org/upgrade", 403, `{"errcode":"M_FORBIDDEN","error":"not in room"}`)
	r = f.run(t, "", "rooms", "upgrade", "!r:example.org", "--yes")
	if r.code != exitError || !strings.Contains(r.stderr, "--make-admin can arrange") {
		t.Fatalf("forbidden %+v", r)
	}
	r = f.run(t, "", "rooms", "upgrade", "!r:example.org", "--make-admin", "--yes")
	if r.code != exitError || !strings.Contains(r.stderr, "now joined to !r:example.org with power level 100") {
		t.Fatalf("forbidden after make-admin %+v", r)
	}

	// Server text in errors is cleaned of control characters.
	f.on("POST /_matrix/client/v3/rooms/%21r:example.org/upgrade", 400, "{\"errcode\":\"M_UNKNOWN\",\"error\":\"bad\\u001b[31m\"}")
	r = f.run(t, "", "rooms", "upgrade", "!r:example.org", "--yes")
	if r.code != exitError || strings.ContainsRune(r.stderr, 0x1b) {
		t.Fatalf("escape not cleaned %q", r.stderr)
	}
}

func mustMap(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatalf("bad JSON %q: %v", s, err)
	}
	return m
}

package cli

import (
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestUsersSuspend(t *testing.T) {
	f := newFake(t)
	f.on("PUT /_synapse/admin/v1/suspend/@a:example.org", 200, `{"user_@a:example.org_suspended":true}`)
	r := f.run(t, "", "users", "suspend", "@a:example.org", "true")
	if r.code != 0 || !strings.Contains(r.stdout, "suspended: yes") || f.requests()[0].body != `{"suspend":true}` {
		t.Fatalf("%+v %+v", r, f.requests())
	}
	r = f.run(t, "", "users", "suspend", "@a:example.org", "false", "--json")
	if r.code != 0 || !strings.Contains(r.stdout, `"suspended": false`) || f.requests()[1].body != `{"suspend":false}` {
		t.Fatalf("%+v", r)
	}
}

func TestUsersRedact(t *testing.T) {
	f := newFake(t)
	if r := f.run(t, "", "users", "redact", "@s:example.org"); r.code != exitUsage || !strings.Contains(r.stderr, "--yes") {
		t.Fatalf("no --yes: %+v", r)
	}
	if r := f.run(t, "", "users", "redact", "@s:example.org", "--rooms", "#a:example.org", "--yes"); r.code != exitUsage {
		t.Fatalf("alias in --rooms: %+v", r)
	}
	if r := f.run(t, "", "users", "redact", "@s:example.org", "--since", "1d", "--until", "2d", "--yes"); r.code != exitUsage {
		t.Fatalf("since after until: %+v", r)
	}
	if len(f.requests()) != 0 {
		t.Fatalf("requests sent: %+v", f.requests())
	}

	f.on("POST /_synapse/admin/v1/user/@s:example.org/redact", 200, `{"redact_id":"rid1"}`)
	r := f.run(t, "", "users", "redact", "@s:example.org", "--yes", "--reason", "spam", "--rooms", "!a:example.org, !b:example.org", "--limit", "50", "--as-admin")
	if r.code != 0 || strings.TrimSpace(r.stdout) != "rid1" {
		t.Fatalf("%+v", r)
	}
	if b := f.requests()[0].body; b != `{"limit":50,"reason":"spam","rooms":["!a:example.org","!b:example.org"],"use_admin":true}` {
		t.Errorf("body = %s", b)
	}

	calls := 0
	f.routes["GET /_synapse/admin/v1/user/redact_status/rid1"] = func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls < 2 {
			io.WriteString(w, `{"status":"active","failed_redactions":{}}`)
			return
		}
		io.WriteString(w, `{"status":"complete","failed_redactions":{"$x":"too old"}}`)
	}
	f.on("GET /_synapse/admin/v1/server_version", 200, `{"server_version":"1.156.0"}`)
	if r := f.run(t, "", "users", "redact", "@s:example.org", "--yes", "--since", "2026-01-02"); r.code != exitUsage || !strings.Contains(r.stderr, "1.157") {
		t.Fatalf("old server: %+v", r)
	}
	f.on("GET /_synapse/admin/v1/server_version", 200, `{"server_version":"1.167.1"}`)
	r = f.run(t, "", "users", "redact", "@s:example.org", "--yes", "--wait", "--since", "2026-01-02")
	if r.code != exitError || !strings.Contains(r.stdout, "status: complete") || !strings.Contains(r.stdout, "$x: too old") ||
		!strings.Contains(r.stderr, "1 event(s) could not be redacted") || calls != 2 {
		t.Fatalf("wait: %+v calls %d", r, calls)
	}
	var redactBody string
	for _, q := range f.requests() {
		if q.method == "POST" && strings.HasSuffix(q.path, "/redact") {
			redactBody = q.body
		}
	}
	if b := redactBody; b != `{"after_ts":1767312000000,"rooms":[]}` {
		t.Errorf("since body = %s", b)
	}

	f.on("GET /_synapse/admin/v1/user/redact_status/rid2", 200, `{"status":"complete","failed_redactions":{}}`)
	r = f.run(t, "", "users", "redact-status", "rid2", "--json")
	if r.code != 0 || !strings.Contains(r.stdout, `"status": "complete"`) {
		t.Fatalf("status: %+v", r)
	}
	f.on("GET /_synapse/admin/v1/user/redact_status/rid3", 200, `{"status":"failed","error":"boom"}`)
	if r = f.run(t, "", "users", "redact-status", "rid3"); r.code != exitError || !strings.Contains(r.stdout, "boom") {
		t.Fatalf("failed: %+v", r)
	}
}

func TestUsersRatelimit(t *testing.T) {
	f := newFake(t)
	f.on("GET /_synapse/admin/v1/users/@a:example.org/override_ratelimit", 200, `{}`)
	if r := f.run(t, "", "users", "ratelimit", "@a:example.org"); r.code != 0 || !strings.Contains(r.stdout, "no override") {
		t.Fatalf("none: %+v", r)
	}
	if r := f.run(t, "", "users", "ratelimit", "@a:example.org", "--json"); r.code != 0 || !strings.Contains(r.stdout, `"override": null`) {
		t.Fatalf("none json: %+v", r)
	}
	f.on("POST /_synapse/admin/v1/users/@a:example.org/override_ratelimit", 200, `{"messages_per_second":5,"burst_count":10}`)
	r := f.run(t, "", "users", "set-ratelimit", "@a:example.org", "5", "10")
	if r.code != 0 || !strings.Contains(r.stdout, "5 messages/s, burst 10") {
		t.Fatalf("set: %+v", r)
	}
	reqs := f.requests()
	if b := reqs[len(reqs)-1].body; b != `{"messages_per_second":5,"burst_count":10}` {
		t.Errorf("body = %s", b)
	}
	for _, bad := range [][]string{{"-1", "0"}, {"x", "1"}, {"1"}} {
		if r := f.run(t, "", append([]string{"users", "set-ratelimit", "@a:example.org"}, bad...)...); r.code != exitUsage {
			t.Errorf("%v: %+v", bad, r)
		}
	}
	f.on("POST /_synapse/admin/v1/users/@a:example.org/override_ratelimit", 200, `{"messages_per_second":0,"burst_count":0}`)
	f.on("POST /_synapse/admin/v1/users/@a:example.org/override_ratelimit", 200, `{"messages_per_second":0,"burst_count":5}`)
	if r := f.run(t, "", "users", "set-ratelimit", "@a:example.org", "0", "5"); r.code != 0 || !strings.Contains(r.stdout, "not rate limited") {
		t.Fatalf("off: %+v", r)
	}
	f.on("DELETE /_synapse/admin/v1/users/@a:example.org/override_ratelimit", 200, `{}`)
	if r := f.run(t, "", "users", "clear-ratelimit", "@a:example.org"); r.code != 0 || !strings.Contains(r.stdout, "override removed") {
		t.Fatalf("clear: %+v", r)
	}
}

func TestUsersRegister(t *testing.T) {
	f := newFake(t)
	f.on("GET /_synapse/admin/v1/register", 200, `{"nonce":"abc"}`)
	f.on("POST /_synapse/admin/v1/register", 200, `{"user_id":"@pepper_roni:example.org","home_server":"example.org","access_token":"syt_new","device_id":"D1"}`)
	dir := t.TempDir()
	tokPath := filepath.Join(dir, "tok")
	env := map[string]string{"SYNAPSE_URL": f.srv.URL, "SYNAPSE_SHARED_SECRET": "s3cret"}

	r := runWith(t, env, "pizza\n", "users", "register", "pepper_roni", "--password-stdin", "--admin", "--token-out", tokPath)
	if r.code != 0 || !strings.Contains(r.stdout, "registered @pepper_roni:example.org (admin: yes)") || strings.Contains(r.stdout, "syt_new") {
		t.Fatalf("%+v", r)
	}
	reqs := f.requests()
	if len(reqs) != 2 || reqs[0].auth != "" || reqs[1].auth != "" {
		t.Fatalf("requests: %+v", reqs)
	}
	if !strings.Contains(reqs[1].body, `"mac":"661a58a264624690bd365d3b848e5790d88c8aaf"`) || strings.Contains(reqs[1].body, "inhibit_login") ||
		strings.Contains(reqs[1].body, "s3cret") {
		t.Errorf("body = %s", reqs[1].body)
	}
	b, err := os.ReadFile(tokPath)
	if err != nil || string(b) != "syt_new\n" {
		t.Fatalf("token file %q %v", b, err)
	}
	// Windows has no Unix permission bits; Go reports 0666 for any writable file there.
	if st, _ := os.Stat(tokPath); runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Errorf("token file mode %v", st.Mode())
	}
	// The token file must be new.
	if r := runWith(t, env, "pizza\n", "users", "register", "other", "--password-stdin", "--token-out", tokPath); r.code != exitError || len(f.requests()) != 2 {
		t.Fatalf("existing token file: %+v", r)
	}

	// Without --token-out the user is not logged in.
	secretFile := filepath.Join(dir, "secret")
	os.WriteFile(secretFile, []byte("s3cret\n"), 0o600)
	env2 := map[string]string{"SYNAPSE_URL": f.srv.URL, "SYNAPSE_SHARED_SECRET_FILE": secretFile}
	f.on("POST /_synapse/admin/v1/register", 200, `{"user_id":"@bot:example.org","home_server":"example.org"}`)
	r = runWith(t, env2, "pw\n", "users", "register", "bot", "--password-stdin", "--user-type", "bot", "--json")
	if r.code != 0 || !strings.Contains(r.stdout, `"user_id": "@bot:example.org"`) || strings.Contains(r.stdout, "token") {
		t.Fatalf("json: %+v", r)
	}
	reqs = f.requests()
	if body := reqs[len(reqs)-1].body; !strings.Contains(body, `"inhibit_login":true`) || !strings.Contains(body, `"user_type":"bot"`) {
		t.Errorf("body = %s", body)
	}

	f.on("POST /_synapse/admin/v1/register", 403, `{"errcode":"M_FORBIDDEN","error":"HMAC incorrect"}`)
	failTok := filepath.Join(dir, "fail-tok")
	r = runWith(t, env, "pizza\n", "users", "register", "x", "--password-stdin", "--token-out", failTok)
	if r.code != exitError || !strings.Contains(r.stderr, "HMAC incorrect") || strings.Contains(r.stderr, "s3cret") || strings.Contains(r.stderr, "pizza") {
		t.Fatalf("forbidden: %+v", r)
	}
	if _, err := os.Stat(failTok); !os.IsNotExist(err) {
		t.Errorf("token file left behind after a failed register: %v", err)
	}

	for _, c := range []struct {
		env  map[string]string
		args []string
		msg  string
	}{
		{env, []string{"@x:example.org", "--password-stdin"}, "localpart"},
		{env, []string{"x"}, "--password-stdin"},
		{map[string]string{"SYNAPSE_URL": f.srv.URL}, []string{"x", "--password-stdin"}, "SYNAPSE_SHARED_SECRET"},
		{map[string]string{"SYNAPSE_SHARED_SECRET": "s3cret"}, []string{"x", "--password-stdin"}, "SYNAPSE_URL"},
	} {
		r := runWith(t, c.env, "pw\n", append([]string{"users", "register"}, c.args...)...)
		if r.code == 0 || !strings.Contains(r.stderr, c.msg) {
			t.Errorf("%v: %+v", c.args, r)
		}
	}
}

func TestUsersMembershipsPushersAccountData(t *testing.T) {
	f := newFake(t)
	f.on("GET /_synapse/admin/v1/users/@a:example.org/memberships", 200, `{"memberships":{"!b:example.org":"leave","!a:example.org":"join"}}`)
	f.on("GET /_synapse/admin/v1/users/@a:example.org/pushers", 200, `{"pushers":[{"kind":"http","app_id":"org.example.app","device_display_name":"phone","enabled":true,"pushkey":"pk","data":{"url":"https://push.example.com/_matrix/push/v1/notify"}}],"total":1}`)
	f.on("GET /_synapse/admin/v1/users/@b:example.org/pushers", 200, `{"pushers":[],"total":0}`)
	f.on("GET /_synapse/admin/v1/users/@a:example.org/accountdata", 200, `{"account_data":{"global":{"m.direct":{}},"rooms":{}}}`)
	f.on("GET /_synapse/admin/v1/users/@b:example.org/accountdata", 200, `{"account_data":{}}`)

	r := f.run(t, "", "users", "memberships", "@a:example.org")
	if r.code != 0 || strings.Index(r.stdout, "!a:example.org") > strings.Index(r.stdout, "!b:example.org") || !strings.Contains(r.stdout, "leave") {
		t.Fatalf("memberships: %+v", r)
	}
	r = f.run(t, "", "users", "pushers", "@a:example.org")
	if r.code != 0 || !strings.Contains(r.stdout, "https://push.example.com/_matrix/push/v1/notify") || !strings.Contains(r.stdout, "org.example.app") {
		t.Fatalf("pushers: %+v", r)
	}
	if r = f.run(t, "", "users", "pushers", "@b:example.org", "--json"); r.code != 0 || strings.TrimSpace(r.stdout) != "[]" {
		t.Fatalf("empty pushers: %+v", r)
	}
	if r = f.run(t, "", "users", "account-data", "@a:example.org"); r.code != 0 || !strings.Contains(r.stdout, `"m.direct"`) {
		t.Fatalf("account data: %+v", r)
	}
	if r = f.run(t, "", "users", "account-data", "@b:example.org"); r.code != 0 || !strings.Contains(r.stdout, `"global": {}`) || !strings.Contains(r.stdout, `"rooms": {}`) {
		t.Fatalf("empty account data: %+v", r)
	}
}

func TestUsersDeviceCommands(t *testing.T) {
	f := newFake(t)
	f.on("POST /_synapse/admin/v2/users/@a:example.org/devices", 201, `{}`)
	f.on("POST /_synapse/admin/v2/users/@a:example.org/delete_devices", 200, `{}`)
	if r := f.run(t, "", "users", "create-device", "@a:example.org", "BRIDGE"); r.code != 0 || !strings.Contains(r.stdout, "has device BRIDGE") {
		t.Fatalf("create: %+v", r)
	}
	if r := f.run(t, "", "users", "delete-devices", "@a:example.org", "A", "B"); r.code != exitUsage || len(f.requests()) != 1 {
		t.Fatalf("no --yes: %+v", r)
	}
	if r := f.run(t, "", "users", "delete-devices", "@a:example.org"); r.code != exitUsage {
		t.Fatalf("no devices: %+v", r)
	}
	if r := f.run(t, "", "users", "delete-devices", "@a:example.org", "A", "B", "--yes"); r.code != 0 || !strings.Contains(r.stdout, "deleted 2 device(s)") {
		t.Fatalf("delete: %+v", r)
	}
	reqs := f.requests()
	if reqs[0].body != `{"device_id":"BRIDGE"}` || reqs[1].body != `{"devices":["A","B"]}` {
		t.Errorf("bodies: %q %q", reqs[0].body, reqs[1].body)
	}
}

func TestRoomsMessages(t *testing.T) {
	f := newFake(t)
	f.on("GET /_synapse/admin/v1/rooms/%21r:example.org/messages", 200, `{"chunk":[
		{"event_id":"$2","type":"m.room.message","sender":"@a:example.org","origin_server_ts":1767312000000,"content":{"body":"hi\u001b[31m there"}},
		{"event_id":"$1","type":"m.room.member","sender":"@a:example.org","origin_server_ts":1767311000000,"content":{"membership":"join"}}],
		"start":"s1","end":"t9"}`)
	r := f.run(t, "", "rooms", "messages", "!r:example.org", "--type", "m.room.message,m.room.member", "--limit", "2")
	if r.code != 0 || !strings.Contains(r.stdout, "hi [31m there") || !strings.Contains(r.stdout, "2026-01-02 00:00") || !strings.Contains(r.stderr, "--from t9") {
		t.Fatalf("%+v", r)
	}
	q, _ := url.ParseQuery(f.requests()[0].query)
	if q.Get("dir") != "b" || q.Get("limit") != "2" || q.Get("filter") != `{"types":["m.room.message","m.room.member"]}` || q.Has("from") {
		t.Errorf("query = %v", q)
	}
	r = f.run(t, "", "rooms", "messages", "!r:example.org", "--dir", "f", "--from", "t9", "--sender", "@a:example.org", "--json")
	if r.code != 0 || !strings.Contains(r.stdout, `"end": "t9"`) {
		t.Fatalf("json: %+v", r)
	}
	q, _ = url.ParseQuery(f.requests()[1].query)
	if q.Get("dir") != "f" || q.Get("from") != "t9" || q.Get("filter") != `{"senders":["@a:example.org"]}` {
		t.Errorf("query = %v", q)
	}
	for _, bad := range [][]string{{"#alias:example.org"}, {"!r:example.org", "--dir", "x"}, {"!r:example.org", "--limit", "0"}} {
		if r := f.run(t, "", append([]string{"rooms", "messages"}, bad...)...); r.code != exitUsage {
			t.Errorf("%v: %+v", bad, r)
		}
	}
}

func TestRegisterNoTokenIssued(t *testing.T) {
	f := newFake(t)
	f.on("GET /_synapse/admin/v1/register", 200, `{"nonce":"abc"}`)
	f.on("POST /_synapse/admin/v1/register", 200, `{"user_id":"@p:example.org","home_server":"example.org"}`)
	tok := filepath.Join(t.TempDir(), "tok")
	r := runWith(t, map[string]string{"SYNAPSE_URL": f.srv.URL, "SYNAPSE_SHARED_SECRET": "k"}, "pw\n", "users", "register", "p", "--password-stdin", "--token-out", tok)
	if r.code != exitError || !strings.Contains(r.stderr, "no access token") {
		t.Fatalf("%+v", r)
	}
	if _, err := os.Stat(tok); !os.IsNotExist(err) {
		t.Errorf("empty token file left: %v", err)
	}
	// A bad invocation never creates the file.
	r = runWith(t, map[string]string{"SYNAPSE_URL": f.srv.URL}, "pw\n", "users", "register", "p", "--password-stdin", "--token-out", tok)
	if r.code != exitError {
		t.Fatalf("no secret: %+v", r)
	}
	if _, err := os.Stat(tok); !os.IsNotExist(err) {
		t.Errorf("token file created before the checks: %v", err)
	}
}

func TestVersionAtLeast(t *testing.T) {
	for v, want := range map[string]bool{"1.157.0": true, "1.167.1": true, "1.156.9": false, "1.157.0rc1": true, "2.0.0": true, "1.99.0": false, "": false, "x.y": false} {
		if got := versionAtLeast(v, 1, 157); got != want {
			t.Errorf("%q: %v", v, got)
		}
	}
}

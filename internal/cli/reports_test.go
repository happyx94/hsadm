package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestReportsList(t *testing.T) {
	f := newFake(t)
	f.on("GET /_synapse/admin/v1/event_reports", 200, `{"event_reports":[
	 {"id":7,"received_ts":1700000000000,"room_id":"!r:x","name":"Lobby","canonical_alias":"#lobby:x",
	  "event_id":"$e","user_id":"@alice:x","sender":"@bad:x","reason":"spam\nnow","score":-100},
	 {"id":6,"received_ts":1690000000000,"room_id":"!q:x","name":null,"canonical_alias":null,
	  "event_id":"$f","user_id":"@bob:x","sender":null,"reason":null,"score":null}],"total":2}`)
	r := f.run(t, "", "reports", "list", "--sender", "@bad:x", "--room", "!r", "--reporter", "alice", "--dir", "f", "--limit", "5")
	if r.code != 0 {
		t.Fatalf("%+v", r)
	}
	q := f.requests()[0].query
	for _, want := range []string{"event_sender_user_id=%40bad%3Ax", "room_id=%21r", "user_id=alice", "dir=f", "limit=5"} {
		if !strings.Contains(q, want) {
			t.Errorf("query %q missing %s", q, want)
		}
	}
	lines := strings.Split(strings.TrimSpace(r.stdout), "\n")
	if len(lines) != 3 || !strings.Contains(lines[1], "#lobby:x") || !strings.Contains(lines[1], "-100") ||
		!strings.Contains(lines[1], "spam now") || !strings.Contains(lines[2], "!q:x") {
		t.Errorf("table:\n%s", r.stdout)
	}

	r = f.run(t, "", "reports", "list", "--json")
	var got []map[string]any
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil || len(got) != 2 || got[0]["reason"] != "spam\nnow" || got[1]["score"] != nil {
		t.Errorf("json: %v %s", err, r.stdout)
	}

	n := len(f.requests())
	r = f.run(t, "", "reports", "list", "--limit", "1")
	if r.code != 0 || len(strings.Split(strings.TrimSpace(r.stdout), "\n")) != 2 || len(f.requests()) != n+1 {
		t.Errorf("--limit 1: %+v", r)
	}
	if q := f.requests()[n].query; !strings.Contains(q, "limit=1") {
		t.Errorf("--limit 1 query = %s", q)
	}
	if r := f.run(t, "", "reports", "list", "--dir", "x"); r.code != exitUsage {
		t.Errorf("bad --dir: %+v", r)
	}
	if r := f.run(t, "", "reports", "list", "--limit", "-1"); r.code != exitUsage {
		t.Errorf("bad --limit: %+v", r)
	}
}

func TestReportsShowDelete(t *testing.T) {
	f := newFake(t)
	f.on("GET /_synapse/admin/v1/event_reports/7", 200, `{"id":7,"received_ts":1700000000000,"room_id":"!r:x",
	 "name":"Lob\u001b[31mby\u202e","canonical_alias":null,"event_id":"$e","user_id":"@alice:x","sender":"@bad:x","reason":"spam","score":-50,
	 "event_json":{"type":"m.room.message","origin_server_ts":1699999999000,"content":{"body":"buy\u001b[31m now"}}}`)
	f.on("DELETE /_synapse/admin/v1/event_reports/7", 200, `{}`)
	r := f.run(t, "", "reports", "show", "7")
	if r.code != 0 || !strings.Contains(r.stdout, "m.room.message") || !strings.Contains(r.stdout, "@bad:x") ||
		!strings.Contains(r.stdout, "-50") || strings.ContainsAny(r.stdout, "\x1b\u202e") || !strings.Contains(r.stdout, "Lob [31mby") {
		t.Errorf("show: %+v", r)
	}
	r = f.run(t, "", "reports", "show", "7", "--json")
	var d map[string]any
	if err := json.Unmarshal([]byte(r.stdout), &d); err != nil || d["event_json"] == nil || d["id"] != float64(7) {
		t.Errorf("show json: %v %s", err, r.stdout)
	}
	if r := f.run(t, "", "reports", "show", "abc"); r.code != exitUsage {
		t.Errorf("bad id: %+v", r)
	}
	f.on("GET /_synapse/admin/v1/event_reports/8", 404, `{"errcode":"M_NOT_FOUND","error":"Event report not found"}`)
	if r := f.run(t, "", "reports", "show", "8"); r.code != exitNotFound || !strings.Contains(r.stderr, "purged") {
		t.Errorf("missing: %+v", r)
	}
	n := len(f.requests())
	if r := f.run(t, "", "reports", "delete", "7"); r.code != exitUsage || len(f.requests()) != n {
		t.Errorf("delete without --yes: %+v", r)
	}
	r = f.run(t, "", "reports", "delete", "7", "--yes")
	if r.code != 0 || !strings.Contains(r.stdout, "deleted event report 7") {
		t.Errorf("delete: %+v", r)
	}
	if last := f.requests()[len(f.requests())-1]; last.method != "DELETE" || last.path != "/_synapse/admin/v1/event_reports/7" {
		t.Errorf("delete request: %+v", last)
	}
}

func TestReportsUsers(t *testing.T) {
	f := newFake(t)
	f.on("GET /_synapse/admin/v1/user_reports", 200, `{"user_reports":[{"id":3,"received_ts":1700000000000,
	 "target_user_id":"@bad:x","user_id":"@alice:x","reason":"spam bot"}],"total":1}`)
	f.on("GET /_synapse/admin/v1/user_reports/3", 200, `{"id":3,"received_ts":1700000000000,
	 "target_user_id":"@bad:x","user_id":"@alice:x","reason":"spam bot"}`)
	f.on("DELETE /_synapse/admin/v1/user_reports/3", 200, `{}`)
	r := f.run(t, "", "reports", "users", "--target", "@bad", "--reporter", "alice")
	if r.code != 0 || !strings.Contains(r.stdout, "@bad:x") || !strings.Contains(r.stdout, "spam bot") {
		t.Errorf("users: %+v", r)
	}
	q := f.requests()[0].query
	if !strings.Contains(q, "target_user_id=%40bad") || !strings.Contains(q, "user_id=alice") {
		t.Errorf("query = %s", q)
	}
	if r := f.run(t, "", "reports", "user-show", "3"); r.code != 0 || !strings.Contains(r.stdout, "target:") {
		t.Errorf("user-show: %+v", r)
	}
	if r := f.run(t, "", "reports", "user-delete", "3"); r.code != exitUsage {
		t.Errorf("user-delete without --yes: %+v", r)
	}
	if r := f.run(t, "", "reports", "user-delete", "3", "--yes"); r.code != 0 || !strings.Contains(r.stdout, "deleted user report 3") {
		t.Errorf("user-delete: %+v", r)
	}

	// An older server without the endpoint gets a hint.
	old := newFake(t)
	old.on("GET /_synapse/admin/v1/user_reports", 404, `{"errcode":"M_UNRECOGNIZED","error":"Unrecognized request"}`)
	old.on("GET /_synapse/admin/v1/user_reports/3", 404, `{"errcode":"M_UNRECOGNIZED","error":"Unrecognized request"}`)
	for _, args := range [][]string{{"reports", "users"}, {"reports", "user-show", "3"}} {
		if r := old.run(t, "", args...); r.code != exitError || !strings.Contains(r.stderr, "1.152") {
			t.Errorf("old server %v: %+v", args, r)
		}
	}
}

func TestRoomsJoinAndMakeAdmin(t *testing.T) {
	f := newFake(t)
	f.on("POST /_matrix/client/v3/join/%23lobby:x", 200, `{"room_id":"!r:x"}`)
	f.on("POST /_synapse/admin/v1/join/%21r:x", 200, `{"room_id":"!r:x"}`)
	f.on("POST /_synapse/admin/v1/rooms/%21r:x/make_room_admin", 200, `{}`)
	f.on("POST /_matrix/client/v3/join/%21priv:x", 403, `{"errcode":"M_FORBIDDEN","error":"You are not invited to this room."}`)

	r := f.run(t, "", "rooms", "join", "#lobby:x", "--via", "x, y")
	if r.code != 0 || !strings.Contains(r.stdout, "!r:x") {
		t.Fatalf("join self: %+v", r)
	}
	if q := f.requests()[0].query; q != "via=x&via=y" {
		t.Errorf("via query = %q", q)
	}
	r = f.run(t, "", "rooms", "join", "!r:x", "--user", "@bob:x", "--json")
	var out map[string]any
	if err := json.Unmarshal([]byte(r.stdout), &out); r.code != 0 || err != nil || out["room_id"] != "!r:x" || out["user_id"] != "@bob:x" {
		t.Errorf("join user: %+v %v", r, err)
	}
	if body := f.requests()[1].body; !strings.Contains(body, `"user_id":"@bob:x"`) {
		t.Errorf("join body = %s", body)
	}
	if r := f.run(t, "", "rooms", "join", "!r:x", "--user", "@bob:x", "--via", "x,y"); r.code != 0 {
		t.Errorf("--via with --user: %+v", r)
	}
	if q := f.requests()[2].query; q != "server_name=x&server_name=y" {
		t.Errorf("server_name query = %q", q)
	}
	if r := f.run(t, "", "rooms", "join", "lobby"); r.code != exitUsage {
		t.Errorf("bare name: %+v", r)
	}
	if r := f.run(t, "", "rooms", "join", "!priv:x"); r.code != exitError || !strings.Contains(r.stderr, "make-admin") {
		t.Errorf("forbidden hint: %+v", r)
	}

	r = f.run(t, "", "rooms", "make-admin", "!r:x")
	if r.code != 0 || !strings.Contains(r.stdout, "token's user") {
		t.Errorf("make-admin self: %+v", r)
	}
	reqs := f.requests()
	if body := reqs[len(reqs)-1].body; body != "{}" {
		t.Errorf("make-admin self body = %s", body)
	}
	if r := f.run(t, "", "rooms", "make-admin", "!r:x", "--user", "@bob:x"); r.code != 0 {
		t.Errorf("make-admin user: %+v", r)
	}
	reqs = f.requests()
	if body := reqs[len(reqs)-1].body; body != `{"user_id":"@bob:x"}` {
		t.Errorf("make-admin user body = %s", body)
	}
}

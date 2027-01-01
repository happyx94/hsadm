package cli

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func TestStatsMedia(t *testing.T) {
	f := newFake(t)
	f.routes["GET /_synapse/admin/v1/statistics/users/media"] = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("from") == "" {
			w.Write([]byte(`{"users":[{"user_id":"@big:example.org","displayname":"Big","media_count":3,"media_length":3145728}],"next_token":1,"total":2}`))
			return
		}
		w.Write([]byte(`{"users":[{"user_id":"@small:example.org","media_count":1,"media_length":10}],"total":2}`))
	}
	r := f.run(t, "", "stats", "media")
	if r.code != 0 || !strings.Contains(r.stdout, "@big:example.org") || !strings.Contains(r.stdout, "3.0 MiB") ||
		!strings.Contains(r.stdout, "@small:example.org") {
		t.Fatalf("%+v", r)
	}
	q, _ := url.ParseQuery(f.requests()[0].query)
	if q.Get("order_by") != "media_length" || q.Get("dir") != "b" || q.Get("limit") != "20" {
		t.Errorf("query = %v", q)
	}
	if q, _ := url.ParseQuery(f.requests()[1].query); q.Get("from") != "1" {
		t.Errorf("second page query = %v", q)
	}

	r = f.run(t, "", "stats", "media", "--limit", "1", "--order-by", "user_id", "--since", "1700000000000", "--until", "1700000001000", "--search", "bi", "--json")
	if r.code != 0 || !strings.Contains(r.stdout, `"user_id": "@big:example.org"`) || strings.Contains(r.stdout, "@small") {
		t.Fatalf("%+v", r)
	}
	q, _ = url.ParseQuery(f.requests()[2].query)
	if q.Get("order_by") != "user_id" || q.Has("dir") || q.Get("from_ts") != "1700000000000" ||
		q.Get("until_ts") != "1700000001000" || q.Get("search_term") != "bi" || q.Get("limit") != "1" {
		t.Errorf("query = %v", q)
	}
	if len(f.requests()) != 3 {
		t.Errorf("--limit 1 should stop after one page, got %d requests", len(f.requests()))
	}

	for _, bad := range [][]string{
		{"--order-by", "size"},
		{"--dir", "up"},
		{"--limit", "-1"},
		{"--since", "nope"},
		{"--since", "1700000001000", "--until", "1700000000000"},
		{"extra"},
	} {
		if r := f.run(t, "", append([]string{"stats", "media"}, bad...)...); r.code != exitUsage {
			t.Errorf("%v: %+v", bad, r)
		}
	}
}

func TestStatsRooms(t *testing.T) {
	f := newFake(t)
	f.on("GET /_synapse/admin/v1/statistics/database/rooms", 200,
		`{"rooms":[{"room_id":"!a:example.org","estimated_size":2048},{"room_id":"!b:example.org","estimated_size":100}]}`)
	r := f.run(t, "", "stats", "rooms")
	if r.code != 0 || !strings.Contains(r.stdout, "!a:example.org") || !strings.Contains(r.stdout, "2.0 KiB") {
		t.Fatalf("%+v", r)
	}

	f = newFake(t)
	f.on("GET /_synapse/admin/v1/statistics/database/rooms", 400, `{"errcode":"M_UNKNOWN","error":"Endpoint requires using PostgreSQL"}`)
	r = f.run(t, "", "stats", "rooms")
	if r.code != exitError || !strings.Contains(r.stderr, "SQLite servers don't have them") {
		t.Fatalf("%+v", r)
	}
	f.on("GET /_synapse/admin/v1/statistics/database/rooms", 200, `{"rooms":[]}`)
	if r := f.run(t, "", "stats", "rooms", "--json"); r.code != 0 || strings.TrimSpace(r.stdout) != "[]" {
		t.Fatalf("empty: %+v", r)
	}
}

func TestRoomsExtremities(t *testing.T) {
	f := newFake(t)
	f.on("GET /_synapse/admin/v1/rooms/%21r:example.org/forward_extremities", 200,
		`{"count":2,"results":[{"event_id":"$e1","state_group":7,"depth":12,"received_ts":1700000000000},{"event_id":"$e2","state_group":8,"depth":12,"received_ts":1700000001000}]}`)
	r := f.run(t, "", "rooms", "extremities", "!r:example.org")
	if r.code != 0 || !strings.Contains(r.stdout, "$e1") || !strings.Contains(r.stdout, "2 forward extremities") {
		t.Fatalf("%+v", r)
	}
	r = f.run(t, "", "rooms", "extremities", "!r:example.org", "--json")
	if r.code != 0 || !strings.Contains(r.stdout, `"event_id": "$e2"`) || strings.Contains(r.stdout, "forward extremities") {
		t.Fatalf("%+v", r)
	}
	if r := f.run(t, "", "rooms", "extremities", "r:example.org"); r.code != exitUsage {
		t.Fatalf("bad room: %+v", r)
	}

	f.on("DELETE /_synapse/admin/v1/rooms/%21r:example.org/forward_extremities", 200, `{"deleted":1}`)
	n := len(f.requests())
	if r := f.run(t, "", "rooms", "delete-extremities", "!r:example.org"); r.code != exitUsage || len(f.requests()) != n {
		t.Fatalf("without --yes: %+v", r)
	}
	r = f.run(t, "", "rooms", "delete-extremities", "!r:example.org", "--yes")
	if r.code != 0 || !strings.Contains(r.stdout, "deleted 1 forward extremities") {
		t.Fatalf("%+v", r)
	}
	if got := f.requests()[n]; got.method != "DELETE" {
		t.Errorf("request = %+v", got)
	}
}

func TestUsersFind(t *testing.T) {
	f := newFake(t)
	f.on("GET /_synapse/admin/v1/threepid/email/users/alice@example.org", 200, `{"user_id":"@alice:example.org"}`)
	r := f.run(t, "", "users", "find", "--email", "Alice@Example.org")
	if r.code != 0 || strings.TrimSpace(r.stdout) != "@alice:example.org" {
		t.Fatalf("%+v %+v", r, f.requests())
	}
	f.on("GET /_synapse/admin/v1/threepid/msisdn/users/15551234567", 200, `{"user_id":"@bob:example.org"}`)
	r = f.run(t, "", "users", "find", "--msisdn", "+1 (555) 123-4567", "--json")
	if r.code != 0 || !strings.Contains(r.stdout, `"user_id": "@bob:example.org"`) || !strings.Contains(r.stdout, `"medium": "msisdn"`) {
		t.Fatalf("%+v", r)
	}
	f.on("GET /_synapse/admin/v1/auth_providers/oidc-x/users/a%2Fb", 200, `{"user_id":"@carol:example.org"}`)
	r = f.run(t, "", "users", "find", "--provider", "oidc-x", "--external-id", "a/b")
	if r.code != 0 || strings.TrimSpace(r.stdout) != "@carol:example.org" {
		t.Fatalf("%+v %+v", r, f.requests())
	}
	// No match is exit 3, like every other not found.
	f.on("GET /_synapse/admin/v1/threepid/email/users/nobody@example.org", 404, `{"errcode":"M_NOT_FOUND","error":"User not found"}`)
	if r := f.run(t, "", "users", "find", "--email", "nobody@example.org"); r.code != exitNotFound {
		t.Fatalf("not found: %+v", r)
	}
	n := len(f.requests())
	for _, bad := range [][]string{
		{},
		{"--email", "a@b.org", "--msisdn", "1555"},
		{"--provider", "oidc-x"},
		{"--external-id", "x"},
		{"@alice:example.org"},
		{"--msisdn", "+1 555 CALL"},
		{"--msisdn", "+"},
	} {
		if r := f.run(t, "", append([]string{"users", "find"}, bad...)...); r.code != exitUsage {
			t.Errorf("%v: %+v", bad, r)
		}
	}
	if len(f.requests()) != n {
		t.Errorf("usage errors reached the server")
	}
}

func TestUsersDeleteMedia(t *testing.T) {
	f := newFake(t)
	left, next := 250, 0
	f.routes["DELETE /_synapse/admin/v1/users/@spam:example.org/media"] = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		n := 100
		if l := r.URL.Query().Get("limit"); l != "" {
			n, _ = strconv.Atoi(l)
		}
		if n > left {
			n = left
		}
		left -= n
		ids := make([]string, n)
		for i := range ids {
			next++
			ids[i] = `"m` + strconv.Itoa(next) + `"`
		}
		w.Write([]byte(`{"deleted_media":[` + strings.Join(ids, ",") + `],"total":` + strconv.Itoa(n) + `}`))
	}
	if r := f.run(t, "", "users", "delete-media", "@spam:example.org"); r.code != exitUsage || len(f.requests()) != 0 {
		t.Fatalf("without --yes: %+v", r)
	}
	r := f.run(t, "", "users", "delete-media", "@spam:example.org", "--yes", "--limit", "120")
	if r.code != 0 || !strings.Contains(r.stdout, "deleted 120 files") {
		t.Fatalf("%+v", r)
	}
	reqs := f.requests()
	if len(reqs) != 2 || !strings.Contains(reqs[0].query, "limit=100") || !strings.Contains(reqs[1].query, "limit=20") {
		t.Fatalf("requests = %+v", reqs)
	}
	r = f.run(t, "", "users", "delete-media", "@spam:example.org", "--yes", "--all", "--order-by", "media_length", "--dir", "b", "--json")
	if r.code != 0 || !strings.Contains(r.stdout, `"total": 130`) || left != 0 {
		t.Fatalf("%+v left=%d", r, left)
	}
	reqs = f.requests()[2:]
	// 100, 30, then one call that finds nothing.
	if len(reqs) != 3 || !strings.Contains(reqs[0].query, "order_by=media_length") || !strings.Contains(reqs[0].query, "dir=b") {
		t.Fatalf("requests = %+v", reqs)
	}
	n := len(f.requests())
	for _, bad := range [][]string{
		{"@spam:example.org", "--yes", "--limit", "0"},
		{"@spam:example.org", "--yes", "--all", "--limit", "5"},
		{"@spam:example.org", "--yes", "--dir", "up"},
		{"--yes"},
		{"spam", "--yes"},
		{"@spam:example.org", "--yes", "--order-by", "size"},
	} {
		if r := f.run(t, "", append([]string{"users", "delete-media"}, bad...)...); r.code != exitUsage {
			t.Errorf("%v: %+v", bad, r)
		}
	}
	if len(f.requests()) != n {
		t.Errorf("usage errors reached the server")
	}

	g := newFake(t)
	calls := 0
	g.routes["DELETE /_synapse/admin/v1/users/@spam:example.org/media"] = func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		if calls == 1 {
			w.Write([]byte(`{"deleted_media":["a","b"],"total":2}`))
			return
		}
		w.WriteHeader(500)
		w.Write([]byte(`{"errcode":"M_UNKNOWN","error":"boom"}`))
	}
	r = g.run(t, "", "users", "delete-media", "@spam:example.org", "--yes", "--all")
	if r.code != exitError || !strings.Contains(r.stderr, "2 deleted before it") {
		t.Fatalf("%+v", r)
	}

	// A server that keeps naming the same files must not loop forever.
	h := newFake(t)
	h.on("DELETE /_synapse/admin/v1/users/@spam:example.org/media", 200, `{"deleted_media":["a"],"total":1}`)
	r = h.run(t, "", "users", "delete-media", "@spam:example.org", "--yes", "--all")
	if r.code != 0 || !strings.Contains(r.stdout, "deleted 1 files") || len(h.requests()) != 2 {
		t.Fatalf("%+v requests=%d", r, len(h.requests()))
	}
}

func TestServerTasks(t *testing.T) {
	f := newFake(t)
	f.on("GET /_synapse/admin/v1/scheduled_tasks", 200,
		`{"scheduled_tasks":[{"id":"t1","action":"shutdown_and_purge_room","status":"complete","timestamp_ms":1700000000000,"resource_id":"!r:example.org","result":null,"error":null}]}`)
	r := f.run(t, "", "server", "tasks", "--action", "shutdown_and_purge_room,redact_all_events", "--status", "complete", "--resource", "!r:example.org", "--before", "1700000005000")
	if r.code != 0 || !strings.Contains(r.stdout, "t1") || !strings.Contains(r.stdout, "shutdown_and_purge_room") {
		t.Fatalf("%+v", r)
	}
	q, _ := url.ParseQuery(f.requests()[0].query)
	if len(q["action_name"]) != 2 || q.Get("job_status") != "complete" || q.Get("resource_id") != "!r:example.org" || q.Get("max_timestamp") != "1700000005000" {
		t.Errorf("query = %v", q)
	}
	if r := f.run(t, "", "server", "tasks", "--json"); r.code != 0 || !strings.Contains(r.stdout, `"id": "t1"`) {
		t.Fatalf("%+v", r)
	}
	if r := f.run(t, "", "server", "tasks", "--status", "done"); r.code != exitUsage {
		t.Fatalf("bad status: %+v", r)
	}
	f.on("GET /_synapse/admin/v1/scheduled_tasks", 200, `{"scheduled_tasks":[]}`)
	if r := f.run(t, "", "server", "tasks", "--json"); r.code != 0 || strings.TrimSpace(r.stdout) != "[]" {
		t.Fatalf("empty: %+v", r)
	}
}

func TestUsersAvailable(t *testing.T) {
	route := "GET /_synapse/admin/v1/username_available"
	available := func(f *fake) {
		f.routes[route] = func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"available":true}`))
		}
	}
	taken := func(f *fake) {
		f.routes[route] = func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(400)
			w.Write([]byte(`{"errcode":"M_USER_IN_USE","error":"User ID already in use"}`))
		}
	}
	invalid := func(f *fake) {
		f.routes[route] = func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(400)
			w.Write([]byte(`{"errcode":"M_INVALID_USERNAME","error":"Invalid username"}`))
		}
	}

	f := newFake(t)
	available(f)
	r := f.run(t, "", "users", "available", "bob")
	if r.code != 0 || strings.TrimSpace(r.stdout) != "available" {
		t.Fatalf("available: %+v", r)
	}
	q, _ := url.ParseQuery(f.requests()[0].query)
	if q.Get("username") != "bob" {
		t.Fatalf("query = %q", f.requests()[0].query)
	}

	f = newFake(t)
	available(f)
	r = f.run(t, "", "users", "available", "bob", "--json")
	if r.code != 0 || !strings.Contains(r.stdout, `"username": "bob"`) || !strings.Contains(r.stdout, `"available": true`) {
		t.Fatalf("json available: %+v", r)
	}

	f = newFake(t)
	taken(f)
	r = f.run(t, "", "users", "available", "taken")
	if r.code != exitNotFound || strings.TrimSpace(r.stdout) != "taken" {
		t.Fatalf("taken: %+v", r)
	}

	f = newFake(t)
	taken(f)
	r = f.run(t, "", "users", "available", "taken", "--json")
	if r.code != exitNotFound || !strings.Contains(r.stdout, `"username": "taken"`) || !strings.Contains(r.stdout, `"available": false`) {
		t.Fatalf("json taken: %+v", r)
	}

	f = newFake(t)
	invalid(f)
	if r := f.run(t, "", "users", "available", "BAD NAME"); r.code != exitError {
		t.Fatalf("invalid: %+v", r)
	}

	f = newFake(t)
	available(f)
	if r := f.run(t, "", "users", "available", "@bob:example.org"); r.code != exitUsage {
		t.Fatalf("user ID: %+v", r)
	}
	if len(f.requests()) != 0 {
		t.Fatalf("usage error reached the server: %+v", f.requests())
	}
}

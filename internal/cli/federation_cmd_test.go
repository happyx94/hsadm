package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

const fedDestinations = `{"destinations":[
 {"destination":"good.example","retry_last_ts":0,"retry_interval":0,"failure_ts":null,"last_successful_stream_ordering":42},
 {"destination":"bad.example:8448","retry_last_ts":1700000000000,"retry_interval":600000,"failure_ts":1699990000000,"last_successful_stream_ordering":null}
],"total":2}`

func TestFederationList(t *testing.T) {
	f := newFake(t)
	f.on("GET /_synapse/admin/v1/federation/destinations", 200, fedDestinations)
	r := f.run(t, "", "federation", "destinations", "list", "--search", "exa", "--order-by", "failure_ts", "--dir", "b", "--limit", "5")
	if r.code != 0 {
		t.Fatalf("%+v", r)
	}
	q := f.requests()[0].query
	for _, want := range []string{"destination=exa", "order_by=failure_ts", "dir=b", "limit=5"} {
		if !strings.Contains(q, want) {
			t.Errorf("query %q missing %s", q, want)
		}
	}
	lines := strings.Split(strings.TrimSpace(r.stdout), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "DESTINATION") || !strings.Contains(lines[1], "good.example") ||
		!strings.Contains(lines[1], "42") || !strings.Contains(lines[2], "2023-11-14 22:13") || !strings.Contains(lines[2], "2023-11-14 22:23") {
		t.Errorf("table:\n%s", r.stdout)
	}

	r = f.run(t, "", "federation", "destinations", "list", "--json")
	var got []map[string]any
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil || len(got) != 2 ||
		got[0]["last_successful_stream_ordering"] != float64(42) || got[0]["failure_ts"] != nil || got[1]["retry_interval"] != float64(600000) {
		t.Errorf("json: %v %s", err, r.stdout)
	}

	// --failing sorts by retry_last_ts and the first healthy row ends the walk.
	f.on("GET /_synapse/admin/v1/federation/destinations", 200, `{"destinations":[
	 {"destination":"bad.example","retry_last_ts":5,"retry_interval":1,"failure_ts":5,"last_successful_stream_ordering":null},
	 {"destination":"good.example","retry_last_ts":0,"retry_interval":0,"failure_ts":null,"last_successful_stream_ordering":1}
	],"total":300,"next_token":"100"}`)
	n := len(f.requests())
	r = f.run(t, "", "federation", "destinations", "list", "--failing", "--json")
	got = nil
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil || len(got) != 1 || len(f.requests()) != n+1 {
		t.Errorf("--failing sorted: %v %s, %d requests", err, r.stdout, len(f.requests())-n)
	}
	if q := f.requests()[n].query; !strings.Contains(q, "limit=100") ||
		!strings.Contains(q, "order_by=retry_last_ts") || !strings.Contains(q, "dir=b") {
		t.Errorf("--failing query = %s", q)
	}
	// With an explicit order every page is filtered.
	r = f.run(t, "", "federation", "destinations", "list", "--failing", "--order-by", "destination", "--limit", "1")
	if q := f.requests()[len(f.requests())-1].query; strings.Contains(q, "retry_last_ts") {
		t.Errorf("--failing with --order-by query = %s", q)
	}

	if r := f.run(t, "", "federation", "destinations", "list", "--dir", "x"); r.code != exitUsage {
		t.Errorf("bad --dir: %+v", r)
	}
	if r := f.run(t, "", "federation", "destinations", "list", "extra"); r.code != exitUsage {
		t.Errorf("extra arg: %+v", r)
	}
}

func TestFederationEmptyListIsJSONArray(t *testing.T) {
	f := newFake(t)
	f.on("GET /_synapse/admin/v1/federation/destinations", 200, `{"destinations":[],"total":0}`)
	f.on("GET /_synapse/admin/v1/federation/destinations/x.example/rooms", 200, `{"rooms":[],"total":0}`)
	for _, args := range [][]string{{"federation", "destinations", "list", "--json"}, {"federation", "destinations", "rooms", "x.example", "--json"}} {
		if r := f.run(t, "", args...); r.code != 0 || strings.TrimSpace(r.stdout) != "[]" {
			t.Errorf("%v: %+v", args, r)
		}
	}
}

func TestFederationGet(t *testing.T) {
	f := newFake(t)
	f.on("GET /_synapse/admin/v1/federation/destinations/bad.example:8448", 200,
		`{"destination":"bad.example:8448","retry_last_ts":1700000000000,"retry_interval":600000,"failure_ts":1699990000000,"last_successful_stream_ordering":null}`)
	f.on("GET /_synapse/admin/v1/federation/destinations/good.example", 200,
		`{"destination":"good.example","retry_last_ts":0,"retry_interval":0,"failure_ts":null,"last_successful_stream_ordering":7}`)
	f.on("GET /_synapse/admin/v1/federation/destinations/never.example", 404, `{"errcode":"M_NOT_FOUND","error":"Unknown destination"}`)

	r := f.run(t, "", "federation", "destinations", "get", "bad.example:8448")
	for _, want := range []string{"failing: yes", "10m0s", "next try: 2023-11-14 22:23", "stream position: -"} {
		if r.code != 0 || !strings.Contains(squash(r.stdout), want) {
			t.Errorf("get bad missing %q: %+v", want, r)
		}
	}
	r = f.run(t, "", "federation", "destinations", "get", "good.example")
	if out := squash(r.stdout); r.code != 0 || !strings.Contains(out, "failing: no") || !strings.Contains(out, "stream position: 7") {
		t.Errorf("get good: %+v", r)
	}
	r = f.run(t, "", "federation", "destinations", "get", "good.example", "--json")
	if m := mustMap(t, r.stdout); m["destination"] != "good.example" || m["retry_last_ts"] != float64(0) {
		t.Errorf("get json: %s", r.stdout)
	}
	r = f.run(t, "", "federation", "destinations", "get", "never.example")
	if r.code != exitNotFound || !strings.Contains(r.stderr, "never talked to never.example") {
		t.Errorf("unknown: %+v", r)
	}
	if r := f.run(t, "", "federation", "destinations", "get"); r.code != exitUsage {
		t.Errorf("no arg: %+v", r)
	}
	if r := f.run(t, "", "federation", "destinations", "get", ""); r.code != exitUsage {
		t.Errorf("empty arg: %+v", r)
	}
}

func TestFederationRooms(t *testing.T) {
	f := newFake(t)
	f.on("GET /_synapse/admin/v1/federation/destinations/x.example/rooms", 200,
		`{"rooms":[{"room_id":"!a:x.example","stream_ordering":8},{"room_id":"!b:y.example","stream_ordering":9}],"total":2}`)
	f.on("GET /_synapse/admin/v1/federation/destinations/never.example/rooms", 404, `{"errcode":"M_NOT_FOUND","error":"Unknown destination"}`)
	r := f.run(t, "", "federation", "destinations", "rooms", "x.example", "--dir", "b", "--limit", "1")
	lines := strings.Split(strings.TrimSpace(r.stdout), "\n")
	if r.code != 0 || len(lines) != 2 || !strings.Contains(lines[1], "!a:x.example") || !strings.Contains(lines[1], "8") {
		t.Errorf("rooms: %+v", r)
	}
	if q := f.requests()[0].query; !strings.Contains(q, "dir=b") || !strings.Contains(q, "limit=1") {
		t.Errorf("query = %s", q)
	}
	r = f.run(t, "", "federation", "destinations", "rooms", "x.example", "--json")
	var got []map[string]any
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil || len(got) != 2 || got[1]["room_id"] != "!b:y.example" {
		t.Errorf("rooms json: %v %s", err, r.stdout)
	}
	if r := f.run(t, "", "federation", "destinations", "rooms", "never.example"); r.code != exitNotFound {
		t.Errorf("unknown: %+v", r)
	}
}

func TestFederationReset(t *testing.T) {
	f := newFake(t)
	f.on("POST /_synapse/admin/v1/federation/destinations/bad.example/reset_connection", 200, `{}`)
	f.on("POST /_synapse/admin/v1/federation/destinations/good.example/reset_connection", 400,
		`{"errcode":"M_UNKNOWN","error":"The retry timing does not need to be reset for this destination."}`)
	f.on("POST /_synapse/admin/v1/federation/destinations/never.example/reset_connection", 404,
		`{"errcode":"M_NOT_FOUND","error":"Unknown destination"}`)
	r := f.run(t, "", "federation", "destinations", "reset", "bad.example")
	if r.code != 0 || !strings.Contains(r.stdout, "reset retry timing for bad.example") {
		t.Errorf("reset: %+v", r)
	}
	if last := f.requests()[0]; last.method != "POST" || last.body != "{}" {
		t.Errorf("request: %+v", last)
	}
	r = f.run(t, "", "federation", "destinations", "reset", "bad.example", "--json")
	if m := mustMap(t, r.stdout); m["destination"] != "bad.example" || m["reset"] != true {
		t.Errorf("reset json: %s", r.stdout)
	}
	r = f.run(t, "", "federation", "destinations", "reset", "good.example")
	if r.code != exitError || !strings.Contains(r.stderr, "no retry wait to reset") {
		t.Errorf("healthy: %+v", r)
	}
	if r := f.run(t, "", "federation", "destinations", "reset", "never.example"); r.code != exitNotFound {
		t.Errorf("unknown: %+v", r)
	}
}

func TestTwoWordCommands(t *testing.T) {
	cases := []struct {
		args []string
		code int
		msg  string
	}{
		{[]string{"federation"}, exitUsage, ""},
		{[]string{"federation", "destinations"}, exitUsage, `want a command after "destinations"`},
		{[]string{"federation", "destinations", "nope"}, exitUsage, `unknown command "destinations nope"`},
		{[]string{"federation", "destinations", "-h"}, exitOK, ""},
		{[]string{"federation", "destinations", "help"}, exitOK, ""},
		{[]string{"federation", "nope"}, exitUsage, `unknown command "nope"`},
		{[]string{"federation", "list"}, exitUsage, `unknown command "list"`},
		{[]string{"federation", "help"}, exitOK, ""},
		{[]string{"federation", "destinations", "list", "-h"}, exitOK, ""},
	}
	for _, c := range cases {
		r := runWith(t, nil, "", c.args...)
		if r.code != c.code || !strings.Contains(r.stderr, c.msg) {
			t.Errorf("%v: %+v", c.args, r)
		}
	}
	r := runWith(t, nil, "", "federation", "help")
	if !strings.Contains(r.stdout, "destinations reset") {
		t.Errorf("group help: %s", r.stdout)
	}
	r = runWith(t, nil, "", "federation", "destinations", "get", "-h")
	if !strings.Contains(r.stdout, "Usage: hsadm federation destinations get [flags] <server>") {
		t.Errorf("command help: %s", r.stdout)
	}
	// Global flags still work before and after a two word command.
	f := newFake(t)
	f.on("GET /_synapse/admin/v1/federation/destinations", 200, fedDestinations)
	for _, args := range [][]string{
		{"--json", "federation", "destinations", "list"},
		{"federation", "--json", "destinations", "list"},
		{"federation", "destinations", "list", "--json"},
	} {
		if r := f.run(t, "", args...); r.code != 0 || !strings.HasPrefix(r.stdout, "[") {
			t.Errorf("%v: %+v", args, r)
		}
	}
}

// squash collapses the padding kv adds between keys and values.
func squash(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.Join(strings.Fields(l), " ")
	}
	return strings.Join(lines, "\n")
}

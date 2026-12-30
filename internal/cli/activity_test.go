package cli

import (
	"regexp"
	"strings"
	"testing"
)

func TestUsersLoginAs(t *testing.T) {
	f := newFake(t)
	if r := f.run(t, "", "users", "login-as", "@a:example.org", "--valid-for", "-1h"); r.code != exitUsage {
		t.Fatalf("negative: %+v", r)
	}
	f.on("POST /_synapse/admin/v1/users/@a:example.org/login", 200, `{"access_token":"syt_x"}`)
	r := f.run(t, "", "users", "login-as", "@a:example.org", "--valid-for", "0")
	if r.code != 0 || strings.TrimSpace(r.stdout) != "syt_x" || f.requests()[0].body != `{}` {
		t.Fatalf("%+v %+v", r, f.requests())
	}
	r = f.run(t, "", "users", "login-as", "@a:example.org", "--json")
	if r.code != 0 || !strings.Contains(r.stdout, `"access_token": "syt_x"`) || !strings.Contains(r.stdout, `"valid_until_ms"`) ||
		!strings.Contains(f.requests()[1].body, `"valid_until_ms":`) {
		t.Fatalf("%+v %+v", r, f.requests())
	}
}

func TestUsersActivity(t *testing.T) {
	f := newFake(t)
	if r := f.run(t, "", "users", "activity", "@a:example.org", "--since", "nope"); r.code != exitUsage {
		t.Fatalf("bad since: %+v", r)
	}
	f.on("GET /_synapse/admin/v1/users/@a:example.org/sent_invite_count", 200, `{"invite_count":12}`)
	f.on("GET /_synapse/admin/v1/users/@a:example.org/cumulative_joined_room_count", 200, `{"cumulative_joined_room_count":3}`)
	r := f.run(t, "", "users", "activity", "@a:example.org", "--since", "1700000000000")
	if r.code != 0 || !strings.Contains(r.stdout, "invites sent") || !regexp.MustCompile(`invites sent:?\s+12`).MatchString(r.stdout) ||
		!regexp.MustCompile(`rooms joined:?\s+3`).MatchString(r.stdout) {
		t.Fatalf("%+v", r)
	}
	if q := f.requests()[0].query; q != "from_ts=1700000000000" {
		t.Errorf("query = %q", q)
	}
	r = f.run(t, "", "users", "activity", "@a:example.org", "--json")
	if r.code != 0 || !strings.Contains(r.stdout, `"invites_sent": 12`) || !strings.Contains(r.stdout, `"rooms_joined": 3`) {
		t.Fatalf("%+v", r)
	}
}

func TestUsersListOnlyDeactivated(t *testing.T) {
	f := newFake(t)
	f.on("GET /_synapse/admin/v3/users", 200, `{"users":[{"name":"@gone:example.org","deactivated":true}],"total":1}`)
	r := f.run(t, "", "users", "list", "--only-deactivated")
	if r.code != 0 || !strings.Contains(r.stdout, "@gone:example.org") {
		t.Fatalf("%+v", r)
	}
	if q := f.requests()[0].query; !strings.Contains(q, "deactivated=true") {
		t.Errorf("query = %q", q)
	}
	if r := f.run(t, "", "users", "list", "--only-deactivated", "--deactivated"); r.code != exitUsage {
		t.Fatalf("both flags: %+v", r)
	}
}

func TestMediaQuarantineChanges(t *testing.T) {
	f := newFake(t)
	f.on("GET /_synapse/admin/v1/media/quarantine_changes", 200,
		`{"next_batch":7,"changes":[{"origin":"example.org","media_id":"abc","quarantined":true}]}`)
	r := f.run(t, "", "media", "quarantine-changes")
	if r.code != 0 || !strings.Contains(r.stdout, "mxc://example.org/abc") || !strings.Contains(r.stdout, "next: --from 7") {
		t.Fatalf("%+v", r)
	}
	if r := f.run(t, "", "media", "quarantine-changes", "--from", "-1"); r.code != exitUsage {
		t.Fatalf("negative from: %+v", r)
	}
}

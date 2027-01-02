//go:build integration

package cli

// Runs hsadm commands against a real Synapse. CI starts one in Docker; see
// .github/workflows/ci.yml. Locally:
//
//	SYNAPSE_URL=http://127.0.0.1:8008 SYNAPSE_TOKEN=... go test -tags integration ./...

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func itEnv(t *testing.T) map[string]string {
	t.Helper()
	base, tok := os.Getenv("SYNAPSE_URL"), os.Getenv("SYNAPSE_TOKEN")
	if base == "" || tok == "" {
		t.Skip("SYNAPSE_URL and SYNAPSE_TOKEN not set")
	}
	return map[string]string{"SYNAPSE_URL": base, "SYNAPSE_TOKEN": tok}
}

// itRun runs hsadm with real sleeps and HTTP.
func itRun(t *testing.T, env map[string]string, stdin string, args ...string) result {
	t.Helper()
	var out, errb bytes.Buffer
	code := Run(context.Background(), args, Env{
		Stdin:  strings.NewReader(stdin),
		Stdout: &out,
		Stderr: &errb,
		Getenv: func(k string) string { return env[k] },
	})
	return result{code, out.String(), errb.String()}
}

func mustRun(t *testing.T, env map[string]string, stdin string, args ...string) string {
	t.Helper()
	r := itRun(t, env, stdin, args...)
	if r.code != 0 {
		t.Fatalf("hsadm %s: exit %d\nstdout: %s\nstderr: %s", strings.Join(args, " "), r.code, r.stdout, r.stderr)
	}
	return r.stdout
}

func mustJSON(t *testing.T, s string, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(s), v); err != nil {
		t.Fatalf("bad JSON %q: %v", s, err)
	}
}

func client(t *testing.T, env map[string]string, method, path, ctype string, body []byte, out any) {
	t.Helper()
	req, _ := http.NewRequest(method, strings.TrimRight(env["SYNAPSE_URL"], "/")+path, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+env["SYNAPSE_TOKEN"])
	req.Header.Set("Content-Type", ctype)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		var b bytes.Buffer
		b.ReadFrom(resp.Body)
		t.Fatalf("%s %s: %d %s", method, path, resp.StatusCode, b.String())
	}
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatal(err)
		}
	}
}

func TestIntegration(t *testing.T) {
	env := itEnv(t)

	var ver map[string]string
	mustJSON(t, mustRun(t, env, "", "server", "version", "--json"), &ver)
	if ver["server_version"] == "" {
		t.Fatalf("version %v", ver)
	}
	t.Logf("synapse %s", ver["server_version"])

	var who struct {
		UserID string `json:"user_id"`
	}
	client(t, env, "GET", "/_matrix/client/v3/account/whoami", "application/json", nil, &who)
	server := who.UserID[strings.Index(who.UserID, ":")+1:]
	stamp := time.Now().UnixNano()
	// The tests send a burst of messages; lift the message rate limit.
	client(t, env, "POST", "/_synapse/admin/v1/users/"+url.PathEscape(who.UserID)+"/override_ratelimit", "application/json",
		[]byte(`{"messages_per_second":0,"burst_count":0}`), nil)
	t.Cleanup(func() {
		req, _ := http.NewRequest("DELETE", strings.TrimRight(env["SYNAPSE_URL"], "/")+"/_synapse/admin/v1/users/"+url.PathEscape(who.UserID)+"/override_ratelimit", nil)
		req.Header.Set("Authorization", "Bearer "+env["SYNAPSE_TOKEN"])
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
	})

	t.Run("users", func(t *testing.T) {
		uid := fmt.Sprintf("@hs%d:%s", stamp, server)
		if r := itRun(t, env, "", "users", "show", uid); r.code != exitNotFound {
			t.Fatalf("show missing: %+v", r)
		}
		mustRun(t, env, "first-pass\n", "users", "create", uid, "--password-stdin", "--displayname", "CLI Test")
		if r := itRun(t, env, "", "users", "create", uid); r.code != exitError {
			t.Fatalf("create twice: %+v", r)
		}
		var u map[string]any
		mustJSON(t, mustRun(t, env, "", "users", "show", uid, "--json"), &u)
		if u["displayname"] != "CLI Test" || u["admin"] != false {
			t.Fatalf("user %v", u)
		}
		var list []map[string]any
		mustJSON(t, mustRun(t, env, "", "users", "list", "--user-id", fmt.Sprint(stamp), "--json"), &list)
		if len(list) != 1 || list[0]["name"] != uid {
			t.Fatalf("list %v", list)
		}
		mustRun(t, env, "", "users", "set-admin", uid, "true")
		mustJSON(t, mustRun(t, env, "", "users", "show", uid, "--json"), &u)
		if u["admin"] != true {
			t.Fatalf("not admin after set-admin: %v", u)
		}
		mustRun(t, env, "", "users", "set-admin", uid, "false")

		// The new password must work for login.
		mustRun(t, env, "second-pass\n", "users", "reset-password", uid)
		login, _ := json.Marshal(map[string]any{
			"type":       "m.login.password",
			"identifier": map[string]string{"type": "m.id.user", "user": uid},
			"password":   "second-pass",
		})
		resp, err := http.Post(strings.TrimRight(env["SYNAPSE_URL"], "/")+"/_matrix/client/v3/login", "application/json", bytes.NewReader(login))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("login with new password: %d", resp.StatusCode)
		}
		var devs []map[string]any
		mustJSON(t, mustRun(t, env, "", "users", "devices", uid, "--json"), &devs)
		if len(devs) != 1 {
			t.Fatalf("devices %v", devs)
		}

		// Global flags also work between the group and the command.
		var w map[string]any
		mustJSON(t, mustRun(t, env, "", "users", "--json", "whois", uid), &w)
		if w["user_id"] != uid {
			t.Fatalf("whois %v", w)
		}
		mustRun(t, env, "", "users", "whois", uid)

		mustRun(t, env, "", "users", "shadow-ban", uid, "true")
		mustJSON(t, mustRun(t, env, "", "users", "show", uid, "--json"), &u)
		if u["shadow_banned"] != true {
			t.Fatalf("not shadow banned: %v", u)
		}
		mustRun(t, env, "", "users", "shadow-ban", uid, "false")
		mustJSON(t, mustRun(t, env, "", "users", "show", uid, "--json"), &u)
		if u["shadow_banned"] != false {
			t.Fatalf("still shadow banned: %v", u)
		}

		// Locking keeps sessions but makes every call fail with M_USER_LOCKED.
		var sess map[string]any
		lr, err := http.Post(strings.TrimRight(env["SYNAPSE_URL"], "/")+"/_matrix/client/v3/login", "application/json", bytes.NewReader(login))
		if err != nil {
			t.Fatal(err)
		}
		json.NewDecoder(lr.Body).Decode(&sess)
		lr.Body.Close()
		if lr.StatusCode != 200 {
			t.Fatalf("second login: %d", lr.StatusCode)
		}
		userTok, _ := sess["access_token"].(string)
		whoami := func() (int, string) {
			req, _ := http.NewRequest("GET", strings.TrimRight(env["SYNAPSE_URL"], "/")+"/_matrix/client/v3/account/whoami", nil)
			req.Header.Set("Authorization", "Bearer "+userTok)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			var e map[string]any
			json.NewDecoder(resp.Body).Decode(&e)
			code, _ := e["errcode"].(string)
			return resp.StatusCode, code
		}
		if st, _ := whoami(); st != 200 {
			t.Fatalf("whoami before lock: %d", st)
		}
		mustRun(t, env, "", "users", "lock", uid, "true")
		mustJSON(t, mustRun(t, env, "", "users", "show", uid, "--json"), &u)
		if u["locked"] != true {
			t.Fatalf("not locked: %v", u)
		}
		if st, code := whoami(); st != 401 || code != "M_USER_LOCKED" {
			t.Fatalf("whoami while locked: %d %s", st, code)
		}
		mustRun(t, env, "", "users", "lock", uid, "false")
		if st, _ := whoami(); st != 200 {
			t.Fatalf("whoami after unlock: %d", st)
		}
		if r := itRun(t, env, "", "users", "lock", fmt.Sprintf("@missing%d:%s", stamp, server), "true"); r.code != exitNotFound {
			t.Fatalf("lock missing user: %+v", r)
		}
		if r := itRun(t, env, "", "users", "show", fmt.Sprintf("@missing%d:%s", stamp, server)); r.code != exitNotFound {
			t.Fatalf("lock created a user: %+v", r)
		}

		mustRun(t, env, "", "users", "deactivate", uid, "--yes")
		mustJSON(t, mustRun(t, env, "", "users", "show", uid, "--json"), &u)
		if u["deactivated"] != true {
			t.Fatalf("not deactivated: %v", u)
		}
	})

	t.Run("login-as, activity and quarantine changes", func(t *testing.T) {
		uid := fmt.Sprintf("@hsla%d:%s", stamp, server)
		mustRun(t, env, "pw-la\n", "users", "create", uid, "--password-stdin")
		t.Cleanup(func() { itRun(t, env, "", "users", "deactivate", uid, "--yes") })
		var la struct {
			AccessToken string `json:"access_token"`
		}
		mustJSON(t, mustRun(t, env, "", "users", "login-as", uid, "--valid-for", "10m", "--json"), &la)
		var me struct {
			UserID string `json:"user_id"`
		}
		e2 := map[string]string{}
		for k, v := range env {
			e2[k] = v
		}
		e2["SYNAPSE_TOKEN"] = la.AccessToken
		client(t, e2, "GET", "/_matrix/client/v3/account/whoami", "application/json", nil, &me)
		if me.UserID != uid {
			t.Fatalf("whoami with login-as token = %q", me.UserID)
		}
		client(t, e2, "POST", "/_matrix/client/v3/logout", "application/json", []byte(`{}`), nil)
		var act struct {
			InvitesSent int `json:"invites_sent"`
			RoomsJoined int `json:"rooms_joined"`
		}
		mustJSON(t, mustRun(t, env, "", "users", "activity", uid, "--since", "1h", "--json"), &act)
		if act.InvitesSent != 0 || act.RoomsJoined != 0 {
			t.Errorf("activity for a new user = %+v", act)
		}
		// Smoke test: the feed answers and the output parses.
		var qc struct {
			Changes   []map[string]any `json:"changes"`
			NextBatch int64            `json:"next_batch"`
		}
		mustJSON(t, mustRun(t, env, "", "media", "quarantine-changes", "--all", "--json"), &qc)
	})

	t.Run("tokens", func(t *testing.T) {
		tok := fmt.Sprintf("hs%d", stamp)
		var created map[string]any
		mustJSON(t, mustRun(t, env, "", "tokens", "create", "--token", tok, "--uses", "3", "--expires", "7d", "--json"), &created)
		if created["token"] != tok || created["uses_allowed"] != float64(3) || created["expiry_time"] == nil {
			t.Fatalf("created %v", created)
		}
		var upd map[string]any
		mustJSON(t, mustRun(t, env, "", "tokens", "update", tok, "--uses", "unlimited", "--expires", "never", "--json"), &upd)
		if upd["uses_allowed"] != nil || upd["expiry_time"] != nil {
			t.Fatalf("updated %v", upd)
		}
		var list []map[string]any
		mustJSON(t, mustRun(t, env, "", "tokens", "list", "--valid=true", "--json"), &list)
		if !slices.ContainsFunc(list, func(m map[string]any) bool { return m["token"] == tok }) {
			t.Fatalf("token missing from list %v", list)
		}
		mustRun(t, env, "", "tokens", "delete", tok, "--yes")
		if r := itRun(t, env, "", "tokens", "show", tok); r.code != exitNotFound {
			t.Fatalf("show deleted: %+v", r)
		}
	})

	t.Run("room upgrade", func(t *testing.T) {
		var rv struct {
			Default   string            `json:"default"`
			Available map[string]string `json:"available"`
		}
		mustJSON(t, mustRun(t, env, "", "server", "room-versions", "--json"), &rv)
		if rv.Default == "" || rv.Available["11"] != "stable" {
			t.Fatalf("room versions %+v", rv)
		}

		// A private v10 room owned by another local user.
		owner := fmt.Sprintf("@hsup%d:%s", stamp, server)
		client(t, env, "PUT", "/_synapse/admin/v2/users/"+url.PathEscape(owner), "application/json", []byte(`{}`), nil)
		t.Cleanup(func() { itRun(t, env, "", "users", "deactivate", owner, "--yes") })
		var login struct {
			AccessToken string `json:"access_token"`
		}
		client(t, env, "POST", "/_synapse/admin/v1/users/"+url.PathEscape(owner)+"/login", "application/json", []byte(`{}`), &login)
		ownerEnv := map[string]string{"SYNAPSE_URL": env["SYNAPSE_URL"], "SYNAPSE_TOKEN": login.AccessToken}
		var cr struct {
			RoomID string `json:"room_id"`
		}
		client(t, ownerEnv, "POST", "/_matrix/client/v3/createRoom", "application/json",
			[]byte(`{"name":"CLI upgrade","preset":"private_chat","room_version":"10"}`), &cr)
		rooms := []string{cr.RoomID}
		t.Cleanup(func() {
			for _, r := range rooms {
				itRun(t, env, "", "rooms", "delete", r, "--yes")
			}
		})

		r := itRun(t, env, "", "rooms", "upgrade", cr.RoomID, "--to", "11", "--yes")
		if r.code != exitError || !strings.Contains(r.stderr, "--make-admin") {
			t.Fatalf("upgrade without --make-admin: %+v", r)
		}
		var up struct {
			RoomID          string `json:"room_id"`
			OldVersion      string `json:"old_version"`
			NewVersion      string `json:"new_version"`
			ReplacementRoom string `json:"replacement_room"`
		}
		mustJSON(t, mustRun(t, env, "", "rooms", "upgrade", cr.RoomID, "--to", "11", "--make-admin", "--yes", "--json"), &up)
		if up.RoomID != cr.RoomID || up.OldVersion != "10" || up.NewVersion != "11" || up.ReplacementRoom == "" {
			t.Fatalf("upgrade result %+v", up)
		}
		rooms = append(rooms, up.ReplacementRoom)
		deadline := time.Now().Add(30 * time.Second)
		for {
			var d map[string]any
			mustJSON(t, mustRun(t, env, "", "rooms", "show", cr.RoomID, "--json"), &d)
			if d["tombstoned"] == true && d["replacement_room"] == up.ReplacementRoom {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("old room never tombstoned: %v", d)
			}
			time.Sleep(500 * time.Millisecond)
		}
		r = itRun(t, env, "", "rooms", "upgrade", cr.RoomID, "--to", "12", "--yes")
		if r.code != exitError || !strings.Contains(r.stderr, "already upgraded") {
			t.Fatalf("second upgrade of the old room: %+v", r)
		}
		r = itRun(t, env, "", "rooms", "upgrade", up.ReplacementRoom, "--to", "no-such-version", "--yes")
		if r.code != exitError || !strings.Contains(r.stderr, "can't create room version") {
			t.Fatalf("unknown version: %+v", r)
		}
		// The admin created the replacement, so it can upgrade that one directly.
		v12 := strings.TrimSpace(mustRun(t, env, "", "rooms", "upgrade", up.ReplacementRoom, "--to", "12", "--creators", owner, "--yes"))
		if !strings.HasPrefix(v12, "!") {
			t.Fatalf("v12 room id %q", v12)
		}
		rooms = append(rooms, v12)
	})

	t.Run("rooms and media", func(t *testing.T) {
		alias := fmt.Sprintf("hs%d", stamp)
		var cr struct {
			RoomID string `json:"room_id"`
		}
		client(t, env, "POST", "/_matrix/client/v3/createRoom", "application/json",
			[]byte(`{"name":"CLI Integration","room_alias_name":"`+alias+`","preset":"public_chat"}`), &cr)
		var up struct {
			ContentURI string `json:"content_uri"`
		}
		client(t, env, "POST", "/_matrix/media/v3/upload?filename=hs.txt", "text/plain", []byte("hello"), &up)
		msg, _ := json.Marshal(map[string]any{"msgtype": "m.file", "body": "hs.txt", "url": up.ContentURI})
		client(t, env, "PUT", "/_matrix/client/v3/rooms/"+cr.RoomID+"/send/m.room.message/txn"+alias, "application/json", msg, nil)

		deadline := time.Now().Add(30 * time.Second)
		for {
			var rooms []map[string]any
			mustJSON(t, mustRun(t, env, "", "rooms", "list", "--search", alias, "--json"), &rooms)
			if len(rooms) == 1 && rooms[0]["room_id"] == cr.RoomID {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("room never listed: %v", rooms)
			}
			time.Sleep(500 * time.Millisecond)
		}
		var room map[string]any
		mustJSON(t, mustRun(t, env, "", "rooms", "show", cr.RoomID, "--json"), &room)
		if room["name"] != "CLI Integration" {
			t.Fatalf("room %v", room)
		}
		var members []string
		mustJSON(t, mustRun(t, env, "", "rooms", "members", cr.RoomID, "--json"), &members)
		if !slices.Contains(members, who.UserID) {
			t.Fatalf("members %v", members)
		}

		var info map[string]any
		mustJSON(t, mustRun(t, env, "", "media", "info", up.ContentURI, "--json"), &info)
		if info["media_length"] != float64(5) {
			t.Fatalf("info %v", info)
		}
		var rm []map[string]string
		mustJSON(t, mustRun(t, env, "", "media", "list", "--room", cr.RoomID, "--json"), &rm)
		if !slices.ContainsFunc(rm, func(m map[string]string) bool { return m["origin"] == "local" && m["mxc"] == up.ContentURI }) {
			t.Fatalf("room media %v", rm)
		}
		var mine []map[string]any
		mustJSON(t, mustRun(t, env, "", "media", "list", "--user", who.UserID, "--limit", "5", "--json"), &mine)
		if len(mine) == 0 {
			t.Fatal("no media for uploader")
		}
		mustRun(t, env, "", "media", "quarantine", up.ContentURI)
		mustJSON(t, mustRun(t, env, "", "media", "info", up.ContentURI, "--json"), &info)
		if info["quarantined_by"] == "" || info["quarantined_by"] == nil {
			t.Fatalf("not quarantined: %v", info)
		}
		mustRun(t, env, "", "media", "unquarantine", up.ContentURI)

		// History purge: by event without --wait, then by time with --wait.
		var sent struct {
			EventID string `json:"event_id"`
		}
		for i := 0; i < 3; i++ {
			client(t, env, "PUT", fmt.Sprintf("/_matrix/client/v3/rooms/%s/send/m.room.message/old%d%s", cr.RoomID, i, alias),
				"application/json", []byte(`{"msgtype":"m.text","body":"old"}`), &sent)
		}
		messages := func() []string {
			var page struct {
				Chunk []struct {
					Content struct {
						Body string `json:"body"`
					} `json:"content"`
				} `json:"chunk"`
			}
			client(t, env, "GET", "/_matrix/client/v3/rooms/"+cr.RoomID+"/messages?dir=b&limit=100", "application/json", nil, &page)
			var bodies []string
			for _, e := range page.Chunk {
				if e.Content.Body != "" {
					bodies = append(bodies, e.Content.Body)
				}
			}
			return bodies
		}
		var ps map[string]any
		mustJSON(t, mustRun(t, env, "", "rooms", "purge-history", cr.RoomID, "--event", sent.EventID, "--delete-local", "--yes", "--json"), &ps)
		purgeID, _ := ps["purge_id"].(string)
		if purgeID == "" || ps["room_id"] != cr.RoomID {
			t.Fatalf("purge by event %v", ps)
		}
		deadline = time.Now().Add(30 * time.Second)
		for {
			mustJSON(t, mustRun(t, env, "", "rooms", "purge-status", purgeID, "--json"), &ps)
			if ps["status"] == "complete" {
				break
			}
			if ps["status"] != "active" || time.Now().After(deadline) {
				t.Fatalf("purge status %v", ps)
			}
			time.Sleep(500 * time.Millisecond)
		}
		// The purge point itself is kept, the two before it are gone.
		if got := messages(); slices.Index(got, "old") < 0 || slices.Contains(got[slices.Index(got, "old")+1:], "old") {
			t.Fatalf("messages after event purge: %q", got)
		}
		time.Sleep(50 * time.Millisecond)
		client(t, env, "PUT", "/_matrix/client/v3/rooms/"+cr.RoomID+"/send/m.room.message/new"+alias,
			"application/json", []byte(`{"msgtype":"m.text","body":"new"}`), &sent)
		// Take the cutoff from the server's clock, not ours: everything before "new".
		var ev struct {
			OriginServerTS int64 `json:"origin_server_ts"`
		}
		client(t, env, "GET", "/_matrix/client/v3/rooms/"+cr.RoomID+"/event/"+url.PathEscape(sent.EventID), "application/json", nil, &ev)
		cutoff := fmt.Sprint(ev.OriginServerTS)
		if r := itRun(t, env, "", "rooms", "purge-history", cr.RoomID, "--before", cutoff); r.code != exitUsage || !strings.Contains(r.stderr, "--yes") {
			t.Fatalf("purge without --yes: %+v", r)
		}
		mustJSON(t, mustRun(t, env, "", "rooms", "purge-history", cr.RoomID, "--before", cutoff, "--delete-local", "--yes", "--wait", "--poll", "500ms", "--json"), &ps)
		if ps["status"] != "complete" || ps["room_id"] != cr.RoomID {
			t.Fatalf("purge by time %v", ps)
		}
		if got := messages(); slices.Contains(got, "old") || !slices.Contains(got, "new") {
			t.Fatalf("messages after purge: %q", got)
		}
		if r := itRun(t, env, "", "rooms", "purge-status", "no-such-purge"); r.code != exitNotFound {
			t.Fatalf("unknown purge id: %+v", r)
		}

		mustRun(t, env, "", "rooms", "block", cr.RoomID)
		mustRun(t, env, "", "rooms", "unblock", cr.RoomID)

		// Synapse's shutdown_and_purge task can fail on its own side (seen on
		// the SQLite job: the purge transaction errored and the task came back
		// "failed" with an empty error). The room is already shut down by then,
		// so a fresh delete request is safe and finishes the purge. Retry that
		// case a couple of times; any other exit still fails the test.
		var st map[string]any
		for attempt := 1; ; attempt++ {
			r := itRun(t, env, "", "rooms", "delete", cr.RoomID, "--yes", "--block", "--wait", "--poll", "500ms", "--json")
			st = nil
			if r.stdout != "" {
				mustJSON(t, r.stdout, &st)
			}
			if r.code == 0 || st["status"] != "failed" || attempt == 3 {
				if r.code != 0 {
					t.Fatalf("rooms delete (attempt %d): exit %d\nstdout: %s\nstderr: %s", attempt, r.code, r.stdout, r.stderr)
				}
				break
			}
			t.Logf("rooms delete attempt %d: server reported the purge task failed (error %q), retrying", attempt, st["error"])
		}
		if st["status"] != "complete" || st["room_id"] != cr.RoomID {
			t.Fatalf("delete %v", st)
		}
		var hist []map[string]any
		mustJSON(t, mustRun(t, env, "", "rooms", "delete-status", "--room", cr.RoomID, "--json"), &hist)
		if len(hist) == 0 {
			t.Fatal("no delete history")
		}
	})

	t.Run("join, make-admin and reports", func(t *testing.T) {
		// bad owns a private room the admin isn't in.
		bad := fmt.Sprintf("@hsrep%d:%s", stamp, server)
		mate := fmt.Sprintf("@hsmate%d:%s", stamp, server)
		mate2 := fmt.Sprintf("@hsmatetwo%d:%s", stamp, server)
		for _, u := range []string{bad, mate, mate2} {
			client(t, env, "PUT", "/_synapse/admin/v2/users/"+url.PathEscape(u), "application/json", []byte(`{}`), nil)
			t.Cleanup(func() { itRun(t, env, "", "users", "deactivate", u, "--yes") })
		}
		var login struct {
			AccessToken string `json:"access_token"`
		}
		client(t, env, "POST", "/_synapse/admin/v1/users/"+url.PathEscape(bad)+"/login", "application/json", []byte(`{}`), &login)
		badEnv := map[string]string{"SYNAPSE_URL": env["SYNAPSE_URL"], "SYNAPSE_TOKEN": login.AccessToken}
		var cr struct {
			RoomID string `json:"room_id"`
		}
		client(t, badEnv, "POST", "/_matrix/client/v3/createRoom", "application/json",
			[]byte(`{"name":"CLI reports","preset":"private_chat"}`), &cr)
		t.Cleanup(func() { itRun(t, env, "", "rooms", "delete", cr.RoomID, "--yes") })

		if r := itRun(t, env, "", "rooms", "join", cr.RoomID); r.code != exitError || !strings.Contains(r.stderr, "make-admin") {
			t.Fatalf("join before make-admin: %+v", r)
		}
		mustRun(t, env, "", "rooms", "make-admin", cr.RoomID)
		var j struct {
			RoomID string `json:"room_id"`
		}
		mustJSON(t, mustRun(t, env, "", "rooms", "join", cr.RoomID, "--json"), &j)
		if j.RoomID != cr.RoomID {
			t.Fatalf("join self: %+v", j)
		}
		mustRun(t, env, "", "rooms", "join", cr.RoomID, "--user", mate)
		// Synapse ignores --via for rooms it's already in; this checks it's accepted.
		// A second join of the same user fails here (the invite step says it's
		// already in the room), hence another user.
		mustRun(t, env, "", "rooms", "join", cr.RoomID, "--user", mate2, "--via", server)
		var members []string
		mustJSON(t, mustRun(t, env, "", "rooms", "members", cr.RoomID, "--json"), &members)
		if !slices.Contains(members, who.UserID) || !slices.Contains(members, mate) || !slices.Contains(members, mate2) {
			t.Fatalf("members after joins: %v", members)
		}

		var sent struct {
			EventID string `json:"event_id"`
		}
		client(t, badEnv, "PUT", "/_matrix/client/v3/rooms/"+url.PathEscape(cr.RoomID)+"/send/m.room.message/hsrep1", "application/json",
			[]byte(`{"msgtype":"m.text","body":"cheap pills"}`), &sent)
		client(t, env, "POST", "/_matrix/client/v3/rooms/"+url.PathEscape(cr.RoomID)+"/report/"+url.PathEscape(sent.EventID), "application/json",
			[]byte(`{"reason":"spam","score":-90}`), nil)
		var reps []struct {
			ID      int64  `json:"id"`
			EventID string `json:"event_id"`
			Sender  string `json:"sender"`
			UserID  string `json:"user_id"`
			Reason  string `json:"reason"`
			Score   *int   `json:"score"`
		}
		// The list joins room stats, which Synapse fills in the background.
		deadline := time.Now().Add(30 * time.Second)
		for {
			mustJSON(t, mustRun(t, env, "", "reports", "list", "--sender", bad, "--json"), &reps)
			if len(reps) == 1 || time.Now().After(deadline) {
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
		if len(reps) != 1 || reps[0].EventID != sent.EventID || reps[0].UserID != who.UserID || reps[0].Reason != "spam" ||
			reps[0].Score == nil || *reps[0].Score != -90 {
			t.Fatalf("reports list: %+v", reps)
		}
		id := fmt.Sprint(reps[0].ID)
		if out := mustRun(t, env, "", "reports", "show", id); !strings.Contains(out, "cheap pills") || !strings.Contains(out, bad) {
			t.Errorf("reports show:\n%s", out)
		}
		mustRun(t, env, "", "reports", "delete", id, "--yes")
		if r := itRun(t, env, "", "reports", "show", id); r.code != exitNotFound {
			t.Errorf("show after delete: %+v", r)
		}

		if r := itRun(t, env, "", "reports", "users", "--limit", "1"); strings.Contains(r.stderr, "1.152") {
			t.Skip("user reports need Synapse 1.152+")
		}
		client(t, env, "POST", "/_matrix/client/v3/users/"+url.PathEscape(bad)+"/report", "application/json",
			[]byte(`{"reason":"spam account"}`), nil)
		var ureps []struct {
			ID           int64  `json:"id"`
			TargetUserID string `json:"target_user_id"`
			Reason       string `json:"reason"`
		}
		mustJSON(t, mustRun(t, env, "", "reports", "users", "--target", bad, "--json"), &ureps)
		if len(ureps) != 1 || ureps[0].TargetUserID != bad || ureps[0].Reason != "spam account" {
			t.Fatalf("user reports: %+v", ureps)
		}
		uid := fmt.Sprint(ureps[0].ID)
		if out := mustRun(t, env, "", "reports", "user-show", uid); !strings.Contains(out, "spam account") {
			t.Errorf("user-show:\n%s", out)
		}
		mustRun(t, env, "", "reports", "user-delete", uid, "--yes")
		if r := itRun(t, env, "", "reports", "user-show", uid); r.code != exitNotFound {
			t.Errorf("user-show after delete: %+v", r)
		}
	})

	t.Run("background updates", func(t *testing.T) {
		var st map[string]any
		mustJSON(t, mustRun(t, env, "", "bg", "status", "--json"), &st)
		if _, ok := st["enabled"]; !ok {
			t.Fatalf("status %v", st)
		}
		var en map[string]any
		mustJSON(t, mustRun(t, env, "", "bg", "disable", "--json"), &en)
		if en["enabled"] != false {
			t.Fatalf("disable %v", en)
		}
		mustJSON(t, mustRun(t, env, "", "bg", "enable", "--json"), &en)
		if en["enabled"] != true {
			t.Fatalf("enable %v", en)
		}
		// Nothing was received before 2000, so this job has no work to do.
		var rs map[string]any
		mustJSON(t, mustRun(t, env, "", "bg", "resign", "--before", "2000-01-01", "--yes", "--json"), &rs)
		if rs["started"] != true || rs["job_name"] != "event_resign" {
			t.Fatalf("resign %v", rs)
		}
	})

	t.Run("moderation", func(t *testing.T) {
		uid := fmt.Sprintf("@mod%d:%s", stamp, server)
		mustRun(t, env, "mod-pass\n", "users", "create", uid, "--password-stdin")
		t.Cleanup(func() { itRun(t, env, "", "users", "deactivate", uid, "--yes") })
		var login struct {
			AccessToken string `json:"access_token"`
		}
		client(t, env, "POST", "/_synapse/admin/v1/users/"+url.PathEscape(uid)+"/login", "application/json", []byte(`{}`), &login)
		userEnv := map[string]string{"SYNAPSE_URL": env["SYNAPSE_URL"], "SYNAPSE_TOKEN": login.AccessToken}

		var cr struct {
			RoomID string `json:"room_id"`
		}
		client(t, env, "POST", "/_matrix/client/v3/createRoom", "application/json", []byte(`{"name":"Moderation","preset":"public_chat"}`), &cr)
		t.Cleanup(func() { itRun(t, env, "", "rooms", "delete", cr.RoomID, "--yes") })
		client(t, userEnv, "POST", "/_matrix/client/v3/join/"+url.PathEscape(cr.RoomID), "application/json", []byte(`{}`), nil)
		for i, body := range []string{"first spam", "second spam"} {
			client(t, userEnv, "PUT", fmt.Sprintf("/_matrix/client/v3/rooms/%s/send/m.room.message/mod%d", url.PathEscape(cr.RoomID), i),
				"application/json", []byte(`{"msgtype":"m.text","body":"`+body+`"}`), nil)
		}

		var page struct {
			Chunk []struct {
				Sender  string         `json:"sender"`
				Content map[string]any `json:"content"`
			} `json:"chunk"`
			End string `json:"end"`
		}
		mustJSON(t, mustRun(t, env, "", "rooms", "messages", cr.RoomID, "--type", "m.room.message", "--json"), &page)
		if len(page.Chunk) != 2 || page.Chunk[0].Content["body"] != "second spam" || page.Chunk[1].Sender != uid {
			t.Fatalf("messages: %+v", page)
		}
		if out := mustRun(t, env, "", "rooms", "messages", cr.RoomID, "--sender", uid); !strings.Contains(out, "first spam") {
			t.Errorf("messages table:\n%s", out)
		}

		var mem map[string]string
		mustJSON(t, mustRun(t, env, "", "users", "memberships", uid, "--json"), &mem)
		if mem[cr.RoomID] != "join" {
			t.Errorf("memberships: %v", mem)
		}

		mustRun(t, env, "", "users", "suspend", uid, "true")
		var u map[string]any
		mustJSON(t, mustRun(t, env, "", "users", "show", uid, "--json"), &u)
		if u["suspended"] != true {
			t.Errorf("not suspended: %v", u)
		}
		mustRun(t, env, "", "users", "suspend", uid, "false")
		mustJSON(t, mustRun(t, env, "", "users", "show", uid, "--json"), &u)
		if u["suspended"] == true {
			t.Errorf("still suspended: %v", u)
		}

		if out := mustRun(t, env, "", "users", "ratelimit", uid); !strings.Contains(out, "no override") {
			t.Errorf("fresh ratelimit: %s", out)
		}
		mustRun(t, env, "", "users", "set-ratelimit", uid, "3", "7")
		var rl struct {
			Override *struct {
				MessagesPerSecond int `json:"messages_per_second"`
				BurstCount        int `json:"burst_count"`
			} `json:"override"`
		}
		mustJSON(t, mustRun(t, env, "", "users", "ratelimit", uid, "--json"), &rl)
		if rl.Override == nil || rl.Override.MessagesPerSecond != 3 || rl.Override.BurstCount != 7 {
			t.Errorf("ratelimit after set: %+v", rl.Override)
		}
		mustRun(t, env, "", "users", "clear-ratelimit", uid)
		mustJSON(t, mustRun(t, env, "", "users", "ratelimit", uid, "--json"), &rl)
		if rl.Override != nil {
			t.Errorf("ratelimit after clear: %+v", rl.Override)
		}

		var ps []any
		mustJSON(t, mustRun(t, env, "", "users", "pushers", uid, "--json"), &ps)
		if len(ps) != 0 {
			t.Errorf("pushers: %v", ps)
		}
		client(t, userEnv, "PUT", "/_matrix/client/v3/user/"+url.PathEscape(uid)+"/account_data/org.example.it", "application/json", []byte(`{"n":1}`), nil)
		var ad struct {
			Global map[string]any `json:"global"`
		}
		mustJSON(t, mustRun(t, env, "", "users", "account-data", uid), &ad)
		if ad.Global["org.example.it"] == nil {
			t.Errorf("account data: %+v", ad)
		}

		mustRun(t, env, "", "users", "create-device", uid, "ITBRIDGE")
		var devs []struct {
			DeviceID string `json:"device_id"`
		}
		mustJSON(t, mustRun(t, env, "", "users", "devices", uid, "--json"), &devs)
		if !slices.ContainsFunc(devs, func(d struct {
			DeviceID string `json:"device_id"`
		}) bool {
			return d.DeviceID == "ITBRIDGE"
		}) {
			t.Fatalf("device not created: %+v", devs)
		}
		mustRun(t, env, "", "users", "delete-devices", uid, "ITBRIDGE", "--yes")
		mustJSON(t, mustRun(t, env, "", "users", "devices", uid, "--json"), &devs)
		for _, d := range devs {
			if d.DeviceID == "ITBRIDGE" {
				t.Errorf("device still there after delete-devices")
			}
		}

		var rr struct {
			RedactID         string            `json:"redact_id"`
			Status           string            `json:"status"`
			FailedRedactions map[string]string `json:"failed_redactions"`
		}
		// --since also exercises the server version check (1.157+).
		mustJSON(t, mustRun(t, env, "", "users", "redact", uid, "--rooms", cr.RoomID, "--since", "1d", "--reason", "spam", "--yes", "--wait", "--poll", "500ms", "--json"), &rr)
		if rr.RedactID == "" || rr.Status != "complete" || len(rr.FailedRedactions) != 0 {
			t.Fatalf("redact: %+v", rr)
		}
		if out := mustRun(t, env, "", "users", "redact-status", rr.RedactID); !strings.Contains(out, "complete") {
			t.Errorf("redact-status: %s", out)
		}
	})

	t.Run("stats, extremities, find, delete-media and tasks", func(t *testing.T) {
		n := time.Now().UnixNano()
		local := fmt.Sprintf("hsst%d", n)
		uid := "@" + local + ":" + server
		email := local + "@example.test"
		extID := fmt.Sprintf("sub/%d@x", n)
		body, _ := json.Marshal(map[string]any{
			"threepids":    []map[string]string{{"medium": "email", "address": email}},
			"external_ids": []map[string]string{{"auth_provider": "oidc-it", "external_id": extID}},
		})
		client(t, env, "PUT", "/_synapse/admin/v2/users/"+url.PathEscape(uid), "application/json", body, nil)
		t.Cleanup(func() { itRun(t, env, "", "users", "deactivate", uid, "--yes") })

		if out := strings.TrimSpace(mustRun(t, env, "", "users", "find", "--email", strings.ToUpper(email))); out != uid {
			t.Errorf("find --email = %q", out)
		}
		if out := strings.TrimSpace(mustRun(t, env, "", "users", "find", "--provider", "oidc-it", "--external-id", extID)); out != uid {
			t.Errorf("find --provider = %q", out)
		}
		if r := itRun(t, env, "", "users", "find", "--email", "nobody-"+email); r.code != exitNotFound {
			t.Errorf("find unknown: %+v", r)
		}

		var la struct {
			AccessToken string `json:"access_token"`
		}
		mustJSON(t, mustRun(t, env, "", "users", "login-as", uid, "--valid-for", "10m", "--json"), &la)
		ue := map[string]string{"SYNAPSE_URL": env["SYNAPSE_URL"], "SYNAPSE_TOKEN": la.AccessToken}
		for _, b := range []string{"12345", "1234567890"} {
			client(t, ue, "POST", "/_matrix/media/v3/upload?filename=st.txt", "text/plain", []byte(b), nil)
		}
		type stat struct {
			UserID      string `json:"user_id"`
			MediaCount  int    `json:"media_count"`
			MediaLength int64  `json:"media_length"`
		}
		var st []stat
		deadline := time.Now().Add(30 * time.Second)
		for {
			mustJSON(t, mustRun(t, env, "", "stats", "media", "--search", local, "--json"), &st)
			if len(st) == 1 && st[0].UserID == uid && st[0].MediaCount == 2 && st[0].MediaLength == 15 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("stats media = %+v", st)
			}
			time.Sleep(500 * time.Millisecond)
		}
		if out := mustRun(t, env, "", "stats", "media", "--search", local, "--since", "1h"); !strings.Contains(out, uid) {
			t.Errorf("stats media table: %s", out)
		}

		if r := itRun(t, env, "", "users", "delete-media", uid); r.code != exitUsage {
			t.Errorf("delete-media without --yes: %+v", r)
		}
		var del struct {
			DeletedMedia []string `json:"deleted_media"`
			Total        int      `json:"total"`
		}
		mustJSON(t, mustRun(t, env, "", "users", "delete-media", uid, "--yes", "--limit", "1", "--json"), &del)
		if del.Total != 1 || len(del.DeletedMedia) != 1 {
			t.Errorf("delete-media --limit 1 = %+v", del)
		}
		mustJSON(t, mustRun(t, env, "", "users", "delete-media", uid, "--yes", "--all", "--json"), &del)
		if del.Total != 1 {
			t.Errorf("delete-media --all = %+v", del)
		}
		mustJSON(t, mustRun(t, env, "", "stats", "media", "--search", local, "--json"), &st)
		if len(st) != 0 {
			t.Errorf("stats after delete-media = %+v", st)
		}

		var cr struct {
			RoomID string `json:"room_id"`
		}
		client(t, env, "POST", "/_matrix/client/v3/createRoom", "application/json", []byte(`{"name":"Extremities"}`), &cr)
		var fx []map[string]any
		mustJSON(t, mustRun(t, env, "", "rooms", "extremities", cr.RoomID, "--json"), &fx)
		if len(fx) != 1 || fx[0]["event_id"] == "" {
			t.Errorf("extremities = %v", fx)
		}
		if r := itRun(t, env, "", "rooms", "delete-extremities", cr.RoomID); r.code != exitUsage {
			t.Errorf("delete-extremities without --yes: %+v", r)
		}
		var dx struct {
			Deleted int `json:"deleted"`
		}
		mustJSON(t, mustRun(t, env, "", "rooms", "delete-extremities", cr.RoomID, "--yes", "--json"), &dx)
		if dx.Deleted != 0 {
			t.Errorf("delete-extremities on a quiet room = %+v", dx)
		}

		r := itRun(t, env, "", "stats", "rooms", "--json")
		switch os.Getenv("SYNAPSE_DB") {
		case "postgres":
			var rooms []map[string]any
			if r.code != 0 {
				t.Fatalf("stats rooms on postgres: %+v", r)
			}
			mustJSON(t, r.stdout, &rooms)
		case "sqlite":
			if r.code != exitError || !strings.Contains(r.stderr, "SQLite") {
				t.Errorf("stats rooms on sqlite: %+v", r)
			}
		}

		var tasks []map[string]any
		mustJSON(t, mustRun(t, env, "", "server", "tasks", "--status", "complete,failed", "--json"), &tasks)
		if r := itRun(t, env, "", "server", "tasks", "--status", "done"); r.code != exitUsage {
			t.Errorf("tasks bad status: %+v", r)
		}
	})

	t.Run("register", func(t *testing.T) {
		secret := os.Getenv("SYNAPSE_SHARED_SECRET")
		if secret == "" {
			t.Skip("SYNAPSE_SHARED_SECRET not set")
		}
		local := fmt.Sprintf("reg%d", stamp)
		uid := "@" + local + ":" + server
		tokFile := t.TempDir() + "/tok"
		regEnv := map[string]string{"SYNAPSE_URL": env["SYNAPSE_URL"], "SYNAPSE_SHARED_SECRET": secret}
		out := mustRun(t, regEnv, "reg-pass\n", "users", "register", local, "--password-stdin", "--displayname", "Registered", "--token-out", tokFile)
		t.Cleanup(func() { itRun(t, env, "", "users", "deactivate", uid, "--yes") })
		if !strings.Contains(out, "registered "+uid) {
			t.Fatalf("register: %s", out)
		}
		b, err := os.ReadFile(tokFile)
		if err != nil {
			t.Fatal(err)
		}
		var me struct {
			UserID string `json:"user_id"`
		}
		client(t, map[string]string{"SYNAPSE_URL": env["SYNAPSE_URL"], "SYNAPSE_TOKEN": strings.TrimSpace(string(b))}, "GET", "/_matrix/client/v3/account/whoami", "application/json", nil, &me)
		if me.UserID != uid {
			t.Errorf("whoami with the new token: %s", me.UserID)
		}
		var u map[string]any
		mustJSON(t, mustRun(t, env, "", "users", "show", uid, "--json"), &u)
		if u["displayname"] != "Registered" || u["admin"] != false {
			t.Errorf("registered user: %v", u)
		}
		bad := map[string]string{"SYNAPSE_URL": env["SYNAPSE_URL"], "SYNAPSE_SHARED_SECRET": "wrong-" + secret}
		if r := itRun(t, bad, "pw\n", "users", "register", local+"x", "--password-stdin"); r.code != exitError || strings.Contains(r.stderr, secret) {
			t.Errorf("wrong secret: code %d, secret in stderr: %v", r.code, strings.Contains(r.stderr, secret))
		}
	})
}

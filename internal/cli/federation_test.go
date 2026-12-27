//go:build integration

package cli

// Joins rooms across two federating Synapse servers with --via and checks
// the federation destination commands. CI starts
// both in Docker; see the federation job in .github/workflows/ci.yml.
// Locally, with hs1 and hs2 federating:
//
//	FED_HS1_URL=... FED_HS1_TOKEN=... FED_HS2_URL=... FED_HS2_TOKEN=... \
//	  go test -tags integration -run TestFederation ./internal/cli

import (
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func fedEnv(t *testing.T, n int) map[string]string {
	t.Helper()
	base, tok := os.Getenv(fmt.Sprintf("FED_HS%d_URL", n)), os.Getenv(fmt.Sprintf("FED_HS%d_TOKEN", n))
	if base == "" || tok == "" {
		t.Skip("FED_HS1_URL, FED_HS1_TOKEN, FED_HS2_URL and FED_HS2_TOKEN not set")
	}
	return map[string]string{"SYNAPSE_URL": base, "SYNAPSE_TOKEN": tok}
}

func whoami(t *testing.T, env map[string]string) (user, server string) {
	t.Helper()
	var who struct {
		UserID string `json:"user_id"`
	}
	client(t, env, "GET", "/_matrix/client/v3/account/whoami", "application/json", nil, &who)
	i := strings.Index(who.UserID, ":")
	if i < 0 {
		t.Fatalf("whoami: %q", who.UserID)
	}
	return who.UserID, who.UserID[i+1:]
}

// publicRoom creates a public room on env's server and returns its ID.
func publicRoom(t *testing.T, env map[string]string, name string) string {
	t.Helper()
	var cr struct {
		RoomID string `json:"room_id"`
	}
	client(t, env, "POST", "/_matrix/client/v3/createRoom", "application/json",
		[]byte(`{"preset":"public_chat","name":"`+name+`"}`), &cr)
	return cr.RoomID
}

// waitMember polls env's server until user shows up as a member of room.
func waitMember(t *testing.T, env map[string]string, room, user string) {
	t.Helper()
	var members []string
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(time.Second) {
		members = nil
		mustJSON(t, mustRun(t, env, "", "rooms", "members", room, "--json"), &members)
		if slices.Contains(members, user) {
			return
		}
	}
	t.Fatalf("%s not a member of %s on %s; members %v", user, room, env["SYNAPSE_URL"], members)
}

func TestFederation(t *testing.T) {
	hs1, hs2 := fedEnv(t, 1), fedEnv(t, 2)
	admin1, server1 := whoami(t, hs1)
	admin2, server2 := whoami(t, hs2)
	if server1 == server2 {
		t.Fatalf("both servers are %s", server1)
	}
	t.Logf("hs1 %s, hs2 %s", server1, server2)
	stamp := time.Now().UnixNano()

	t.Run("join user via", func(t *testing.T) {
		room := publicRoom(t, hs2, "fed user join")
		user := fmt.Sprintf("@fed%d:%s", stamp, server1)
		mustRun(t, hs1, "pass\n", "users", "create", user, "--password-stdin")

		// hs1 isn't in the room and the room ID names no server, so there is
		// nowhere to join through without --via.
		if r := itRun(t, hs1, "", "rooms", "join", room, "--user", user); r.code == 0 {
			t.Fatalf("join without --via worked: %+v", r)
		}

		var j struct {
			RoomID string `json:"room_id"`
		}
		mustJSON(t, mustRun(t, hs1, "", "rooms", "join", room, "--user", user, "--via", server2, "--json"), &j)
		if j.RoomID != room {
			t.Fatalf("joined %q, want %q", j.RoomID, room)
		}
		waitMember(t, hs1, room, user)
		waitMember(t, hs2, room, user)
	})

	t.Run("join self via", func(t *testing.T) {
		room := publicRoom(t, hs2, "fed self join")
		if r := itRun(t, hs1, "", "rooms", "join", room); r.code == 0 {
			t.Fatalf("join without --via worked: %+v", r)
		}
		// An empty entry is dropped; the real server still gets used.
		var j struct {
			RoomID string `json:"room_id"`
		}
		mustJSON(t, mustRun(t, hs1, "", "rooms", "join", room, "--via", ","+server2, "--json"), &j)
		if j.RoomID != room {
			t.Fatalf("joined %q, want %q", j.RoomID, room)
		}
		waitMember(t, hs2, room, admin1)
		// hs1 now has the room, including the creator from hs2.
		waitMember(t, hs1, room, admin2)
	})

	t.Run("alias ignores via", func(t *testing.T) {
		// Synapse resolves a remote alias over federation and joins through
		// the servers the lookup returns, so a bogus --via doesn't matter.
		room := publicRoom(t, hs2, "fed alias join")
		local := fmt.Sprintf("fed%d", stamp)
		client(t, hs2, "PUT", "/_matrix/client/v3/directory/room/"+url.PathEscape("#"+local+":"+server2), "application/json",
			[]byte(`{"room_id":"`+room+`"}`), nil)
		user := fmt.Sprintf("@fedalias%d:%s", stamp, server1)
		mustRun(t, hs1, "pass\n", "users", "create", user, "--password-stdin")
		var j struct {
			RoomID string `json:"room_id"`
		}
		mustJSON(t, mustRun(t, hs1, "", "rooms", "join", "#"+local+":"+server2, "--user", user, "--via", "nowhere.invalid", "--json"), &j)
		if j.RoomID != room {
			t.Fatalf("joined %q, want %q", j.RoomID, room)
		}
		waitMember(t, hs2, room, user)
	})

	t.Run("destinations", func(t *testing.T) {
		// hs1 joins a room on hs2 and sends a message there. Synapse tracks a
		// room for a destination once an event goes out in a transaction,
		// which the join handshake alone doesn't do.
		room := publicRoom(t, hs2, "fed destinations")
		mustRun(t, hs1, "", "rooms", "join", room, "--via", server2)
		waitMember(t, hs2, room, admin1)
		client(t, hs1, "PUT", fmt.Sprintf("/_matrix/client/v3/rooms/%s/send/m.room.message/fed%d", url.PathEscape(room), stamp),
			"application/json", []byte(`{"msgtype":"m.text","body":"hello"}`), nil)

		var d map[string]any
		for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(time.Second) {
			var list []map[string]any
			mustJSON(t, mustRun(t, hs1, "", "federation", "destinations", "list", "--search", server2, "--json"), &list)
			// Wait for any startup failure to clear as well.
			if len(list) == 1 && list[0]["destination"] == server2 && list[0]["retry_last_ts"] == float64(0) {
				d = list[0]
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s not in hs1's destinations: %v", server2, list)
			}
		}
		if d["retry_last_ts"] != float64(0) || d["failure_ts"] != nil {
			t.Errorf("healthy destination: %v", d)
		}
		if out := mustRun(t, hs1, "", "federation", "destinations", "list"); !strings.Contains(out, server2) {
			t.Errorf("table missing %s:\n%s", server2, out)
		}
		var got map[string]any
		mustJSON(t, mustRun(t, hs1, "", "federation", "destinations", "get", server2, "--json"), &got)
		if got["destination"] != server2 || got["retry_last_ts"] != float64(0) {
			t.Errorf("get: %v", got)
		}
		for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(time.Second) {
			var rooms []map[string]any
			mustJSON(t, mustRun(t, hs1, "", "federation", "destinations", "rooms", server2, "--json"), &rooms)
			if slices.ContainsFunc(rooms, func(m map[string]any) bool { return m["room_id"] == room }) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s not in rooms for %s: %v", room, server2, rooms)
			}
		}
		// A healthy server has no backoff to clear.
		if r := itRun(t, hs1, "", "federation", "destinations", "reset", server2); r.code != exitError || !strings.Contains(r.stderr, "no retry wait to reset") {
			t.Errorf("reset healthy: %+v", r)
		}

		// A server name that doesn't resolve fails at once and is backed off from.
		dead := fmt.Sprintf("fed%d.invalid", stamp)
		client(t, hs1, "POST", "/_matrix/client/v3/keys/query", "application/json",
			[]byte(`{"device_keys":{"@x:`+dead+`":[]}}`), nil)
		for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(time.Second) {
			var failing []map[string]any
			mustJSON(t, mustRun(t, hs1, "", "federation", "destinations", "list", "--failing", "--json"), &failing)
			if slices.ContainsFunc(failing, func(m map[string]any) bool { return m["destination"] == dead }) {
				if slices.ContainsFunc(failing, func(m map[string]any) bool { return m["destination"] == server2 }) {
					t.Errorf("%s listed as failing: %v", server2, failing)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s never backed off: %v", dead, failing)
			}
		}
		if out := squash(mustRun(t, hs1, "", "federation", "destinations", "get", dead)); !strings.Contains(out, "failing: yes") {
			t.Errorf("get dead:\n%s", out)
		}
		if out := mustRun(t, hs1, "", "federation", "destinations", "reset", dead); !strings.Contains(out, "reset retry timing for "+dead) {
			t.Errorf("reset: %s", out)
		}
		// Nothing is queued for the dead server, so the reset doesn't make it fail again.
		got = nil
		mustJSON(t, mustRun(t, hs1, "", "federation", "destinations", "get", dead, "--json"), &got)
		if got["retry_last_ts"] != float64(0) || got["failure_ts"] != nil {
			t.Errorf("after reset: %v", got)
		}
		if r := itRun(t, hs1, "", "federation", "destinations", "get", fmt.Sprintf("never%d.invalid", stamp)); r.code != exitNotFound {
			t.Errorf("unknown: %+v", r)
		}
	})
}

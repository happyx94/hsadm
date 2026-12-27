//go:build integration

package cli

// Joins rooms across two federating Synapse servers with --via. CI starts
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
}

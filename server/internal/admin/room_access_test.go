package admin_test

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kisshot/falky/server/internal/admin"
	"github.com/kisshot/falky/server/internal/api"
	"github.com/kisshot/falky/server/internal/platform"
	"github.com/kisshot/falky/server/internal/rooms"
	"github.com/kisshot/falky/server/internal/voice"
	"github.com/kisshot/falky/server/internal/voice/voicetest"
)

// endings records the room access endings the handler announces.
type endings struct {
	mu  sync.Mutex
	got []string
}

func (e *endings) RoomAccessEnded(roomID string, reason api.RoomAccessEndedReason, identityIDs ...string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, id := range identityIDs {
		e.got = append(e.got, fmt.Sprintf("%s %s %s", roomID, reason, id))
	}
}

func (e *endings) RoomRestored(room rooms.Room, holders []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.got = append(e.got, fmt.Sprintf("%s restored %s %q", room.ID, room.Name, holders))
}

func (e *endings) list() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.got)
}

const (
	alice = "01JBX6Z8Q3M5W2K7R9T4V1C0DE"
	rita  = "01JBX9D6P4G8J0M2Q5S7V9XZAB"
	club  = "01JBX7A2K9D4F6H8M0P3R5T7VW"
)

// bookClub stores Alice's private room club, to which the room guest Rita has
// room access too.
func bookClub(t *testing.T, deps admin.Deps) {
	t.Helper()
	now := time.Now()
	hash := sha256.Sum256([]byte("room-secret"))
	if err := deps.DB.Write(t.Context(), func(tx *sql.Tx) error {
		for _, s := range []struct {
			query string
			args  []any
		}{
			{"INSERT INTO identities(id,name,created_at) VALUES(?,'Alice',?)", []any{alice, now.UTC().Format(time.RFC3339Nano)}},
			{"INSERT INTO accounts(identity_id,name_key,created_at) VALUES(?,'alice',?)", []any{alice, now.Unix()}},
			{"INSERT INTO identities(id,name,created_at) VALUES(?,'Rita',?)", []any{rita, now.UTC().Format(time.RFC3339Nano)}},
			{"INSERT INTO rooms(id,name,created_at) VALUES(?,'private '||?,?)", []any{club, club, now.UTC().Format(time.RFC3339Nano)}},
			{"INSERT INTO private_rooms(room_id,name,creator_id,link_secret,link_hash,created_at,last_used_at) VALUES(?,'Book club',?,'room-secret',?,?,?)", []any{club, alice, hash[:], now.Unix(), now.Unix()}},
			{"INSERT INTO room_access(identity_id,room_id,granted_at) VALUES(?,?,?)", []any{alice, club, now.Unix()}},
			{"INSERT INTO room_access(identity_id,room_id,granted_at) VALUES(?,?,?)", []any{rita, club, now.Unix()}},
		} {
			if _, err := tx.ExecContext(t.Context(), s.query, s.args...); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestTheOperatorRemovingRoomAccessEndsItAndItsVoiceAtOnce(t *testing.T) {
	deps := newDeps(t)
	bookClub(t, deps)
	lk := voicetest.New()
	inVoice := lk.AddParticipant(club, rita)
	deps.Voice = newVoice(lk, deps.Identity, deps.Rooms, deps.DB)
	var ended endings
	deps.Events = &ended
	var logs strings.Builder
	deps.Logger = platform.NewLogger(&logs, 0)
	path := filepath.Join(t.TempDir(), "admin.sock")
	serve(t, listen(t, path), deps)
	client := admin.NewClient(path)

	if err := client.RemoveRoomAccess(t.Context(), club, rita); err != nil {
		t.Fatalf("RemoveRoomAccess: %v", err)
	}
	if got, want := ended.list(), []string{club + " access_removed " + rita}; !slices.Equal(got, want) {
		t.Errorf("room access endings = %q, want %q", got, want)
	}
	if got := lk.Removed(); !slices.Equal(got, []voice.Participant{inVoice}) {
		t.Errorf("removed from voice %+v, want %+v", got, inVoice)
	}
	access, err := client.RoomAccess(t.Context(), club)
	if err != nil || len(access.Holders) != 1 || len(access.Blocked) != 1 || access.Blocked[0].ID != rita {
		t.Fatalf("RoomAccess = %+v, %v; want Alice holding room access and Rita blocked", access, err)
	}
	// Removing again changes nothing and announces nothing.
	if err := client.RemoveRoomAccess(t.Context(), club, rita); err != nil || len(ended.list()) != 1 {
		t.Errorf("removing again = %v, endings %q", err, ended.list())
	}
	if err := client.RemoveRoomAccess(t.Context(), club, alice); err == nil || !strings.Contains(err.Error(), "room creator") {
		t.Errorf("removing the room creator = %v, want it refused", err)
	}
	for range 2 {
		if err := client.AllowRoomAccess(t.Context(), club, rita); err != nil {
			t.Fatalf("AllowRoomAccess: %v", err)
		}
	}
	if access, err := client.RoomAccess(t.Context(), club); err != nil || len(access.Blocked) != 0 || len(access.Holders) != 1 {
		t.Errorf("RoomAccess after allowing = %+v, %v; want no one blocked and Rita without room access", access, err)
	}
	// Only the calls that changed something are logged.
	for _, msg := range []string{"room access removed", "room access allowed again"} {
		if n := strings.Count(logs.String(), `"msg":"`+msg+`"`); n != 1 {
			t.Errorf("logs hold %d lines %q, want 1:\n%s", n, msg, logs.String())
		}
	}
}

func TestTheOperatorReplacingARoomLinkEndsRoomGuestsRoomAccess(t *testing.T) {
	deps := newDeps(t)
	bookClub(t, deps)
	var ended endings
	deps.Events = &ended
	deps.PublicOrigin = "https://falky.example"
	path := filepath.Join(t.TempDir(), "admin.sock")
	serve(t, listen(t, path), deps)
	client := admin.NewClient(path)

	link, err := client.RoomLink(t.Context(), club)
	if err != nil || link != "https://falky.example/#room=room-secret" {
		t.Fatalf("RoomLink = %q, %v", link, err)
	}
	replaced, err := client.ReplaceRoomLink(t.Context(), club)
	if err != nil || replaced == link || !strings.HasPrefix(replaced, "https://falky.example/#room=") {
		t.Fatalf("ReplaceRoomLink = %q, %v; want a new link", replaced, err)
	}
	if got, want := ended.list(), []string{club + " link_replaced " + rita}; !slices.Equal(got, want) {
		t.Errorf("room access endings = %q, want %q", got, want)
	}
	if now, err := client.RoomLink(t.Context(), club); err != nil || now != replaced {
		t.Errorf("RoomLink after replacing = %q, %v; want %q", now, err, replaced)
	}
}

func TestRoomAccessCommandsAnswerForPrivateRoomsOnly(t *testing.T) {
	deps := newDeps(t)
	lounge, err := deps.Rooms.Create(t.Context(), "Lounge")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "admin.sock")
	serve(t, listen(t, path), deps)
	client := admin.NewClient(path)

	for _, id := range []string{lounge.ID, club} {
		calls := map[string]error{}
		_, calls["RoomAccess"] = client.RoomAccess(t.Context(), id)
		_, calls["RoomLink"] = client.RoomLink(t.Context(), id)
		_, calls["ReplaceRoomLink"] = client.ReplaceRoomLink(t.Context(), id)
		calls["RemoveRoomAccess"] = client.RemoveRoomAccess(t.Context(), id, rita)
		calls["AllowRoomAccess"] = client.AllowRoomAccess(t.Context(), id, rita)
		for name, err := range calls {
			if err == nil || !strings.Contains(err.Error(), "no private room has the ID") {
				t.Errorf("%s of %s = %v, want it unknown", name, id, err)
			}
		}
	}
}

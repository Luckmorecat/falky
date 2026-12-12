package admin_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kisshot/falky/server/internal/admin"
	"github.com/kisshot/falky/server/internal/httpapi"
	"github.com/kisshot/falky/server/internal/platform"
	"github.com/kisshot/falky/server/internal/voice"
	"github.com/kisshot/falky/server/internal/voice/voicetest"
)

func TestTheOperatorRemovesAndRestoresAPrivateRoomWithItsRoomAccess(t *testing.T) {
	deps := newDeps(t)
	bookClub(t, deps)
	lk := voicetest.New()
	inVoice := lk.AddParticipant(club, rita)
	deps.Voice = newVoice(lk, deps.Identity, deps.Rooms, deps.DB)
	var events endings
	deps.Events = &events
	var logs strings.Builder
	deps.Logger = platform.NewLogger(&logs, 0)
	lifecycle := &httpapi.Lifecycle{Enforce: httpapi.Enforcer(httpapi.Events{}, deps.Voice)}
	deps.Lifecycle = lifecycle
	path := filepath.Join(t.TempDir(), "admin.sock")
	serve(t, listen(t, path), deps)
	client := admin.NewClient(path)

	if err := client.RemoveRoom(t.Context(), club); err != nil {
		t.Fatalf("RemoveRoom: %v", err)
	}
	if got, want := events.list(), []string{club + " room_removed " + alice, club + " room_removed " + rita}; !slices.Equal(got, want) {
		t.Errorf("events = %q, want %q", got, want)
	}
	if got := lk.Removed(); !slices.Equal(got, []voice.Participant{inVoice}) {
		t.Errorf("removed from voice %+v, want %+v", got, inVoice)
	}
	if err := client.RemoveRoom(t.Context(), club); err == nil || !strings.Contains(err.Error(), "no room that is not removed") {
		t.Errorf("removing again = %v, want it refused", err)
	}
	// While removed, the room is no longer managed.
	if _, err := client.RoomAccess(t.Context(), club); err == nil || !strings.Contains(err.Error(), "no private room has the ID") {
		t.Errorf("RoomAccess of the removed room = %v, want it unknown", err)
	}
	removed, err := client.RemovedRooms(t.Context())
	if err != nil || len(removed.Rooms) != 1 || removed.Rooms[0].ID != club || !removed.Rooms[0].Private || removed.Rooms[0].CreatorName != "Alice" {
		t.Fatalf("RemovedRooms = %+v, %v; want the book club", removed, err)
	}

	if _, err := client.RestoreRoom(t.Context(), club, "Another name"); err == nil || !strings.Contains(err.Error(), "own name") {
		t.Errorf("restoring a private room under another name = %v, want it refused", err)
	}
	// The restore waits on the lifecycle gate, which a removal holds until it
	// has told those who lost the room.
	lifecycle.Lock()
	type result struct {
		name string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		name, err := client.RestoreRoom(t.Context(), club, "")
		done <- result{name, err}
	}()
	// Nothing reports that the request is waiting on the gate. Were it slower
	// than this, the test would still pass.
	time.Sleep(200 * time.Millisecond)
	if got := events.list(); len(got) != 2 {
		t.Errorf("events while the gate is held = %q, want no restore yet", got)
	}
	lifecycle.Unlock()
	restored := <-done
	if restored.err != nil || restored.name != "Book club" {
		t.Fatalf("RestoreRoom = %q, %v", restored.name, restored.err)
	}
	if got := events.list(); len(got) != 3 || got[2] != club+` restored Book club ["`+alice+`" "`+rita+`"]` {
		t.Errorf("events after the restore = %q, want Alice and Rita told", got)
	}
	if access, err := client.RoomAccess(t.Context(), club); err != nil || len(access.Holders) != 2 {
		t.Errorf("RoomAccess after the restore = %+v, %v; want Alice and Rita", access, err)
	}
	if _, err := client.RestoreRoom(t.Context(), club, ""); err == nil || !strings.Contains(err.Error(), "no removed room") {
		t.Errorf("restoring again = %v, want it refused", err)
	}
	for _, msg := range []string{"operator removed room", "operator restored room"} {
		if n := strings.Count(logs.String(), `"msg":"`+msg+`"`); n != 1 {
			t.Errorf("logs hold %d lines %q, want 1:\n%s", n, msg, logs.String())
		}
	}
	if strings.Contains(logs.String(), "room-secret") {
		t.Error("logs reveal the room link")
	}
}

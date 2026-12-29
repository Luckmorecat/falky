package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/kisshot/falky/server/internal/admin"
	"github.com/kisshot/falky/server/internal/api"
	"github.com/kisshot/falky/server/internal/attachments"
	"github.com/kisshot/falky/server/internal/realtime"
	"github.com/kisshot/falky/server/internal/rooms"
)

// wipe wipes the room roomID as b through the public API and fails the test
// unless it answers 204.
func wipe(t *testing.T, b browser, roomID string) {
	t.Helper()
	res, err := b.api.WipeRoomWithResponse(t.Context(), roomID)
	if err != nil {
		t.Fatalf("WipeRoom: %v", err)
	}
	if res.StatusCode() != http.StatusNoContent {
		t.Fatalf("WipeRoom(%s) = %d %s, want 204", roomID, res.StatusCode(), res.Body)
	}
}

// lastUsed is when the private room roomID was last used, in Unix seconds.
func (p publicServer) lastUsed(t *testing.T, roomID string) int64 {
	t.Helper()
	var at int64
	if err := p.db.Read().QueryRowContext(t.Context(), "SELECT last_used_at FROM private_rooms WHERE room_id=?", roomID).Scan(&at); err != nil {
		t.Fatalf("last use of %s: %v", roomID, err)
	}
	return at
}

// wantGone fails the test unless the room roomID answers b as a room that
// does not exist, and its room link with secret answers invalid_link.
func (p publicServer) wantGone(t *testing.T, b browser, roomID, secret string) {
	t.Helper()
	p.wantMissing(t, b, roomID, "the wiped room")
	preview, err := p.browser(t).PreviewRoomLinkWithResponse(t.Context(), api.RoomLinkSecret{Secret: secret})
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, "previewing the wiped room's link", preview.StatusCode(), preview.Body, http.StatusForbidden, "invalid_link")
	opened, err := b.api.OpenRoomLinkWithResponse(t.Context(), api.RoomLinkSecret{Secret: secret})
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, "opening the wiped room's link", opened.StatusCode(), opened.Body, http.StatusForbidden, "invalid_link")
	entered, err := p.browser(t).EnterByRoomLinkWithResponse(t.Context(), api.RoomLinkEntry{Secret: secret, Name: "Newcomer"})
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, "entering by the wiped room's link", entered.StatusCode(), entered.Body, http.StatusForbidden, "invalid_link")
}

// wantMissing fails the test unless the room roomID, described as what,
// answers b's room-scoped calls as a room that does not exist and is not in
// b's room list.
func (p publicServer) wantMissing(t *testing.T, b browser, roomID, what string) {
	t.Helper()
	const missingRoom, missingMessage = "01JBX7A2K9D4F6H8M0P3R5T7VW", "01JBX8C4N2F6H8K0P3R5T7W9YZ"
	for _, call := range roomScopedCalls(t, p) {
		status, body := call.do(b, roomID, missingMessage)
		wantStatus, wantBody := call.do(b, missingRoom, missingMessage)
		if status != wantStatus || errorCode(body) != errorCode(wantBody) || status < 400 {
			t.Errorf("%s on %s = %d %s; for a missing room %d %s", call.name, what, status, body, wantStatus, wantBody)
		}
	}
	if _, ok := listed(t, b)[roomID]; ok {
		t.Errorf("%s is still listed", what)
	}
}

// replaceLink replaces the room link of the private room roomID as its room
// creator b.
func replaceLink(t *testing.T, b browser, roomID string) {
	t.Helper()
	if r, err := b.api.ReplaceRoomLinkWithResponse(t.Context(), roomID); err != nil || r.StatusCode() != http.StatusOK {
		t.Fatalf("ReplaceRoomLink = %v, %v", r, err)
	}
}

// closedWithout reads ws until it closes with realtime.StatusRevoked, and
// fails the test if an event of type unwanted comes first.
func closedWithout(t *testing.T, ws *websocket.Conn, unwanted api.EventType) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			if websocket.CloseStatus(err) != realtime.StatusRevoked {
				t.Fatalf("close = %v, want %v", err, realtime.StatusRevoked)
			}
			return
		}
		var e api.Event
		if err := json.Unmarshal(data, &e); err != nil {
			t.Fatalf("event %s: %v", data, err)
		}
		if e.Type == unwanted {
			t.Errorf("%s came before the close: %s", unwanted, data)
		}
	}
}

// wantRemoved fails the test, as what, unless the identity of b is gone with
// its session.
func (p publicServer) wantRemoved(t *testing.T, what string, b browser) {
	t.Helper()
	gone, err := b.api.GetMeWithResponse(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, what, gone.StatusCode(), gone.Body, http.StatusUnauthorized, "visitor_required")
	if n := p.count(t, "SELECT count(*) FROM identities WHERE id='"+b.id+"'"); n != 0 {
		t.Errorf("%s: identity has %d rows, want none", what, n)
	}
}

// files are the attachment files on disk of the attachment id.
func (p publicServer) files(t *testing.T, id string) []string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(p.attachmentRoot, "objects", id+".*"))
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// wantRoomContent fails the test unless each table that holds a room's
// content has rows of the room roomID, when present, or none, when not.
func (p publicServer) wantRoomContent(t *testing.T, roomID string, present bool) {
	t.Helper()
	for _, query := range []string{
		"SELECT count(*) FROM rooms WHERE id='" + roomID + "'",
		"SELECT count(*) FROM private_rooms WHERE room_id='" + roomID + "'",
		"SELECT count(*) FROM messages WHERE room_id='" + roomID + "'",
		"SELECT count(*) FROM message_reactions WHERE message_id IN (SELECT id FROM messages WHERE room_id='" + roomID + "')",
		"SELECT count(*) FROM attachments WHERE room_id='" + roomID + "'",
	} {
		if got := p.count(t, query); (got > 0) != present {
			t.Errorf("%s = %d, want %s", query, got, map[bool]string{true: "some", false: "none"}[present])
		}
	}
}

func TestPostingAMessageIsWhatUsesAPrivateRoom(t *testing.T) {
	p := startPublic(t, 100)
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	secret := secretOf(t, bookClub.Link)
	rita, _ := p.roomGuest(t, secret, "Rita")
	created := p.lastUsed(t, bookClub.Room.Id)

	p.clock.Advance(24 * time.Hour)
	p.connectLive(t, rita.http)
	history(t, rita.api, bookClub.Room.Id, api.ListMessagesParams{})
	listed(t, rita)
	openRoomLink(t, rita, secret)
	openRoomLink(t, p.account(t, "Bob", false), secret)
	if preview, err := p.browser(t).PreviewRoomLinkWithResponse(t.Context(), api.RoomLinkSecret{Secret: secret}); err != nil || preview.StatusCode() != http.StatusOK {
		t.Fatalf("PreviewRoomLink = %v, %v", preview, err)
	}
	if got := p.lastUsed(t, bookClub.Room.Id); got != created {
		t.Errorf("last use after reading, opening and a live connection = %d, want %d as created", got, created)
	}

	p.clock.Advance(24 * time.Hour)
	posted(t, rita.api, bookClub.Room.Id, "hello", "hello")
	now := p.clock.Now().Unix()
	if got := p.lastUsed(t, bookClub.Room.Id); got != now {
		t.Errorf("last use after a message = %d, want %d", got, now)
	}
	if got := listed(t, alice)[bookClub.Room.Id].WipesAt; got == nil || !got.Equal(time.Unix(now, 0).Add(testIdlePeriod)) {
		t.Errorf("wipesAt after a message = %v, want the idle period after it", got)
	}
}

func TestTheRecurringPassWipesOnlyRoomsUnusedForTheIdlePeriod(t *testing.T) {
	p := startPublic(t, 100)
	alice := p.account(t, "Alice", true)
	bob := p.account(t, "Bob", false)
	idle := createPrivate(t, alice, "Idle")
	posting := createPrivate(t, alice, "Posting")
	talking := createPrivate(t, alice, "Talking")
	joining := createPrivate(t, alice, "Joining")
	// Alice is in Talking's voice; Bob holds a grant for Joining's and has not
	// arrived, so only his grant shows it.
	p.inVoice(t, alice.api, api.Visitor{Id: alice.id}, talking.Room.Id)
	openRoomLink(t, bob, secretOf(t, joining.Link))
	joinedVoice(t, bob.api, joining.Room.Id)

	p.clock.Advance(testIdlePeriod - time.Hour)
	posted(t, alice.api, posting.Room.Id, "still-here", "still here")
	p.clock.Advance(time.Hour)
	if err := p.wipes.Sweep(t.Context()); err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	rooms := listed(t, alice)
	if _, ok := rooms[idle.Room.Id]; ok {
		t.Error("the room unused for the idle period was not wiped")
	}
	p.wantRoomContent(t, idle.Room.Id, false)
	for name, room := range map[string]api.CreatedPrivateRoom{"posted in": posting, "with someone in its voice": talking, "with a voice grant": joining} {
		if _, ok := rooms[room.Room.Id]; !ok {
			t.Errorf("the room %s was wiped", name)
		}
	}
	if got, now := p.lastUsed(t, talking.Room.Id), p.clock.Now().Unix(); got != now {
		t.Errorf("last use of the room with someone in its voice = %d, want the pass's time %d", got, now)
	}

	p.clock.Advance(testIdlePeriod)
	if err := p.wipes.Sweep(t.Context()); err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	rooms = listed(t, alice)
	if _, ok := rooms[posting.Room.Id]; ok {
		t.Error("the room unused for the idle period since its last message was not wiped")
	}
	for name, room := range map[string]api.CreatedPrivateRoom{"with someone in its voice": talking, "with a voice grant": joining} {
		if _, ok := rooms[room.Room.Id]; !ok {
			t.Errorf("the room %s was wiped", name)
		}
	}
}

func TestAWipeRemovesTheRoomAndEverythingInIt(t *testing.T) {
	p := startPublicAttachments(t, 100, 100, nil)
	lounge := p.createRoom(t, "Lounge")
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	id, secret := bookClub.Room.Id, secretOf(t, bookClub.Link)
	bob := p.account(t, "Bob", false)
	openRoomLink(t, bob, secret)
	rita, _ := p.roomGuest(t, secret, "Rita")

	first := posted(t, alice.api, id, "first", "first words")
	reply, err := rita.api.PostMessageWithResponse(t.Context(), id, api.PostMessageRequest{RequestKey: "reply", Body: "an answer", ReplyTo: first.Id})
	if err != nil || reply.StatusCode() != http.StatusCreated {
		t.Fatalf("reply = %v, %v", reply, err)
	}
	if r, err := bob.api.AddReactionWithResponse(t.Context(), id, first.Id, api.MessageReactionHeart); err != nil || r.StatusCode() >= 300 {
		t.Fatalf("AddReaction = %v, %v", r, err)
	}
	file := postedAttachment(t, p, rita, id, "notes.txt")
	draft := uploadDraft(t, p, alice.http, id, "draft.txt", []byte("never sent"))
	elsewhere := postedAttachment(t, p, bob, lounge.ID, "lounge.txt")
	participant := p.inVoice(t, bob.api, api.Visitor{Id: bob.id}, id)
	aliceLive, bobLive := p.connectLive(t, alice.http), p.connectLive(t, bob.http)

	wipe(t, alice, id)

	for name, ws := range map[string]*websocket.Conn{"the room creator": aliceLive, "an account with room access": bobLive} {
		e := nextOf(t, ws, api.EventTypeRoomAccessEnded)
		if ended, err := e.Payload.AsRoomAccessEnded(); err != nil || ended.RoomId != id || ended.Reason != api.RoomAccessEndedReasonWiped {
			t.Errorf("%s got room.access.ended %+v, %v; want the room wiped", name, ended, err)
		}
	}
	if !slices.Contains(p.livekit.Removed(), participant) {
		t.Errorf("removed from voice %+v, want the participant in the wiped room", p.livekit.Removed())
	}
	for _, query := range []string{
		"SELECT count(*) FROM voice_grants WHERE room_id='" + id + "' AND revoked=0",
		"SELECT count(*) FROM room_access WHERE room_id='" + id + "'",
	} {
		if n := p.count(t, query); n != 0 {
			t.Errorf("%s = %d, want 0", query, n)
		}
	}
	p.wantRoomContent(t, id, false)
	for _, attachment := range []string{file, draft.Id} {
		if found := p.files(t, attachment); len(found) != 0 {
			t.Errorf("files of the wiped room left on disk: %v", found)
		}
	}
	if found := p.files(t, elsewhere); len(found) == 0 {
		t.Error("the lounge's file went with the wiped room")
	}
	if n := p.count(t, "SELECT coalesce(sum(reserved),0) FROM attachments"); n != len("contents of lounge.txt") {
		t.Errorf("bytes charged to the quotas after the wipe = %d, want only the lounge's file", n)
	}
	p.wantGone(t, bob, id, secret)
	if got := history(t, bob.api, lounge.ID, api.ListMessagesParams{}); len(got) != 1 {
		t.Errorf("lounge history after the wipe = %+v, want its message", got)
	}
}

func TestAWipeThatStopsPartWayLeavesTheRoomGoneAndFinishesWhenRunAgain(t *testing.T) {
	var failing atomic.Bool
	p := startPublicAttachments(t, 100, 100, []attachments.Option{attachments.WithFileRemover(func(path string) error {
		if failing.Load() {
			return errors.New("the disk refuses")
		}
		return os.Remove(path)
	})})
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	id, secret := bookClub.Room.Id, secretOf(t, bookClub.Link)
	bob := p.account(t, "Bob", false)
	openRoomLink(t, bob, secret)
	first := posted(t, bob.api, id, "first", "first words")
	if r, err := bob.api.AddReactionWithResponse(t.Context(), id, first.Id, api.MessageReactionHeart); err != nil || r.StatusCode() >= 300 {
		t.Fatalf("AddReaction = %v, %v", r, err)
	}
	file := postedAttachment(t, p, bob, id, "notes.txt")
	bobLive := p.connectLive(t, bob.http)
	operator := p.adminClient(t)

	failing.Store(true)
	wipe(t, alice, id)
	nextOf(t, bobLive, api.EventTypeRoomAccessEnded)
	p.wantGone(t, bob, id, secret)
	p.wantRoomContent(t, id, true)
	if len(p.files(t, file)) == 0 {
		t.Fatal("the file went although removing it failed")
	}
	list, err := operator.PrivateRooms(t.Context())
	if err != nil || len(list) != 1 || list[0].ID != id || !list[0].Wiping {
		t.Errorf("private rooms = %+v, %v; want the room, still being wiped", list, err)
	}
	again, err := alice.api.WipeRoomWithResponse(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, "the room creator wiping it again", again.StatusCode(), again.Body, http.StatusNotFound, "room_not_found")
	if err := operator.WipeRoom(t.Context(), id); err == nil || !strings.Contains(err.Error(), "stopped part-way") {
		t.Errorf("the operator wiping it again while removal fails = %v, want it reported unfinished", err)
	}
	p.wantRoomContent(t, id, true)

	failing.Store(false)
	if err := p.wipes.Sweep(t.Context()); err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	p.wantRoomContent(t, id, false)
	if found := p.files(t, file); len(found) != 0 {
		t.Errorf("files left after the wipe finished: %v", found)
	}
	if list, err := operator.PrivateRooms(t.Context()); err != nil || len(list) != 0 {
		t.Errorf("private rooms after the wipe finished = %+v, %v; want none", list, err)
	}
}

func TestAWipeInterruptedAfterItsFirstStepIsFinishedByTheNextPass(t *testing.T) {
	p := startPublicAttachments(t, 100, 100, nil)
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	id, secret := bookClub.Room.Id, secretOf(t, bookClub.Link)
	bob := p.account(t, "Bob", false)
	openRoomLink(t, bob, secret)
	first := posted(t, bob.api, id, "first", "first words")
	if r, err := bob.api.AddReactionWithResponse(t.Context(), id, first.Id, api.MessageReactionHeart); err != nil || r.StatusCode() >= 300 {
		t.Fatalf("AddReaction = %v, %v", r, err)
	}
	file := postedAttachment(t, p, bob, id, "notes.txt")

	// The server stops once the first step's transaction commits, before any
	// content goes.
	if _, err := p.rooms.BeginWipe(t.Context(), id, rooms.WipeByOperator(), func(context.Context, *sql.Tx, []string) ([]string, error) { return nil, nil }); err != nil {
		t.Fatalf("BeginWipe: %v", err)
	}
	p.wantGone(t, bob, id, secret)
	p.wantRoomContent(t, id, true)

	if err := p.wipes.Sweep(t.Context()); err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	p.wantRoomContent(t, id, false)
	if found := p.files(t, file); len(found) != 0 {
		t.Errorf("files left after the wipe finished: %v", found)
	}
}

func TestOnlyTheRoomCreatorWipesTheRoom(t *testing.T) {
	p := startPublic(t, 100)
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	secret := secretOf(t, bookClub.Link)
	bob := p.account(t, "Bob", true)
	openRoomLink(t, bob, secret)
	rita, _ := p.roomGuest(t, secret, "Rita")
	gus := p.guest(t, "Gus")

	for name, tc := range map[string]struct {
		b          browser
		wantStatus int
		wantCode   string
	}{
		"an account with room access": {bob, http.StatusForbidden, "not_room_creator"},
		"a room guest":                {rita, http.StatusForbidden, "not_room_creator"},
		"a guest without room access": {gus, http.StatusNotFound, "room_not_found"},
		"no visitor":                  {browser{api: p.browser(t)}, http.StatusUnauthorized, "visitor_required"},
	} {
		res, err := tc.b.api.WipeRoomWithResponse(t.Context(), bookClub.Room.Id)
		if err != nil {
			t.Fatal(err)
		}
		wantError(t, name+" wiping the room", res.StatusCode(), res.Body, tc.wantStatus, tc.wantCode)
	}
	if _, ok := listed(t, alice)[bookClub.Room.Id]; !ok {
		t.Fatal("the room went after refused wipes")
	}
	wipe(t, alice, bookClub.Room.Id)
	again, err := alice.api.WipeRoomWithResponse(t.Context(), bookClub.Room.Id)
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, "wiping the wiped room", again.StatusCode(), again.Body, http.StatusNotFound, "room_not_found")
}

func TestTheOperatorListsAndWipesPrivateRooms(t *testing.T) {
	p := startPublic(t, 100)
	operator := p.adminClient(t)
	lounge := p.createRoom(t, "Lounge")
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	created := time.Unix(p.lastUsed(t, bookClub.Room.Id), 0)
	garden := createPrivate(t, alice, "Garden")
	p.clock.Advance(time.Hour)
	posted(t, alice.api, garden.Room.Id, "hello", "hello")
	used := time.Unix(p.clock.Now().Unix(), 0)

	list, err := operator.PrivateRooms(t.Context())
	if err != nil {
		t.Fatalf("PrivateRooms: %v", err)
	}
	want := []admin.PrivateRoom{
		{PrivateRoomInfo: rooms.PrivateRoomInfo{ID: bookClub.Room.Id, Name: "Book club", CreatorID: alice.id, LastUsed: created, WipesAt: created.Add(testIdlePeriod)}, CreatorName: "Alice"},
		{PrivateRoomInfo: rooms.PrivateRoomInfo{ID: garden.Room.Id, Name: "Garden", CreatorID: alice.id, LastUsed: used, WipesAt: used.Add(testIdlePeriod)}, CreatorName: "Alice"},
	}
	if len(list) != len(want) {
		t.Fatalf("private rooms = %+v, want %+v", list, want)
	}
	for i, got := range list {
		w := want[i]
		if got.ID != w.ID || got.Name != w.Name || got.CreatorID != w.CreatorID || got.CreatorName != w.CreatorName || !got.LastUsed.Equal(w.LastUsed) || !got.WipesAt.Equal(w.WipesAt) || got.Wiping {
			t.Errorf("private room %d = %+v, want %+v", i, got, w)
		}
	}

	if err := operator.WipeRoom(t.Context(), bookClub.Room.Id); err != nil {
		t.Fatalf("WipeRoom: %v", err)
	}
	if list, err := operator.PrivateRooms(t.Context()); err != nil || len(list) != 1 || list[0].ID != garden.Room.Id {
		t.Errorf("private rooms after the wipe = %+v, %v; want only the garden", list, err)
	}
	if _, ok := listed(t, alice)[bookClub.Room.Id]; ok {
		t.Error("the wiped room is still listed for its room creator")
	}
	for name, roomID := range map[string]string{"an ordinary room": lounge.ID, "a wiped room": bookClub.Room.Id, "a missing room": "01JBX7A2K9D4F6H8M0P3R5T7VW"} {
		if err := operator.WipeRoom(t.Context(), roomID); err == nil || !strings.Contains(err.Error(), "no private room or removed room has the ID") {
			t.Errorf("wiping %s = %v, want neither a private room nor a removed room", name, err)
		}
	}
}

func TestAWipeRemovesTheRoomGuestsItLeavesWithNothing(t *testing.T) {
	p := startPublicAttachments(t, 100, 100, nil)
	alice := p.account(t, "Alice", true)
	bookClub, garden, attic := createPrivate(t, alice, "Book club"), createPrivate(t, alice, "Garden"), createPrivate(t, alice, "Attic")
	secret := secretOf(t, bookClub.Link)
	// Rita has nothing outside the book club.
	rita, _ := p.roomGuest(t, secret, "Rita")
	posted(t, rita.api, bookClub.Room.Id, "rita", "Rita's words")
	postedAttachment(t, p, rita, bookClub.Room.Id, "rita.txt")
	uploadDraft(t, p, rita.http, bookClub.Room.Id, "unsent.txt", []byte("unsent"))
	// Rosa keeps room access to the garden.
	rosa, _ := p.roomGuest(t, secret, "Rosa")
	openRoomLink(t, rosa, secretOf(t, garden.Link))
	// Rhea lost the attic by a replaced link but still has her message there;
	// Rory lost it too, and has only a draft attachment he never posted there.
	rhea, _ := p.roomGuest(t, secretOf(t, attic.Link), "Rhea")
	posted(t, rhea.api, attic.Room.Id, "rhea", "Rhea's words")
	rory, _ := p.roomGuest(t, secretOf(t, attic.Link), "Rory")
	uploadDraft(t, p, rory.http, attic.Room.Id, "rory.txt", []byte("never sent"))
	replaceLink(t, alice, attic.Room.Id)
	openRoomLink(t, rhea, secret)
	// Gus has server access.
	gus := p.guest(t, "Gus")
	openRoomLink(t, gus, secret)
	// Rita's synced preferences go with her identity.
	if saved, err := rita.api.SetMyPreferencesWithResponse(t.Context(), api.PreferenceValues{
		Theme: api.PreferenceValuesThemeDark, Language: api.PreferenceValuesLanguageSystem, OrbLight: api.PreferenceValuesOrbLightFlat,
		AwayMinutes: api.PreferenceValuesAwayMinutesN10,
		Shortcuts: api.Shortcuts{
			Mute: api.Shortcut{Code: "KeyM", Label: "M"}, Deafen: api.Shortcut{Code: "KeyD", Label: "D"}, Camera: api.Shortcut{Code: "KeyV", Label: "V"},
			PushToTalk: api.Shortcut{Code: "Space", Label: "Space"}, Leave: api.Shortcut{Code: "KeyL", Label: "L"},
		},
	}); err != nil || saved.JSON200 == nil {
		t.Fatalf("Rita's preferences = %v, %v", saved, err)
	}
	ritaLive, rosaLive := p.connectLive(t, rita.http), p.connectLive(t, rosa.http)

	wipe(t, alice, bookClub.Room.Id)

	e := nextOf(t, ritaLive, api.EventTypeRoomAccessEnded)
	if ended, err := e.Payload.AsRoomAccessEnded(); err != nil || ended.RoomId != bookClub.Room.Id || ended.Reason != api.RoomAccessEndedReasonWiped {
		t.Errorf("Rita's last event = %+v, %v; want room.access.ended for the wiped room", ended, err)
	}
	readClosed(t, ritaLive, realtime.StatusRevoked)
	gone, err := rita.api.GetMeWithResponse(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, "Rita after the wipe", gone.StatusCode(), gone.Body, http.StatusUnauthorized, "visitor_required")
	for _, table := range []string{"identities WHERE id", "sessions WHERE identity_id", "profiles WHERE identity_id", "preferences WHERE identity_id"} {
		if n := p.count(t, "SELECT count(*) FROM "+table+"='"+rita.id+"'"); n != 0 {
			t.Errorf("%s of Rita after the wipe: %d rows, want none", table, n)
		}
	}

	nextOf(t, rosaLive, api.EventTypeRoomAccessEnded)
	sentinel(t, rosaLive, rosa)
	for name, b := range map[string]browser{"Rosa": rosa, "Rhea": rhea, "Rory": rory, "Gus": gus} {
		if got := me(t, b.api); got.Id != b.id {
			t.Errorf("%s after the wipe = %+v, want the same identity", name, got)
		}
	}
	if got := history(t, alice.api, attic.Room.Id, api.ListMessagesParams{}); len(got) != 1 || got[0].AuthorId != rhea.id {
		t.Errorf("attic history = %+v, want Rhea's message", got)
	}
	if got := p.enter(t, p.browser(t), "Rita"); got.Name != "Rita" {
		t.Errorf("a newcomer asking for Rita's name got %q, want it free again", got.Name)
	}

	// Rhea's message and Rory's file in the attic were all they had left, so
	// wiping the attic, which they had no room access to, removes them too.
	// Their connections close without word of a room they could not see.
	rheaLive, roryLive := p.connectLive(t, rhea.http), p.connectLive(t, rory.http)
	wipe(t, alice, attic.Room.Id)
	for name, removed := range map[string]struct {
		b  browser
		ws *websocket.Conn
	}{"Rhea": {rhea, rheaLive}, "Rory": {rory, roryLive}} {
		closedWithout(t, removed.ws, api.EventTypeRoomAccessEnded)
		p.wantRemoved(t, name+" after the attic's wipe", removed.b)
	}
	for name, b := range map[string]browser{"Rosa": rosa, "Gus": gus} {
		if got := me(t, b.api); got.Id != b.id {
			t.Errorf("%s after the attic's wipe = %+v, want the same identity", name, got)
		}
	}
}

func TestContentInARoomBeingWipedKeepsNoOne(t *testing.T) {
	var failing atomic.Bool
	p := startPublicAttachments(t, 100, 100, []attachments.Option{attachments.WithFileRemover(func(path string) error {
		if failing.Load() {
			return errors.New("the disk refuses")
		}
		return os.Remove(path)
	})})
	alice := p.account(t, "Alice", true)
	garden, attic := createPrivate(t, alice, "Garden"), createPrivate(t, alice, "Attic")
	// Gwen has a message in each room and room access to neither.
	gwen, _ := p.roomGuest(t, secretOf(t, attic.Link), "Gwen")
	inAttic := posted(t, gwen.api, attic.Room.Id, "attic", "words in the attic")
	if r, err := alice.api.AddReactionWithResponse(t.Context(), attic.Room.Id, inAttic.Id, api.MessageReactionHeart); err != nil || r.StatusCode() >= 300 {
		t.Fatalf("AddReaction = %v, %v", r, err)
	}
	openRoomLink(t, gwen, secretOf(t, garden.Link))
	posted(t, gwen.api, garden.Room.Id, "garden", "words in the garden")
	replaceLink(t, alice, attic.Room.Id)
	replaceLink(t, alice, garden.Room.Id)
	file := postedAttachment(t, p, alice, attic.Room.Id, "notes.txt")
	gwenLive := p.connectLive(t, gwen.http)

	// The attic's wipe begins and stalls on a file that will not go. Gwen's
	// message in the garden keeps her.
	failing.Store(true)
	wipe(t, alice, attic.Room.Id)
	p.wantRoomContent(t, attic.Room.Id, true)
	if got := me(t, gwen.api); got.Id != gwen.id {
		t.Fatalf("Gwen after the attic's wipe began = %+v, want the same identity", got)
	}

	// Wiping the garden removes her at once: her message in the attic is
	// going too, so it does not keep her.
	wipe(t, alice, garden.Room.Id)
	closedWithout(t, gwenLive, api.EventTypeRoomAccessEnded)
	p.wantRemoved(t, "Gwen after the garden's wipe", gwen)

	failing.Store(false)
	if err := p.wipes.Sweep(t.Context()); err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	p.wantRoomContent(t, attic.Room.Id, false)
	if found := p.files(t, file); len(found) != 0 {
		t.Errorf("files left after the attic's wipe finished: %v", found)
	}
}

func TestAWipeEndsRoomAccessAtOnceAndVoiceByTheNextPass(t *testing.T) {
	p := startPublic(t, 100)
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	bob := p.account(t, "Bob", false)
	openRoomLink(t, bob, secretOf(t, bookClub.Link))
	bobLive := p.connectLive(t, bob.http)
	participant := p.inVoice(t, bob.api, api.Visitor{Id: bob.id}, bookClub.Room.Id)
	nextOf(t, bobLive, api.EventTypeOccupancyChanged)

	wipe(t, alice, bookClub.Room.Id)
	ended := nextOf(t, bobLive, api.EventTypeRoomAccessEnded)
	if e, err := ended.Payload.AsRoomAccessEnded(); err != nil || e.RoomId != bookClub.Room.Id || e.Reason != api.RoomAccessEndedReasonWiped {
		t.Errorf("room.access.ended = %+v, %v", e, err)
	}
	if !slices.Contains(p.livekit.Removed(), participant) {
		t.Errorf("removed from voice %+v, want Bob's participant", p.livekit.Removed())
	}
	sentinel(t, bobLive, bob)
	joined := joinVoice(t, bob.api, bookClub.Room.Id)
	wantError(t, "joining the wiped room's voice", joined.StatusCode(), joined.Body, http.StatusNotFound, "room_not_found")

	rejoined := p.livekit.AddParticipant(bookClub.Room.Id, participant.Identity)
	if err := p.lifecycle.Maintain(t.Context(), p.events.Hub, p.voice); err != nil {
		t.Fatalf("Maintain: %v", err)
	}
	if !slices.Contains(p.livekit.Removed(), rejoined) {
		t.Errorf("maintenance left %+v in the wiped room's voice", rejoined)
	}
}

// expiredIn reads ws until attachments.expired comes and returns the room it
// is about and the attachments it names.
func expiredIn(t *testing.T, ws *websocket.Conn) (string, []string) {
	t.Helper()
	e := nextOf(t, ws, api.EventTypeAttachmentsExpired)
	expired, err := e.Payload.AsAttachmentsExpired()
	if err != nil {
		t.Fatalf("attachments.expired payload: %v", err)
	}
	return e.RoomId, expired.AttachmentIds
}

// postFile uploads data as filename to the room roomID as b and posts it,
// returning the attachment ID; the upload limit refills first.
func (p publicServer) postFile(t *testing.T, b browser, roomID, filename, data string) string {
	t.Helper()
	p.clock.Advance(15 * time.Second)
	draft := uploadDraft(t, p, b.http, roomID, filename, []byte(data))
	postedMessageForAttachments(t, b.api, roomID, "post-"+strings.ReplaceAll(filename, ".", "-"), api.PostMessageRequest{AttachmentIds: []string{draft.Id}})
	return draft.Id
}

// availability is the availability of the attachment id as b reads it.
func (p publicServer) availability(t *testing.T, b browser, id string) api.AttachmentAvailability {
	t.Helper()
	status, _, body := attachmentRequest(t, p, b.http, http.MethodGet, "/api/attachments/"+id, "", nil)
	var metadata api.Attachment
	if err := json.Unmarshal(body, &metadata); err != nil || status != http.StatusOK {
		t.Fatalf("GET /api/attachments/%s = %d %s", id, status, body)
	}
	return metadata.Availability
}

func TestAPrivateRoomGivesUpItsOwnOldestFilesFirst(t *testing.T) {
	p := startPublicAttachments(t, 100, 100, []attachments.Option{attachments.WithPostedQuota(1000), attachments.WithPrivateRoomQuota(10, rooms.IsPrivate)})
	lounge := p.createRoom(t, "Lounge")
	alice := p.account(t, "Alice", true)
	bookClub, garden := createPrivate(t, alice, "Book club"), createPrivate(t, alice, "Garden")
	gus := p.guest(t, "Gus")
	inLounge := p.postFile(t, gus, lounge.ID, "lounge.txt", "four")
	inGarden := p.postFile(t, alice, garden.Room.Id, "garden.txt", "four")
	first := p.postFile(t, alice, bookClub.Room.Id, "first.txt", "one!")
	second := p.postFile(t, alice, bookClub.Room.Id, "second.txt", "two!")
	aliceLive := p.connectLive(t, alice.http)

	third := p.postFile(t, alice, bookClub.Room.Id, "third.txt", "3rd!")
	if room, ids := expiredIn(t, aliceLive); room != bookClub.Room.Id || !slices.Equal(ids, []string{first}) {
		t.Errorf("expired %v in %s, want the book club's oldest file", ids, room)
	}
	for id, want := range map[string]api.AttachmentAvailability{
		inLounge: api.AttachmentAvailabilityPosted, inGarden: api.AttachmentAvailabilityPosted,
		first: api.AttachmentAvailabilityExpired, second: api.AttachmentAvailabilityPosted, third: api.AttachmentAvailabilityPosted,
	} {
		if got := p.availability(t, alice, id); got != want {
			t.Errorf("availability of %s = %s, want %s", id, got, want)
		}
	}

	// Files that cannot fit the room's quota by themselves are refused, as
	// files over the server-wide quota are, and expire nothing.
	p.clock.Advance(15 * time.Second)
	big := uploadDraft(t, p, alice.http, bookClub.Room.Id, "big.txt", []byte("eleven byte"))
	res, err := alice.api.PostMessageWithResponse(t.Context(), bookClub.Room.Id, api.PostMessageRequest{RequestKey: "big", AttachmentIds: []string{big.Id}})
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, "files over the room's quota", res.StatusCode(), res.Body, http.StatusServiceUnavailable, "attachment_capacity")
	if got := p.availability(t, alice, second); got != api.AttachmentAvailabilityPosted {
		t.Errorf("a refused post expired the room's file: %s", got)
	}
	// The same files fit an ordinary room.
	postedMessageForAttachments(t, alice.api, lounge.ID, "big-lounge", api.PostMessageRequest{AttachmentIds: []string{uploadDraft(t, p, alice.http, lounge.ID, "big.txt", []byte("eleven byte")).Id}})
}

func TestPrivateRoomFilesCountTowardTheServerWideQuota(t *testing.T) {
	p := startPublicAttachments(t, 100, 100, []attachments.Option{attachments.WithPostedQuota(12), attachments.WithPrivateRoomQuota(8, rooms.IsPrivate)})
	lounge := p.createRoom(t, "Lounge")
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	gus := p.guest(t, "Gus")
	private1 := p.postFile(t, alice, bookClub.Room.Id, "private1.txt", "one!")
	lounge1 := p.postFile(t, gus, lounge.ID, "lounge1.txt", "two!")
	p.postFile(t, alice, bookClub.Room.Id, "private2.txt", "3rd!")
	aliceLive := p.connectLive(t, alice.http)

	// Server-wide expiry takes the oldest file of any room, private or not.
	p.postFile(t, gus, lounge.ID, "lounge2.txt", "four")
	if room, ids := expiredIn(t, aliceLive); room != bookClub.Room.Id || !slices.Equal(ids, []string{private1}) {
		t.Errorf("expired %v in %s, want the private room's file, the oldest anywhere", ids, room)
	}
	// Within its own quota, a private room's post still makes room under the
	// server-wide one.
	p.postFile(t, alice, bookClub.Room.Id, "private3.txt", "five")
	if room, ids := expiredIn(t, aliceLive); room != lounge.ID || !slices.Equal(ids, []string{lounge1}) {
		t.Errorf("expired %v in %s, want the lounge's oldest file", ids, room)
	}
	if n := p.count(t, "SELECT coalesce(sum(reserved),0) FROM attachments WHERE state='posted'"); n > 12 {
		t.Errorf("posted bytes = %d, over the server-wide quota of 12", n)
	}
}

// A7, R12: a wipe removes the room guest whose room access to the room was
// removed and who has nothing else, and keeps the one with another room.
func TestAWipeRemovesABlockedRoomGuestLeftWithNothing(t *testing.T) {
	p := startPublic(t, 100)
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	chess := createPrivate(t, alice, "Chess")
	zed, _ := p.roomGuest(t, secretOf(t, bookClub.Link), "Zed")
	yan, _ := p.roomGuest(t, secretOf(t, bookClub.Link), "Yan")
	openRoomLink(t, yan, secretOf(t, chess.Link))
	removeAccess(t, alice, bookClub.Room.Id, zed.id, http.StatusNoContent, "")
	removeAccess(t, alice, bookClub.Room.Id, yan.id, http.StatusNoContent, "")

	wipe(t, alice, bookClub.Room.Id)

	p.wantRemoved(t, "Zed after the wipe", zed)
	if got := me(t, yan.api); got.Id != yan.id {
		t.Errorf("Yan after the wipe = %+v, want her identity", got)
	}
}

package httpapi

import (
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/kisshot/falky/server/internal/api"
	"github.com/kisshot/falky/server/internal/attachments"
	"github.com/kisshot/falky/server/internal/identity/passkeytest"
	"github.com/kisshot/falky/server/internal/realtime"
	"github.com/kisshot/falky/server/internal/rooms"
)

// browser is one browser of an identity in a private rooms test.
type browser struct {
	api  *api.ClientWithResponses
	http *http.Client
	id   string
}

// account enrolls an account named name in a browser of its own; with
// allowed, the operator allows it to create private rooms.
func (p publicServer) account(t *testing.T, name string, allowed bool) browser {
	t.Helper()
	c, hc := p.browserWithHTTP(t)
	enrolled := enrollAccount(t, p, hc, name, passkeytest.New(t))
	if allowed {
		if _, err := p.identity.SetPrivateRooms(t.Context(), enrolled.Session.Visitor.ID, true); err != nil {
			t.Fatalf("SetPrivateRooms: %v", err)
		}
	}
	return browser{api: c, http: hc, id: enrolled.Session.Visitor.ID}
}

// guest enters a guest named name through the access link in a browser of
// its own.
func (p publicServer) guest(t *testing.T, name string) browser {
	t.Helper()
	c, hc := p.browserWithHTTP(t)
	return browser{api: c, http: hc, id: p.enter(t, c, name).Id}
}

// createPrivate creates a private room named name as b.
func createPrivate(t *testing.T, b browser, name string) api.CreatedPrivateRoom {
	t.Helper()
	res, err := b.api.CreatePrivateRoomWithResponse(t.Context(), api.CreatePrivateRoomRequest{Name: name})
	if err != nil {
		t.Fatalf("CreatePrivateRoom: %v", err)
	}
	if res.StatusCode() != http.StatusCreated || res.JSON201 == nil {
		t.Fatalf("CreatePrivateRoom(%q) = %d %s, want 201", name, res.StatusCode(), res.Body)
	}
	return *res.JSON201
}

// secretOf is the secret a room link carries.
func secretOf(t *testing.T, link api.RoomLink) string {
	t.Helper()
	secret, ok := strings.CutPrefix(link.Url, testOrigin+"/#room=")
	if !ok || secret == "" {
		t.Fatalf("room link %q, want %s/#room=<secret>", link.Url, testOrigin)
	}
	return secret
}

// roomGuest enters a room guest named name by the room link with secret in a
// browser of its own.
func (p publicServer) roomGuest(t *testing.T, secret, name string) (browser, api.RoomEntry) {
	t.Helper()
	c, hc := p.browserWithHTTP(t)
	res, err := c.EnterByRoomLinkWithResponse(t.Context(), api.RoomLinkEntry{Secret: secret, Name: name})
	if err != nil {
		t.Fatalf("EnterByRoomLink: %v", err)
	}
	if res.StatusCode() != http.StatusCreated || res.JSON201 == nil {
		t.Fatalf("EnterByRoomLink(%q) = %d %s, want 201", name, res.StatusCode(), res.Body)
	}
	return browser{api: c, http: hc, id: res.JSON201.Visitor.Id}, *res.JSON201
}

// openRoomLink opens the room link with secret as b and fails unless it
// succeeds.
func openRoomLink(t *testing.T, b browser, secret string) api.Room {
	t.Helper()
	res, err := b.api.OpenRoomLinkWithResponse(t.Context(), api.RoomLinkSecret{Secret: secret})
	if err != nil {
		t.Fatalf("OpenRoomLink: %v", err)
	}
	if res.StatusCode() != http.StatusOK || res.JSON200 == nil {
		t.Fatalf("OpenRoomLink = %d %s, want 200", res.StatusCode(), res.Body)
	}
	return *res.JSON200
}

// listed is the rooms b lists, by ID.
func listed(t *testing.T, b browser) map[string]api.Room {
	t.Helper()
	res, err := b.api.ListRoomsWithResponse(t.Context())
	if err != nil {
		t.Fatalf("ListRooms: %v", err)
	}
	if res.StatusCode() != http.StatusOK || res.JSON200 == nil {
		t.Fatalf("ListRooms = %d %s, want 200", res.StatusCode(), res.Body)
	}
	rooms := make(map[string]api.Room)
	for _, r := range res.JSON200.Rooms {
		rooms[r.Id] = r
	}
	return rooms
}

// setColour saves palette as b's colour.
func setColour(t *testing.T, b browser, palette api.PaletteName) {
	t.Helper()
	res, err := b.api.SetMyColourWithResponse(t.Context(), api.ColourRequest{Palette: palette})
	if err != nil || res.StatusCode() != http.StatusOK {
		t.Fatalf("SetMyColour = %v %v, want 200", res, err)
	}
}

// nextOf reads ws until an event of type typ comes and returns it.
func nextOf(t *testing.T, ws *websocket.Conn, typ api.EventType) api.Event {
	t.Helper()
	for {
		e := nextEvent(t, ws)
		if e.Type == typ {
			return e
		}
	}
}

// sentinel makes the next event on ws be a colour change of its own identity
// b and fails the test if any other event comes first: nothing was delivered
// to ws between the last read and now.
func sentinel(t *testing.T, ws *websocket.Conn, b browser) {
	t.Helper()
	setColour(t, b, api.PaletteNameLime)
	e := nextEvent(t, ws)
	if e.Type != api.EventTypeVisitorColourChanged {
		t.Fatalf("event %s %+v reached the connection, want nothing before its own colour change", e.Type, e)
	}
	c, err := e.Payload.AsVisitorColour()
	if err != nil || c.VisitorId != b.id {
		t.Fatalf("colour change %+v, %v; want the connection's own", c, err)
	}
}

func TestOperatorMarksAccountsForPrivateRoomsWithoutARestart(t *testing.T) {
	p := startPublic(t, 100)
	admin := p.adminClient(t)
	alice := p.account(t, "Alice", false)
	marked := func() bool {
		accounts, err := admin.Accounts(t.Context())
		if err != nil {
			t.Fatalf("Accounts: %v", err)
		}
		for _, a := range accounts {
			if a.ID == alice.id {
				return a.PrivateRooms
			}
		}
		t.Fatalf("account list %+v lacks %s", accounts, alice.id)
		return false
	}
	attempt := func() *api.CreatePrivateRoomResponse {
		res, err := alice.api.CreatePrivateRoomWithResponse(t.Context(), api.CreatePrivateRoomRequest{Name: "Book club"})
		if err != nil {
			t.Fatalf("CreatePrivateRoom: %v", err)
		}
		return res
	}

	if marked() || me(t, alice.api).MayCreatePrivateRooms {
		t.Fatal("a new account is marked, want unmarked")
	}
	res := attempt()
	wantError(t, "CreatePrivateRoom before the mark", res.StatusCode(), res.Body, http.StatusForbidden, "private_rooms_not_allowed")

	if err := admin.AllowPrivateRooms(t.Context(), alice.id); err != nil {
		t.Fatalf("AllowPrivateRooms: %v", err)
	}
	if !marked() || !me(t, alice.api).MayCreatePrivateRooms {
		t.Fatal("the mark is not listed or reported after allowing")
	}
	created := createPrivate(t, alice, "Book club")

	if err := admin.DisallowPrivateRooms(t.Context(), alice.id); err != nil {
		t.Fatalf("DisallowPrivateRooms: %v", err)
	}
	if marked() || me(t, alice.api).MayCreatePrivateRooms {
		t.Fatal("the mark is listed or reported after disallowing")
	}
	res = attempt()
	wantError(t, "CreatePrivateRoom after unmarking", res.StatusCode(), res.Body, http.StatusForbidden, "private_rooms_not_allowed")
	if _, ok := listed(t, alice)[created.Room.Id]; !ok {
		t.Error("an unmarked room creator's private room is gone, want it to carry on")
	}
	if err := admin.AllowPrivateRooms(t.Context(), "01JBX6Z8Q3M5W2K7R9T4V1C0DE"); err == nil {
		t.Error("AllowPrivateRooms of an unknown account succeeded")
	}
}

func TestAnAllowedAccountCreatesAPrivateRoomAndItsLink(t *testing.T) {
	p := startPublic(t, 100)
	alice := p.account(t, "Alice", true)
	otherTab := p.connectLive(t, alice.http)

	created := createPrivate(t, alice, "  Book club ")
	r := created.Room
	wantWipe := p.clock.Now().Truncate(time.Second).Add(testIdlePeriod)
	if r.Name != "Book club" || !r.Private || !r.IsCreator || r.WipesAt == nil || !r.WipesAt.Equal(wantWipe) || len(r.Occupancy) != 0 {
		t.Errorf("created room = %+v, want private Book club, created by the caller, wiped at %v", r, wantWipe)
	}
	secretOf(t, created.Link)
	if got, ok := listed(t, alice)[r.Id]; !ok || !got.Private || !got.IsCreator {
		t.Errorf("creator's room list has %+v, %v; want the private room", got, ok)
	}
	gained := nextOf(t, otherTab, api.EventTypeRoomAccessGained)
	if room, err := gained.Payload.AsRoom(); err != nil || room.Id != r.Id || !room.Private || !room.IsCreator {
		t.Errorf("room.access.gained = %+v, %v; want the new room", room, err)
	}
	history, err := alice.api.ListMessagesWithResponse(t.Context(), r.Id, nil)
	if err != nil || history.StatusCode() != http.StatusOK {
		t.Errorf("creator reading the new room = %v, %v; want 200", history, err)
	}

	invalid, err := alice.api.CreatePrivateRoomWithResponse(t.Context(), api.CreatePrivateRoomRequest{Name: " "})
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, "CreatePrivateRoom with no name", invalid.StatusCode(), invalid.Body, http.StatusBadRequest, "invalid_name")

	roomGuest, _ := p.roomGuest(t, secretOf(t, created.Link), "Rita")
	for name, b := range map[string]browser{
		"a guest":                        p.guest(t, "Gus"),
		"a room guest":                   roomGuest,
		"an account that is not allowed": p.account(t, "Bert", false),
	} {
		res, err := b.api.CreatePrivateRoomWithResponse(t.Context(), api.CreatePrivateRoomRequest{Name: "Mine"})
		if err != nil {
			t.Fatal(err)
		}
		wantError(t, "CreatePrivateRoom by "+name, res.StatusCode(), res.Body, http.StatusForbidden, "private_rooms_not_allowed")
	}
}

func TestASixthPrivateRoomIsRefusedWhileFiveExist(t *testing.T) {
	p := startPublic(t, 100)
	alice := p.account(t, "Alice", true)
	var created []api.CreatedPrivateRoom
	for i := range rooms.MaxPrivateRooms {
		created = append(created, createPrivate(t, alice, "Room "+string(rune('A'+i))))
	}
	sixth, err := alice.api.CreatePrivateRoomWithResponse(t.Context(), api.CreatePrivateRoomRequest{Name: "Room F"})
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, "a sixth private room", sixth.StatusCode(), sixth.Body, http.StatusConflict, "private_room_limit")
	// Another creator is not limited by Alice's rooms.
	createPrivate(t, p.account(t, "Bob", true), "Room A")

	wiped, err := alice.api.WipeRoomWithResponse(t.Context(), created[2].Room.Id)
	if err != nil || wiped.StatusCode() != http.StatusNoContent {
		t.Fatalf("WipeRoom = %v, %v; want 204", wiped, err)
	}
	createPrivate(t, alice, "Room F")
	again, err := alice.api.CreatePrivateRoomWithResponse(t.Context(), api.CreatePrivateRoomRequest{Name: "Room G"})
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, "a sixth private room after the wipe was made up", again.StatusCode(), again.Body, http.StatusConflict, "private_room_limit")
}

func TestPrivateRoomNamesNeedNotBeUnique(t *testing.T) {
	p := startPublic(t, 100)
	lounge := p.createRoom(t, "Lounge")
	alice := p.account(t, "Alice", true)
	first, second := createPrivate(t, alice, "Lounge"), createPrivate(t, alice, "lounge")
	if first.Room.Id == second.Room.Id {
		t.Fatal("two private rooms share an ID")
	}
	// Creating and renaming ordinary rooms never clashes with private rooms.
	bookClub := createPrivate(t, alice, "Book club")
	if _, err := p.rooms.Create(t.Context(), "Book club"); err != nil {
		t.Errorf("creating an ordinary room named like a private room: %v", err)
	}
	if _, err := p.rooms.Rename(t.Context(), lounge.ID, "BOOK CLUB"); !errors.Is(err, rooms.ErrNameTaken) {
		t.Errorf("renaming to an ordinary room's name = %v, want ErrNameTaken", err)
	}
	if _, err := p.rooms.Rename(t.Context(), lounge.ID, "LOUNGE"); err != nil {
		t.Errorf("renaming an ordinary room to its own name in capitals while private rooms share it: %v", err)
	}
	if _, err := p.rooms.Rename(t.Context(), bookClub.Room.Id, "Anything"); !errors.Is(err, rooms.ErrNotFound) {
		t.Errorf("renaming a private room as an ordinary room = %v, want ErrNotFound", err)
	}
	ordinary, err := p.rooms.List(t.Context())
	if err != nil || len(ordinary) != 2 {
		t.Errorf("ordinary rooms = %+v, %v; want only the two ordinary rooms", ordinary, err)
	}
	if got := listed(t, alice); len(got) != 5 || got[first.Room.Id].Name != "Lounge" || got[second.Room.Id].Name != "lounge" {
		t.Errorf("Alice's room list = %+v", got)
	}
}

func TestTheRoomListShowsPrivateRoomsOnlyToRoomAccess(t *testing.T) {
	p := startPublic(t, 100)
	lounge := p.createRoom(t, "Lounge")
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	secret := secretOf(t, bookClub.Link)
	withoutAccess, accountWithoutAccess := p.guest(t, "Olga"), p.account(t, "Oscar", false)
	friend := p.guest(t, "Fred")
	openRoomLink(t, friend, secret)
	rita, _ := p.roomGuest(t, secret, "Rita")

	for name, tc := range map[string]struct {
		b       browser
		want    []string
		creator bool
	}{
		"the room creator":    {alice, []string{lounge.ID, bookClub.Room.Id}, true},
		"a guest with access": {friend, []string{lounge.ID, bookClub.Room.Id}, false},
		"a guest without":     {withoutAccess, []string{lounge.ID}, false},
		"an account without":  {accountWithoutAccess, []string{lounge.ID}, false},
		"a room guest":        {rita, []string{bookClub.Room.Id}, false},
	} {
		got := listed(t, tc.b)
		if ids := slices.Sorted(maps.Keys(got)); !slices.Equal(ids, slices.Sorted(slices.Values(tc.want))) {
			t.Errorf("%s lists %v, want %v", name, ids, tc.want)
			continue
		}
		if r, ok := got[bookClub.Room.Id]; ok && (!r.Private || r.IsCreator != tc.creator || r.WipesAt == nil || r.Name != "Book club") {
			t.Errorf("%s sees the private room as %+v", name, r)
		}
	}

	// Ordinary rooms look exactly as they did before private rooms.
	res, err := alice.api.ListRoomsWithResponse(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var raw struct {
		Rooms []map[string]json.RawMessage `json:"rooms"`
	}
	if err := json.Unmarshal(res.Body, &raw); err != nil {
		t.Fatal(err)
	}
	for _, r := range raw.Rooms {
		keys := slices.Sorted(maps.Keys(r))
		if string(r["id"]) == `"`+lounge.ID+`"` && !slices.Equal(keys, []string{"id", "name", "occupancy"}) {
			t.Errorf("ordinary room has fields %v, want only id, name and occupancy", keys)
		}
	}
}

// roomScopedCall is one room-scoped request, whose answer for a room the
// caller may not see must equal its answer for a room that does not exist.
type roomScopedCall struct {
	name string
	do   func(b browser, roomID, messageID string) (int, []byte)
}

func roomScopedCalls(t *testing.T, p publicServer) []roomScopedCall {
	ctx := t.Context()
	result := func(status int, body []byte, err error) (int, []byte) {
		if err != nil {
			t.Fatalf("request: %v", err)
		}
		return status, body
	}
	return []roomScopedCall{
		{"listMessages", func(b browser, room, _ string) (int, []byte) {
			r, err := b.api.ListMessagesWithResponse(ctx, room, nil)
			return result(r.StatusCode(), r.Body, err)
		}},
		{"postMessage", func(b browser, room, _ string) (int, []byte) {
			r, err := b.api.PostMessageWithResponse(ctx, room, api.PostMessageRequest{RequestKey: "probe-" + room, Body: "hello"})
			return result(r.StatusCode(), r.Body, err)
		}},
		{"editMessage", func(b browser, room, message string) (int, []byte) {
			r, err := b.api.EditMessageWithResponse(ctx, room, message, api.EditMessageRequest{Body: "edited"})
			return result(r.StatusCode(), r.Body, err)
		}},
		{"deleteMessage", func(b browser, room, message string) (int, []byte) {
			r, err := b.api.DeleteMessageWithResponse(ctx, room, message)
			return result(r.StatusCode(), r.Body, err)
		}},
		{"addReaction", func(b browser, room, message string) (int, []byte) {
			r, err := b.api.AddReactionWithResponse(ctx, room, message, api.MessageReactionHeart)
			return result(r.StatusCode(), r.Body, err)
		}},
		{"removeReaction", func(b browser, room, message string) (int, []byte) {
			r, err := b.api.RemoveReactionWithResponse(ctx, room, message, api.MessageReactionHeart)
			return result(r.StatusCode(), r.Body, err)
		}},
		{"joinVoice", func(b browser, room, _ string) (int, []byte) {
			r := joinVoice(t, b.api, room)
			return r.StatusCode(), r.Body
		}},
		{"knock", func(b browser, room, _ string) (int, []byte) {
			r, err := b.api.KnockWithResponse(ctx, room, api.KnockRequest{VisitorId: "01JBX6Z8Q3M5W2K7R9T4V1C0DE"})
			return result(r.StatusCode(), r.Body, err)
		}},
		{"getRoomLink", func(b browser, room, _ string) (int, []byte) {
			r, err := b.api.GetRoomLinkWithResponse(ctx, room)
			return result(r.StatusCode(), r.Body, err)
		}},
		{"replaceRoomLink", func(b browser, room, _ string) (int, []byte) {
			r, err := b.api.ReplaceRoomLinkWithResponse(ctx, room)
			return result(r.StatusCode(), r.Body, err)
		}},
		{"uploadAttachment", func(b browser, room, _ string) (int, []byte) {
			return uploadRequest(t, p, b.http, room, "note.txt", []byte("hello"))
		}},
		{"wipeRoom", func(b browser, room, _ string) (int, []byte) {
			r, err := b.api.WipeRoomWithResponse(ctx, room)
			return result(r.StatusCode(), r.Body, err)
		}},
		{"listRoomAccess", func(b browser, room, _ string) (int, []byte) {
			r, err := b.api.ListRoomAccessWithResponse(ctx, room)
			return result(r.StatusCode(), r.Body, err)
		}},
		{"removeRoomAccess", func(b browser, room, _ string) (int, []byte) {
			r, err := b.api.RemoveRoomAccessWithResponse(ctx, room, b.id)
			return result(r.StatusCode(), r.Body, err)
		}},
		{"allowRoomAccess", func(b browser, room, _ string) (int, []byte) {
			r, err := b.api.AllowRoomAccessWithResponse(ctx, room, b.id)
			return result(r.StatusCode(), r.Body, err)
		}},
	}
}

func TestRoomScopedOperationsAnswerAsForARoomThatDoesNotExist(t *testing.T) {
	p := startPublic(t, 100)
	lounge := p.createRoom(t, "Lounge")
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	rita, _ := p.roomGuest(t, secretOf(t, bookClub.Link), "Rita")
	olga := p.guest(t, "Olga")
	privateMessage := posted(t, alice.api, bookClub.Room.Id, "private", "in the book club")
	ordinaryMessage := posted(t, olga.api, lounge.ID, "ordinary", "in the lounge")
	const missingRoom, missingMessage = "01JBX7A2K9D4F6H8M0P3R5T7VW", "01JBX8C4N2F6H8K0P3R5T7W9YZ"

	for _, call := range roomScopedCalls(t, p) {
		for name, tc := range map[string]struct {
			b             browser
			room, message string
		}{
			"a guest on a private room":        {olga, bookClub.Room.Id, privateMessage.Id},
			"a room guest on an ordinary room": {rita, lounge.ID, ordinaryMessage.Id},
		} {
			status, body := call.do(tc.b, tc.room, tc.message)
			wantStatus, wantBody := call.do(tc.b, missingRoom, missingMessage)
			if status != wantStatus || errorCode(body) != errorCode(wantBody) || status < 400 {
				t.Errorf("%s by %s = %d %s; for a missing room %d %s", call.name, name, status, body, wantStatus, wantBody)
			}
		}
	}
	if got := history(t, alice.api, bookClub.Room.Id, api.ListMessagesParams{}); len(got) != 1 || got[0].Body != "in the book club" || len(got[0].Reactions) != 0 {
		t.Errorf("private room history after attempts without room access = %+v, want it unchanged", got)
	}
}

// attachmentScopedCalls are the attachment requests whose answer for an
// attachment of a room the caller may not see must equal their answer for an
// unknown attachment, by operation.
var attachmentScopedCalls = map[string]struct{ method, path string }{
	"getAttachment":        {http.MethodGet, "/api/attachments/%s"},
	"getAttachmentContent": {http.MethodGet, "/api/attachments/%s/content"},
	"cancelAttachment":     {http.MethodDelete, "/api/attachments/%s"},
}

func TestAttachmentsOfARoomTheCallerMayNotSeeAnswerAsUnknown(t *testing.T) {
	p := startPublic(t, 100)
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	rita, _ := p.roomGuest(t, secretOf(t, bookClub.Link), "Rita")
	lounge := p.createRoom(t, "Lounge")
	olga := p.guest(t, "Olga")
	privateFile := postedAttachment(t, p, alice, bookClub.Room.Id, "secret.txt")
	ordinaryFile := postedAttachment(t, p, olga, lounge.ID, "public.txt")
	const missing = "0123456789abcdef0123456789abcdef"

	for op, call := range attachmentScopedCalls {
		for name, tc := range map[string]struct {
			b  browser
			id string
		}{
			"a guest on a private room's file":        {olga, privateFile},
			"a room guest on an ordinary room's file": {rita, ordinaryFile},
		} {
			status, _, body := attachmentRequest(t, p, tc.b.http, call.method, strings.Replace(call.path, "%s", tc.id, 1), "", nil)
			wantStatus, _, wantBody := attachmentRequest(t, p, tc.b.http, call.method, strings.Replace(call.path, "%s", missing, 1), "", nil)
			if status != wantStatus || errorCode(body) != errorCode(wantBody) || status != http.StatusNotFound {
				t.Errorf("%s by %s = %d %s; unknown attachment %d %s", op, name, status, body, wantStatus, wantBody)
			}
		}
	}
	for _, path := range []string{"/api/attachments/" + privateFile, "/api/attachments/" + privateFile + "/content"} {
		if status, _, body := attachmentRequest(t, p, rita.http, http.MethodGet, path, "", nil); status != http.StatusOK {
			t.Errorf("a room guest reading their private room's file at %s = %d %s, want 200", path, status, body)
		}
	}
}

func TestLiveEventsAboutAPrivateRoomReachOnlyRoomAccess(t *testing.T) {
	p := startPublic(t, 100)
	lounge := p.createRoom(t, "Lounge")
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	rita, _ := p.roomGuest(t, secretOf(t, bookClub.Link), "Rita")
	olga := p.guest(t, "Olga")
	aliceLive, ritaLive, olgaLive := p.connectLive(t, alice.http), p.connectLive(t, rita.http), p.connectLive(t, olga.http)

	// A message, occupancy and attachment expiry in the private room reach
	// Alice and Rita, never Olga.
	posted(t, alice.api, bookClub.Room.Id, "m1", "private words")
	for _, ws := range []*websocket.Conn{aliceLive, ritaLive} {
		if e := nextOf(t, ws, api.EventTypeMessageCreated); e.RoomId != bookClub.Room.Id {
			t.Errorf("message.created about %s, want the private room", e.RoomId)
		}
	}
	p.inVoice(t, rita.api, api.Visitor{Id: rita.id}, bookClub.Room.Id)
	for _, ws := range []*websocket.Conn{aliceLive, ritaLive} {
		if change := nextOccupancy(t, func() api.Event { return nextOf(t, ws, api.EventTypeOccupancyChanged) }); change.RoomId != bookClub.Room.Id {
			t.Errorf("occupancy.changed of %s, want the private room", change.RoomId)
		}
	}
	p.events.AttachmentsExpired(attachments.Expiry{RoomID: bookClub.Room.Id, IDs: []string{"0123456789abcdef0123456789abcdef"}})
	nextOf(t, aliceLive, api.EventTypeAttachmentsExpired)
	nextOf(t, ritaLive, api.EventTypeAttachmentsExpired)
	// A knock in the private room does not reach Olga.
	knock, err := rita.api.KnockWithResponse(t.Context(), bookClub.Room.Id, api.KnockRequest{VisitorId: olga.id})
	if err != nil || knock.StatusCode() != http.StatusNoContent {
		t.Fatalf("Knock = %v, %v", knock, err)
	}
	// A colour change of Rita reaches Alice, who shares a room with her.
	setColour(t, rita, api.PaletteNameRuby)
	nextOf(t, ritaLive, api.EventTypeVisitorColourChanged)
	if c, err := nextOf(t, aliceLive, api.EventTypeVisitorColourChanged).Payload.AsVisitorColour(); err != nil || c.VisitorId != rita.id {
		t.Errorf("Alice got colour %+v, %v; want Rita's", c, err)
	}
	sentinel(t, olgaLive, olga)

	// An ordinary room's message, change and occupancy, and Olga's colour,
	// reach Alice and Olga, never Rita.
	posted(t, olga.api, lounge.ID, "m2", "ordinary words")
	p.createRoom(t, "Games")
	p.inVoice(t, olga.api, api.Visitor{Id: olga.id}, lounge.ID)
	setColour(t, olga, api.PaletteNameMoss)
	for _, ws := range []*websocket.Conn{aliceLive, olgaLive} {
		nextOf(t, ws, api.EventTypeMessageCreated)
		nextOf(t, ws, api.EventTypeRoomChanged)
		nextOf(t, ws, api.EventTypeOccupancyChanged)
		nextOf(t, ws, api.EventTypeVisitorColourChanged)
	}
	sentinel(t, ritaLive, rita)
	// Olga's colour reached Alice, the colours of Olga and Alice reach each
	// other, and Alice's own reaches every tab of hers.
	setColour(t, alice, api.PaletteNameSky)
	for name, ws := range map[string]*websocket.Conn{"Olga": olgaLive, "Rita": ritaLive} {
		if c, err := nextOf(t, ws, api.EventTypeVisitorColourChanged).Payload.AsVisitorColour(); err != nil || c.VisitorId != alice.id {
			t.Errorf("%s got colour %+v, %v; want Alice's", name, c, err)
		}
	}
}

func TestEndedRoomAccessStopsEventsAndVoiceAtOnce(t *testing.T) {
	p := startPublic(t, 100)
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	rita, _ := p.roomGuest(t, secretOf(t, bookClub.Link), "Rita")
	ritaLive := p.connectLive(t, rita.http)
	participant := p.inVoice(t, rita.api, api.Visitor{Id: rita.id}, bookClub.Room.Id)
	nextOf(t, ritaLive, api.EventTypeOccupancyChanged)

	res, err := alice.api.ReplaceRoomLinkWithResponse(t.Context(), bookClub.Room.Id)
	if err != nil || res.StatusCode() != http.StatusOK {
		t.Fatalf("ReplaceRoomLink = %v, %v", res, err)
	}
	ended := nextOf(t, ritaLive, api.EventTypeRoomAccessEnded)
	if e, err := ended.Payload.AsRoomAccessEnded(); err != nil || e.RoomId != bookClub.Room.Id || e.Reason != api.RoomAccessEndedReasonLinkReplaced {
		t.Errorf("room.access.ended = %+v, %v", e, err)
	}
	if !slices.Contains(p.livekit.Removed(), participant) {
		t.Errorf("removed from voice %+v, want Rita's participant", p.livekit.Removed())
	}
	posted(t, alice.api, bookClub.Room.Id, "after", "after the link was replaced")
	sentinel(t, ritaLive, rita)
	joined := joinVoice(t, rita.api, bookClub.Room.Id)
	wantError(t, "joining the voice after room access ended", joined.StatusCode(), joined.Body, http.StatusNotFound, "room_not_found")

	// A participant rejoining with the token they still hold is removed by
	// the next maintenance pass.
	rejoined := p.livekit.AddParticipant(bookClub.Room.Id, participant.Identity)
	if err := p.lifecycle.Maintain(t.Context(), p.events.Hub, p.voice); err != nil {
		t.Fatalf("Maintain: %v", err)
	}
	if !slices.Contains(p.livekit.Removed(), rejoined) {
		t.Errorf("maintenance left %+v in voice", rejoined)
	}
}

func TestRoomAccessEndingByAnyMeansStopsDeliveryAndVoiceByTheNextPass(t *testing.T) {
	p := startPublic(t, 100)
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	rita, _ := p.roomGuest(t, secretOf(t, bookClub.Link), "Rita")
	ritaLive := p.connectLive(t, rita.http)
	participant := p.inVoice(t, rita.api, api.Visitor{Id: rita.id}, bookClub.Room.Id)
	nextOf(t, ritaLive, api.EventTypeOccupancyChanged)

	// As a wipe does, the room access goes without a word to anyone.
	p.exec(t, "DELETE FROM room_access WHERE identity_id=?", rita.id)
	posted(t, alice.api, bookClub.Room.Id, "after", "after room access ended")
	sentinel(t, ritaLive, rita)
	if err := p.lifecycle.Maintain(t.Context(), p.events.Hub, p.voice); err != nil {
		t.Fatalf("Maintain: %v", err)
	}
	if !slices.Contains(p.livekit.Removed(), participant) {
		t.Errorf("maintenance left %+v in voice", participant)
	}
}

func TestRoomLinkPreviewGivesOnlyTheName(t *testing.T) {
	p := startPublic(t, 3)
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	anonymous := p.browser(t)
	res, err := anonymous.PreviewRoomLinkWithResponse(t.Context(), api.RoomLinkSecret{Secret: secretOf(t, bookClub.Link)})
	if err != nil || res.StatusCode() != http.StatusOK {
		t.Fatalf("PreviewRoomLink = %v, %v", res, err)
	}
	var fields map[string]any
	if err := json.Unmarshal(res.Body, &fields); err != nil || len(fields) != 1 || fields["name"] != "Book club" {
		t.Errorf("preview = %s, want the room's name and nothing else", res.Body)
	}
	if cookies := res.HTTPResponse.Header.Values("Set-Cookie"); len(cookies) != 0 {
		t.Errorf("preview set cookies %v", cookies)
	}
	old := secretOf(t, bookClub.Link)
	if replaced, err := alice.api.ReplaceRoomLinkWithResponse(t.Context(), bookClub.Room.Id); err != nil || replaced.StatusCode() != http.StatusOK {
		t.Fatalf("ReplaceRoomLink = %v, %v", replaced, err)
	}
	for name, secret := range map[string]string{"wrong": "NOT-A-SECRET", "replaced": old} {
		res, err := anonymous.PreviewRoomLinkWithResponse(t.Context(), api.RoomLinkSecret{Secret: secret})
		if err != nil {
			t.Fatal(err)
		}
		wantError(t, "preview with a "+name+" secret", res.StatusCode(), res.Body, http.StatusForbidden, "invalid_link")
	}
	// Three attempts per client address, shared with entering.
	res, err = anonymous.PreviewRoomLinkWithResponse(t.Context(), api.RoomLinkSecret{Secret: old})
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, "a fourth attempt", res.StatusCode(), res.Body, http.StatusTooManyRequests, "rate_limited")
	other, err := anonymous.PreviewRoomLinkWithResponse(t.Context(), api.RoomLinkSecret{Secret: old}, forwardedFor("203.0.113.9"))
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, "an attempt from another address", other.StatusCode(), other.Body, http.StatusForbidden, "invalid_link")
	for _, attempt := range []func() (int, []byte){
		func() (int, []byte) {
			r, err := anonymous.EnterByRoomLinkWithResponse(t.Context(), api.RoomLinkEntry{Secret: old, Name: "Rita"})
			return statusBody(t, r.StatusCode(), r.Body, err)
		},
		func() (int, []byte) {
			r, err := anonymous.EnterWithResponse(t.Context(), api.EnterRequest{Secret: p.secret, Name: "Gus"})
			return statusBody(t, r.StatusCode(), r.Body, err)
		},
	} {
		status, body := attempt()
		wantError(t, "entering after the limit", status, body, http.StatusTooManyRequests, "rate_limited")
	}
}

func TestEnteringByRoomLinkCreatesARoomGuest(t *testing.T) {
	p := startPublic(t, 100)
	lounge := p.createRoom(t, "Lounge")
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	before := p.count(t, "SELECT count(*) FROM identities")

	c, hc := p.browserWithHTTP(t)
	res, err := c.EnterByRoomLinkWithResponse(t.Context(), api.RoomLinkEntry{Secret: secretOf(t, bookClub.Link), Name: " Rita "})
	if err != nil || res.StatusCode() != http.StatusCreated || res.JSON201 == nil {
		t.Fatalf("EnterByRoomLink = %v, %v", res, err)
	}
	entry := *res.JSON201
	if entry.Visitor.Name != "Rita" || !entry.Visitor.RoomGuest || entry.Visitor.MayCreatePrivateRooms || entry.Room.Id != bookClub.Room.Id || !entry.Room.Private || entry.Room.IsCreator {
		t.Errorf("entry = %+v", entry)
	}
	cookie := res.HTTPResponse.Header.Get("Set-Cookie")
	for _, want := range []string{"falky_visitor=", "Path=/api", "HttpOnly", "Secure", "SameSite=Strict"} {
		if !strings.Contains(cookie, want) {
			t.Errorf("Set-Cookie %q lacks %q", cookie, want)
		}
	}
	rita := browser{api: c, http: hc, id: entry.Visitor.Id}
	if got := me(t, rita.api); got.Id != rita.id || !got.RoomGuest {
		t.Errorf("GetMe = %+v, want the room guest", got)
	}
	if got := listed(t, rita); len(got) != 1 || got[bookClub.Room.Id].Id == "" {
		t.Errorf("room guest lists %+v, want only the private room", got)
	}
	if after := p.count(t, "SELECT count(*) FROM identities"); after != before+1 {
		t.Errorf("identities %d -> %d, want one new", before, after)
	}
	if n := p.count(t, "SELECT count(*) FROM sessions WHERE identity_id='"+rita.id+"' AND account_id IS NULL AND access_generation IS NULL"); n != 1 {
		t.Errorf("room guest sessions = %d, want one guest session without server access", n)
	}
	if n := p.count(t, "SELECT count(*) FROM room_access WHERE identity_id='"+rita.id+"' AND room_id='"+bookClub.Room.Id+"'"); n != 1 {
		t.Errorf("room access rows = %d, want one", n)
	}
	h, err := rita.api.ListMessagesWithResponse(t.Context(), lounge.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, "a room guest reading an ordinary room", h.StatusCode(), h.Body, http.StatusNotFound, "room_not_found")

	for name, body := range map[string]api.RoomLinkEntry{
		"a wrong secret":             {Secret: "NOT-A-SECRET", Name: "Rita"},
		"a wrong secret and no name": {Secret: "NOT-A-SECRET", Name: ""},
	} {
		res, err := p.browser(t).EnterByRoomLinkWithResponse(t.Context(), body)
		if err != nil {
			t.Fatal(err)
		}
		wantError(t, "entering with "+name, res.StatusCode(), res.Body, http.StatusForbidden, "invalid_link")
		if res.HTTPResponse.Header.Get("Set-Cookie") != "" {
			t.Errorf("entering with %s set a cookie", name)
		}
	}
	invalid, err := p.browser(t).EnterByRoomLinkWithResponse(t.Context(), api.RoomLinkEntry{Secret: secretOf(t, bookClub.Link), Name: " "})
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, "entering with no name", invalid.StatusCode(), invalid.Body, http.StatusBadRequest, "invalid_name")
}

func TestOpeningARoomLinkGivesRoomAccessToAnyKindOfIdentity(t *testing.T) {
	p := startPublic(t, 100)
	alice := p.account(t, "Alice", true)
	bookClub, garden := createPrivate(t, alice, "Book club"), createPrivate(t, alice, "Garden")
	rita, _ := p.roomGuest(t, secretOf(t, garden.Link), "Rita")
	for name, b := range map[string]browser{
		"an account":   p.account(t, "Bert", false),
		"a guest":      p.guest(t, "Gus"),
		"a room guest": rita,
	} {
		otherTab := p.connectLive(t, b.http)
		room := openRoomLink(t, b, secretOf(t, bookClub.Link))
		if room.Id != bookClub.Room.Id || !room.Private || room.IsCreator {
			t.Errorf("%s opened %+v", name, room)
		}
		if e := nextOf(t, otherTab, api.EventTypeRoomAccessGained); e.Type != api.EventTypeRoomAccessGained {
			t.Errorf("%s's other tab missed the room", name)
		}
		again := openRoomLink(t, b, secretOf(t, bookClub.Link))
		if again.Id != room.Id {
			t.Errorf("%s opening again = %+v", name, again)
		}
		sentinel(t, otherTab, b)
		if n := p.count(t, "SELECT count(*) FROM room_access WHERE identity_id='"+b.id+"' AND room_id='"+bookClub.Room.Id+"'"); n != 1 {
			t.Errorf("%s has %d room access rows, want one", name, n)
		}
		if _, ok := listed(t, b)[bookClub.Room.Id]; !ok {
			t.Errorf("%s does not list the room", name)
		}
	}
	if got := listed(t, rita); len(got) != 2 {
		t.Errorf("room guest lists %+v, want both private rooms only", got)
	}
	res, err := rita.api.OpenRoomLinkWithResponse(t.Context(), api.RoomLinkSecret{Secret: "NOT-A-SECRET"})
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, "opening a wrong room link", res.StatusCode(), res.Body, http.StatusForbidden, "invalid_link")
}

func TestARoomGuestWhoOpensTheAccessLinkBecomesAGuest(t *testing.T) {
	p := startPublic(t, 100)
	lounge := p.createRoom(t, "Lounge")
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	rita, _ := p.roomGuest(t, secretOf(t, bookClub.Link), "Rita")
	written := posted(t, rita.api, bookClub.Room.Id, "before", "written as a room guest")
	ritaLive := p.connectLive(t, rita.http)

	wrong, err := rita.api.OpenAccessLinkWithResponse(t.Context(), api.AccessLinkSecret{Secret: "NOT-THE-SECRET"})
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, "opening a wrong access link", wrong.StatusCode(), wrong.Body, http.StatusForbidden, "invalid_link")
	res, err := rita.api.OpenAccessLinkWithResponse(t.Context(), api.AccessLinkSecret{Secret: p.secret})
	if err != nil || res.StatusCode() != http.StatusOK || res.JSON200 == nil {
		t.Fatalf("OpenAccessLink = %v, %v", res, err)
	}
	if v := *res.JSON200; v.Id != rita.id || v.Name != "Rita" || v.RoomGuest {
		t.Errorf("after opening the access link = %+v, want Rita with server access", v)
	}
	readClosed(t, ritaLive, websocket.StatusGoingAway)
	if got := listed(t, rita); len(got) != 2 || got[lounge.ID].Id == "" || got[bookClub.Room.Id].Id == "" {
		t.Errorf("rooms after opening the access link = %+v, want the ordinary and private rooms", got)
	}
	if got := history(t, rita.api, bookClub.Room.Id, api.ListMessagesParams{}); len(got) != 1 || got[0].Id != written.Id || got[0].AuthorId != rita.id {
		t.Errorf("history = %+v, want Rita's message under her identity", got)
	}
	posted(t, rita.api, lounge.ID, "ordinary", "now in the lounge")
	// Opening it again, or as anyone with server access, changes nothing.
	for _, b := range []browser{rita, alice} {
		res, err := b.api.OpenAccessLinkWithResponse(t.Context(), api.AccessLinkSecret{Secret: p.secret})
		if err != nil || res.StatusCode() != http.StatusOK || res.JSON200.Id != b.id || res.JSON200.RoomGuest {
			t.Errorf("opening the access link with server access = %v, %v", res, err)
		}
	}
}

func TestARoomGuestGainingServerAccessUnderATakenNameReceivesAnother(t *testing.T) {
	p := startPublic(t, 100)
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	rita, _ := p.roomGuest(t, secretOf(t, bookClub.Link), "Bob")
	// The room guest's reservation lapses; a guest takes the name and
	// connects.
	p.clock.Advance(2 * time.Minute)
	bob := p.guest(t, "Bob")
	p.connectLive(t, bob.http)

	res, err := rita.api.OpenAccessLinkWithResponse(t.Context(), api.AccessLinkSecret{Secret: p.secret})
	if err != nil || res.StatusCode() != http.StatusOK || res.JSON200 == nil {
		t.Fatalf("OpenAccessLink = %v, %v", res, err)
	}
	if v := *res.JSON200; v.Id != rita.id || v.Name == "Bob" || v.RoomGuest || v.NameTaken {
		t.Errorf("after opening the access link = %+v, want another name than Bob", v)
	}
	if got := me(t, bob.api); got.Name != "Bob" || got.NameTaken {
		t.Errorf("the guest holding the name = %+v, want Bob unchanged", got)
	}
}

func TestReplacingTheAccessLinkKeepsGuestsWithRoomAccessAsRoomGuests(t *testing.T) {
	p := startPublic(t, 100)
	lounge := p.createRoom(t, "Lounge")
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	secret := secretOf(t, bookClub.Link)
	fred, gus := p.guest(t, "Fred"), p.guest(t, "Gus")
	openRoomLink(t, fred, secret)
	rita, _ := p.roomGuest(t, secret, "Rita")
	fredLive, gusLive, ritaLive := p.connectLive(t, fred.http), p.connectLive(t, gus.http), p.connectLive(t, rita.http)
	fredOrdinary := p.inVoice(t, fred.api, api.Visitor{Id: fred.id}, lounge.ID)
	fredPrivate := p.inVoice(t, fred.api, api.Visitor{Id: fred.id}, bookClub.Room.Id)
	ritaVoice := p.inVoice(t, rita.api, api.Visitor{Id: rita.id}, bookClub.Room.Id)
	// Fred joining the lounge's voice is not Rita's to know.
	for range 2 {
		if change := nextOccupancy(t, func() api.Event { return nextEvent(t, ritaLive) }); change.RoomId != bookClub.Room.Id {
			t.Errorf("Rita got occupancy of %s", change.RoomId)
		}
	}

	if _, err := p.adminClient(t).RotateLink(t.Context()); err != nil {
		t.Fatalf("RotateLink: %v", err)
	}
	readClosed(t, fredLive, websocket.StatusGoingAway)
	readClosed(t, gusLive, realtime.StatusRevoked)
	if got := me(t, fred.api); got.Id != fred.id || !got.RoomGuest {
		t.Errorf("Fred after the rotation = %+v, want the same identity as a room guest", got)
	}
	if got := listed(t, fred); len(got) != 1 || got[bookClub.Room.Id].Id == "" {
		t.Errorf("Fred lists %+v, want only the private room", got)
	}
	gone, err := gus.api.GetMeWithResponse(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, "Gus after the rotation", gone.StatusCode(), gone.Body, http.StatusUnauthorized, "visitor_required")
	if got := me(t, rita.api); got.Id != rita.id || !got.RoomGuest {
		t.Errorf("Rita after the rotation = %+v", got)
	}
	removed := p.livekit.Removed()
	if !slices.Contains(removed, fredOrdinary) || slices.Contains(removed, fredPrivate) || slices.Contains(removed, ritaVoice) {
		t.Errorf("removed from voice %+v, want only Fred's participant in the ordinary room", removed)
	}
	h, err := fred.api.ListMessagesWithResponse(t.Context(), lounge.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, "Fred reading the lounge", h.StatusCode(), h.Body, http.StatusNotFound, "room_not_found")
	posted(t, fred.api, bookClub.Room.Id, "still", "still in the book club")
	nextOf(t, ritaLive, api.EventTypeMessageCreated)
	sentinel(t, ritaLive, rita)
	p.connectLive(t, fred.http)
}

func TestRoomGuestsYieldTheirNames(t *testing.T) {
	p := startPublic(t, 100)
	alice := p.account(t, "Alice", true)
	secret := secretOf(t, createPrivate(t, alice, "Book club").Link)

	// Entering under a name a connected identity holds or an account
	// reserves admits the room guest under another one.
	bob := p.guest(t, "Bob")
	p.connectLive(t, bob.http)
	for _, name := range []string{"bob", "ALICE"} {
		rg, entry := p.roomGuest(t, secret, name)
		if strings.EqualFold(entry.Visitor.Name, name) || entry.Visitor.NameTaken {
			t.Errorf("room guest entering as %q got %+v, want another name", name, entry.Visitor)
		}
		p.connectLive(t, rg.http)
	}

	// A guest entering under a connected room guest's name enters, and the
	// room guest receives another name, learnt through a refresh.
	carol, _ := p.roomGuest(t, secret, "Carol")
	carolLive := p.connectLive(t, carol.http)
	p.guest(t, "Carol")
	readClosed(t, carolLive, websocket.StatusGoingAway)
	if got := me(t, carol.api); got.Name == "Carol" || got.NameTaken {
		t.Errorf("displaced room guest = %+v, want another name", got)
	}
	p.connectLive(t, carol.http)

	// A guest connecting under a connected room guest's name connects, and
	// the room guest receives another name.
	dan := p.guest(t, "Dan")
	p.clock.Advance(2 * time.Minute)
	danRoomGuest, entry := p.roomGuest(t, secret, "Dan")
	if entry.Visitor.Name != "Dan" {
		t.Fatalf("room guest entered as %q, want Dan while the name is free", entry.Visitor.Name)
	}
	roomGuestLive := p.connectLive(t, danRoomGuest.http)
	p.connectLive(t, dan.http)
	readClosed(t, roomGuestLive, websocket.StatusGoingAway)
	if got := me(t, danRoomGuest.api); got.Name == "Dan" || got.NameTaken {
		t.Errorf("room guest after Dan connected = %+v, want another name", got)
	}
	if got := me(t, dan.api); got.Name != "Dan" || got.NameTaken {
		t.Errorf("Dan = %+v", got)
	}

	// A room guest connecting under a name another identity holds receives
	// another name, and its connection asks it to refresh.
	eve, _ := p.roomGuest(t, secret, "Eve")
	p.clock.Advance(2 * time.Minute)
	p.guest(t, "Eve")
	if got := me(t, eve.api); got.NameTaken {
		t.Errorf("a room guest is reported nameTaken: %+v", got)
	}
	readClosed(t, p.connectLive(t, eve.http), websocket.StatusGoingAway)
	if got := me(t, eve.api); got.Name == "Eve" {
		t.Errorf("room guest kept a held name: %+v", got)
	}
	p.connectLive(t, eve.http)

	// A room guest renaming to a taken name is refused like anyone else.
	renamed, err := eve.api.RenameMeWithResponse(t.Context(), api.RenameRequest{Name: "Bob"})
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, "a room guest renaming to a taken name", renamed.StatusCode(), renamed.Body, http.StatusConflict, "name_taken")
}

func TestOthersLearnADisplacedRoomGuestsNewNameLive(t *testing.T) {
	p := startPublic(t, 100)
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	dan := p.guest(t, "Dan")
	p.clock.Advance(2 * time.Minute)
	roomGuest, entry := p.roomGuest(t, secretOf(t, bookClub.Link), "Dan")
	if entry.Visitor.Name != "Dan" {
		t.Fatalf("room guest entered as %q, want Dan while the name is free", entry.Visitor.Name)
	}
	aliceLive, roomGuestLive := p.connectLive(t, alice.http), p.connectLive(t, roomGuest.http)
	p.inVoice(t, roomGuest.api, api.Visitor{Id: roomGuest.id}, bookClub.Room.Id)
	// occupantName is the name the next occupancy.changed of the private room
	// that reaches Alice gives the room guest.
	occupantName := func() string {
		t.Helper()
		change := nextOccupancy(t, func() api.Event { return nextOf(t, aliceLive, api.EventTypeOccupancyChanged) })
		if change.RoomId != bookClub.Room.Id {
			t.Fatalf("occupancy.changed of %s, want the private room", change.RoomId)
		}
		for _, o := range change.Occupancy {
			if o.VisitorId == roomGuest.id {
				return o.Name
			}
		}
		t.Fatalf("occupancy %+v lacks the room guest", change.Occupancy)
		return ""
	}
	if got := occupantName(); got != "Dan" {
		t.Fatalf("Alice sees the room guest in voice as %q, want Dan", got)
	}

	// A guest with server access connects under the room guest's name.
	p.connectLive(t, dan.http)
	readClosed(t, roomGuestLive, websocket.StatusGoingAway)
	renamed := me(t, roomGuest.api).Name
	if renamed == "Dan" {
		t.Fatal("the room guest kept the name")
	}
	if got := occupantName(); got != renamed {
		t.Errorf("Alice sees the displaced room guest in voice as %q, want its new name %q", got, renamed)
	}
}

func TestOnlyTheRoomCreatorReplacesTheRoomLink(t *testing.T) {
	p := startPublic(t, 100)
	lounge := p.createRoom(t, "Lounge")
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	old := secretOf(t, bookClub.Link)
	bert, fred, olga := p.account(t, "Bert", false), p.guest(t, "Fred"), p.guest(t, "Olga")
	openRoomLink(t, bert, old)
	openRoomLink(t, fred, old)
	rita, _ := p.roomGuest(t, old, "Rita")
	ritaLive := p.connectLive(t, rita.http)

	for name, tc := range map[string]struct {
		b      browser
		room   string
		status int
		code   string
	}{
		"an account with room access":          {bert, bookClub.Room.Id, http.StatusForbidden, "not_room_creator"},
		"a guest with room access":             {fred, bookClub.Room.Id, http.StatusForbidden, "not_room_creator"},
		"a room guest":                         {rita, bookClub.Room.Id, http.StatusForbidden, "not_room_creator"},
		"a guest without room access":          {olga, bookClub.Room.Id, http.StatusNotFound, "room_not_found"},
		"the room creator on an ordinary room": {alice, lounge.ID, http.StatusForbidden, "not_room_creator"},
		"a room guest on an ordinary room":     {rita, lounge.ID, http.StatusNotFound, "room_not_found"},
	} {
		res, err := tc.b.api.ReplaceRoomLinkWithResponse(t.Context(), tc.room)
		if err != nil {
			t.Fatal(err)
		}
		wantError(t, "ReplaceRoomLink by "+name, res.StatusCode(), res.Body, tc.status, tc.code)
	}
	if got := listed(t, rita); len(got) != 1 {
		t.Fatalf("refused replacements changed room access: %+v", got)
	}

	res, err := alice.api.ReplaceRoomLinkWithResponse(t.Context(), bookClub.Room.Id)
	if err != nil || res.StatusCode() != http.StatusOK || res.JSON200 == nil {
		t.Fatalf("ReplaceRoomLink = %v, %v", res, err)
	}
	fresh := secretOf(t, *res.JSON200)
	if fresh == old {
		t.Fatal("the replaced link has the old secret")
	}
	for name, attempt := range map[string]func() (int, []byte){
		"preview": func() (int, []byte) {
			r, err := p.browser(t).PreviewRoomLinkWithResponse(t.Context(), api.RoomLinkSecret{Secret: old})
			return statusBody(t, r.StatusCode(), r.Body, err)
		},
		"enter": func() (int, []byte) {
			r, err := p.browser(t).EnterByRoomLinkWithResponse(t.Context(), api.RoomLinkEntry{Secret: old, Name: "Late"})
			return statusBody(t, r.StatusCode(), r.Body, err)
		},
		"open": func() (int, []byte) {
			r, err := olga.api.OpenRoomLinkWithResponse(t.Context(), api.RoomLinkSecret{Secret: old})
			return statusBody(t, r.StatusCode(), r.Body, err)
		},
	} {
		status, body := attempt()
		wantError(t, name+" with the old secret", status, body, http.StatusForbidden, "invalid_link")
	}
	nextOf(t, ritaLive, api.EventTypeRoomAccessEnded)
	if got := listed(t, rita); len(got) != 0 {
		t.Errorf("room guest lists %+v after the link was replaced, want nothing", got)
	}
	for name, b := range map[string]browser{"the account": bert, "the guest": fred, "the room creator": alice} {
		if _, ok := listed(t, b)[bookClub.Room.Id]; !ok {
			t.Errorf("%s lost room access to the room", name)
		}
	}
	openRoomLink(t, olga, fresh)
}

func TestAGuestWhoseSessionExpiredLosesRoomAccessWithAReplacedLink(t *testing.T) {
	p := startPublic(t, 100)
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	fred := p.guest(t, "Fred")
	openRoomLink(t, fred, secretOf(t, bookClub.Link))
	p.clock.Advance(401 * 24 * time.Hour)
	gus := p.guest(t, "Gus")
	openRoomLink(t, gus, secretOf(t, bookClub.Link))

	_, ended, err := p.rooms.ReplaceLink(t.Context(), bookClub.Room.Id, rooms.ByCreator(alice.id))
	if err != nil {
		t.Fatalf("ReplaceLink: %v", err)
	}
	if !slices.Equal(ended, []string{fred.id}) {
		t.Errorf("room access ended for %v, want only Fred, whose session expired", ended)
	}
}

func TestARoomGuestReturnsByTheNewLinkAsTheSameIdentity(t *testing.T) {
	p := startPublic(t, 100)
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	rita, _ := p.roomGuest(t, secretOf(t, bookClub.Link), "Rita")
	written := posted(t, rita.api, bookClub.Room.Id, "before", "before the link was replaced")
	res, err := alice.api.ReplaceRoomLinkWithResponse(t.Context(), bookClub.Room.Id)
	if err != nil || res.StatusCode() != http.StatusOK {
		t.Fatalf("ReplaceRoomLink = %v, %v", res, err)
	}
	if got := me(t, rita.api); got.Id != rita.id {
		t.Fatalf("room guest after losing room access = %+v, want the same identity", got)
	}
	openRoomLink(t, rita, secretOf(t, *res.JSON200))
	if got := me(t, rita.api); got.Id != rita.id || got.Name != "Rita" {
		t.Errorf("room guest returning = %+v, want the same identity", got)
	}
	if got := history(t, rita.api, bookClub.Room.Id, api.ListMessagesParams{}); len(got) != 1 || got[0].Id != written.Id || got[0].AuthorId != rita.id {
		t.Errorf("history = %+v, want Rita's earlier message under her identity", got)
	}
}

func TestOnlyTheRoomCreatorReadsTheRoomLinkAgain(t *testing.T) {
	p := startPublic(t, 100)
	lounge := p.createRoom(t, "Lounge")
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	bert := p.account(t, "Bert", false)
	openRoomLink(t, bert, secretOf(t, bookClub.Link))
	rita, _ := p.roomGuest(t, secretOf(t, bookClub.Link), "Rita")
	olga := p.guest(t, "Olga")

	read := func(b browser, room string) *api.GetRoomLinkResponse {
		res, err := b.api.GetRoomLinkWithResponse(t.Context(), room)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	if got := read(alice, bookClub.Room.Id); got.StatusCode() != http.StatusOK || got.JSON200.Url != bookClub.Link.Url {
		t.Errorf("creator reading the link = %d %s, want %s", got.StatusCode(), got.Body, bookClub.Link.Url)
	}
	replaced, err := alice.api.ReplaceRoomLinkWithResponse(t.Context(), bookClub.Room.Id)
	if err != nil || replaced.StatusCode() != http.StatusOK {
		t.Fatalf("ReplaceRoomLink = %v, %v", replaced, err)
	}
	if got := read(alice, bookClub.Room.Id); got.StatusCode() != http.StatusOK || got.JSON200.Url != replaced.JSON200.Url {
		t.Errorf("creator reading the replaced link = %d %s, want %s", got.StatusCode(), got.Body, replaced.JSON200.Url)
	}
	openRoomLink(t, rita, secretOf(t, *replaced.JSON200))
	for name, tc := range map[string]struct {
		b      browser
		room   string
		status int
		code   string
	}{
		"an account with room access":      {bert, bookClub.Room.Id, http.StatusForbidden, "not_room_creator"},
		"a room guest with room access":    {rita, bookClub.Room.Id, http.StatusForbidden, "not_room_creator"},
		"a guest without room access":      {olga, bookClub.Room.Id, http.StatusNotFound, "room_not_found"},
		"anyone on an ordinary room":       {alice, lounge.ID, http.StatusForbidden, "not_room_creator"},
		"a room guest on an ordinary room": {rita, lounge.ID, http.StatusNotFound, "room_not_found"},
	} {
		res := read(tc.b, tc.room)
		wantError(t, "GetRoomLink by "+name, res.StatusCode(), res.Body, tc.status, tc.code)
	}
}

// count runs the counting query and returns its count.
func (p publicServer) count(t *testing.T, query string) int {
	t.Helper()
	var n int
	if err := p.db.Read().QueryRowContext(t.Context(), query).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

func statusBody(t *testing.T, status int, body []byte, err error) (int, []byte) {
	t.Helper()
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	return status, body
}

// errorCode is the code of an error body, or empty.
func errorCode(body []byte) string {
	var e api.Error
	_ = json.Unmarshal(body, &e)
	return e.Code
}

// exec runs query with args in a write transaction.
func (p publicServer) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	err := p.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), query, args...)
		return err
	})
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

// postedAttachment posts a message with a file named filename as b in the
// room roomID and returns the file's attachment ID.
func postedAttachment(t *testing.T, p publicServer, b browser, roomID, filename string) string {
	t.Helper()
	draft := uploadDraft(t, p, b.http, roomID, filename, []byte("contents of "+filename))
	postedMessageForAttachments(t, b.api, roomID, "with-file", api.PostMessageRequest{AttachmentIds: []string{draft.Id}})
	return draft.Id
}

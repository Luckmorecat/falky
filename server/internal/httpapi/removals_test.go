package httpapi

import (
	"context"
	"database/sql"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/kisshot/falky/server/internal/api"
	"github.com/kisshot/falky/server/internal/rooms"
	"github.com/kisshot/falky/server/internal/voice"
)

// removedRooms is the removed ordinary room list as the admin c reads it.
func removedRooms(t *testing.T, p publicServer, c *http.Client) api.AdminRemovedRoomList {
	t.Helper()
	res := adminCall(t, p, c, "GET", "/api/admin/removed-rooms", nil)
	res.want(t, "GET /api/admin/removed-rooms", 200, "")
	var list api.AdminRemovedRoomList
	res.decode(t, &list)
	return list
}

// removedPrivateRooms is the removed private room list as the overseer c
// reads it.
func removedPrivateRooms(t *testing.T, p publicServer, c *http.Client) api.AdminRemovedPrivateRoomList {
	t.Helper()
	res := adminCall(t, p, c, "GET", "/api/admin/removed-private-rooms", nil)
	res.want(t, "GET /api/admin/removed-private-rooms", 200, "")
	var list api.AdminRemovedPrivateRoomList
	res.decode(t, &list)
	return list
}

// accessEnded reads ws until room.access.ended comes and fails unless it is
// for the room roomID with reason.
func accessEnded(t *testing.T, ws *websocket.Conn, roomID string, reason api.RoomAccessEndedReason) {
	t.Helper()
	e := nextOf(t, ws, api.EventTypeRoomAccessEnded)
	if ended, err := e.Payload.AsRoomAccessEnded(); err != nil || ended.RoomId != roomID || ended.Reason != reason {
		t.Errorf("room.access.ended = %+v, %v; want %s for %s", ended, err, reason, roomID)
	}
}

// accessGained reads ws until room.access.gained for the room roomID comes
// and returns the room.
func accessGained(t *testing.T, ws *websocket.Conn, roomID string) api.Room {
	t.Helper()
	for {
		e := nextOf(t, ws, api.EventTypeRoomAccessGained)
		room, err := e.Payload.AsRoom()
		if err != nil {
			t.Fatalf("room.access.gained payload: %v", err)
		}
		if room.Id == roomID {
			return room
		}
	}
}

// attachmentServed reports whether the attachment id's metadata and content
// both answer b with 200; it fails the test unless both answer alike, 200 or
// 404 attachment_not_found.
func attachmentServed(t *testing.T, p publicServer, b browser, id string) bool {
	t.Helper()
	var served []bool
	for _, path := range []string{"/api/attachments/" + id, "/api/attachments/" + id + "/content"} {
		status, _, body := attachmentRequest(t, p, b.http, http.MethodGet, path, "", nil)
		switch {
		case status == http.StatusOK:
			served = append(served, true)
		case status == http.StatusNotFound:
			served = append(served, false)
		default:
			t.Fatalf("GET %s = %d %s, want 200 or 404", path, status, body)
		}
	}
	if served[0] != served[1] {
		t.Fatalf("attachment %s metadata served %v, content %v", id, served[0], served[1])
	}
	return served[0]
}

// I1: an admin removes an ordinary room with messages, everyone loses it, and
// an admin restores it with its history.
func TestAnAdminRemovesAnOrdinaryRoomFromEveryoneAndRestoresItWithItsHistory(t *testing.T) {
	p := startPublic(t, 100)
	a := newAdmin(t, p, "Admin")
	o, _ := p.overseer(t, "Overseer")
	lounge := p.createRoom(t, "Lounge")
	olga := p.guest(t, "Olga")
	bob := p.account(t, "Bob", false)
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	rita, _ := p.roomGuest(t, secretOf(t, bookClub.Link), "Rita")
	message := posted(t, olga.api, lounge.ID, "hello", "before the removal")
	file := postedAttachment(t, p, olga, lounge.ID, "notes.txt")
	if !attachmentServed(t, p, bob, file) {
		t.Fatal("another identity with access cannot read the file before the removal")
	}
	olgaLive, bobLive, ritaLive := p.connectLive(t, olga.http), p.connectLive(t, bob.http), p.connectLive(t, rita.http)
	olgaVoice := p.inVoice(t, olga.api, api.Visitor{Id: olga.id}, lounge.ID)
	nextOf(t, olgaLive, api.EventTypeOccupancyChanged)

	adminCall(t, p, a.admin, "DELETE", "/api/admin/rooms/"+lounge.ID, nil).want(t, "remove the lounge", 204, "")
	for _, ws := range []*websocket.Conn{olgaLive, bobLive} {
		accessEnded(t, ws, lounge.ID, api.RoomAccessEndedReasonRoomRemoved)
	}
	sentinel(t, ritaLive, rita)
	if got := p.livekit.Removed(); !slices.Equal(got, []voice.Participant{olgaVoice}) {
		t.Errorf("removed from voice %+v, want Olga", got)
	}
	for _, b := range []browser{olga, bob, alice} {
		p.wantMissing(t, b, lounge.ID, "the removed room")
	}
	for name, b := range map[string]browser{"its poster": olga, "another identity with access": bob} {
		if attachmentServed(t, p, b, file) {
			t.Errorf("the removed room's file is served to %s", name)
		}
	}
	list := removedRooms(t, p, a.admin)
	if list.RestoreDays != 7 || len(list.Rooms) != 1 {
		t.Fatalf("removed rooms = %+v, want the lounge and seven restore days", list)
	}
	if r := list.Rooms[0]; r.Id != lounge.ID || r.Name != "Lounge" || !r.RemovedAt.Equal(p.clock.Now().Truncate(time.Second)) || !r.WipesAt.Equal(r.RemovedAt.Add(testRestorePeriod)) {
		t.Errorf("the lounge listed as %+v", r)
	}
	if got := removedPrivateRooms(t, p, o.http).Rooms; len(got) != 0 {
		t.Errorf("removed private rooms = %+v, want none: the lounge is ordinary", got)
	}
	adminCall(t, p, a.admin, "DELETE", "/api/admin/rooms/"+lounge.ID, nil).want(t, "remove the lounge again", 404, "room_not_found")

	p.clock.Advance(time.Minute)
	res := adminCall(t, p, a.admin, "POST", "/api/admin/removed-rooms/"+lounge.ID+"/restore", nil)
	res.want(t, "restore the lounge", 200, "")
	var restored api.AdminRoom
	res.decode(t, &restored)
	if restored.Id != lounge.ID || restored.Name != "Lounge" {
		t.Errorf("restored %+v, want the lounge under its own name", restored)
	}
	for _, ws := range []*websocket.Conn{olgaLive, bobLive} {
		if got := accessGained(t, ws, lounge.ID); got.Name != "Lounge" || got.Private || len(got.Occupancy) != 0 {
			t.Errorf("room.access.gained room = %+v, want the lounge", got)
		}
	}
	sentinel(t, ritaLive, rita)
	if _, ok := listed(t, rita)[lounge.ID]; ok {
		t.Error("a room guest lists the restored ordinary room")
	}
	for _, b := range []browser{olga, bob} {
		if _, ok := listed(t, b)[lounge.ID]; !ok {
			t.Error("the restored room is not listed")
		}
		if got := messageIDs(history(t, b.api, lounge.ID, api.ListMessagesParams{})); !slices.Contains(got, message.Id) {
			t.Errorf("history after the restore = %v, want %s", got, message.Id)
		}
		if !attachmentServed(t, p, b, file) {
			t.Error("the restored room's file is not served")
		}
	}
	res = adminCall(t, p, a.admin, "POST", "/api/admin/removed-rooms/"+lounge.ID+"/restore", map[string]any{})
	res.want(t, "restore the lounge again", 404, "room_not_found")
	if !strings.Contains(string(res.body), "removed room") {
		t.Errorf("restoring a room that is not removed answers %s, want it to say no removed room has the ID", res.body)
	}
	if got := removedRooms(t, p, a.admin).Rooms; len(got) != 0 {
		t.Errorf("removed rooms after the restore = %+v", got)
	}
	wantLogged(t, p, "admin removed room", 1)
	wantLogged(t, p, "admin restored room", 1)
	if logs := p.logs.String(); strings.Count(logs, `"by":"`+a.adminID+`"`) < 2 || strings.Contains(logs, p.secret) {
		t.Errorf("logs lack the admin or reveal the access link:\n%s", logs)
	}
}

// I2: a removed room gives its name up at once and comes back under another.
func TestARemovedRoomsNameIsFreeAtOnceAndItIsRestoredUnderAnother(t *testing.T) {
	p := startPublic(t, 100)
	a := newAdmin(t, p, "Admin")
	games := p.createRoom(t, "Games")
	olga := p.guest(t, "Olga")
	old := posted(t, olga.api, games.ID, "old", "in the old games")
	adminCall(t, p, a.admin, "DELETE", "/api/admin/rooms/"+games.ID, nil).want(t, "remove games", 204, "")

	res := adminCall(t, p, a.admin, "POST", "/api/admin/rooms", map[string]any{"name": "games"})
	res.want(t, "create games again", 201, "")
	var created api.AdminRoom
	res.decode(t, &created)
	adminCall(t, p, a.admin, "POST", "/api/admin/removed-rooms/"+games.ID+"/restore", nil).want(t, "restore under the taken name", 409, "name_taken")
	adminCall(t, p, a.admin, "POST", "/api/admin/removed-rooms/"+games.ID+"/restore", map[string]any{"name": "Games"}).want(t, "restore under the taken name given", 409, "name_taken")
	for _, name := range []string{"", "  ", strings.Repeat("x", 200)} {
		adminCall(t, p, a.admin, "POST", "/api/admin/removed-rooms/"+games.ID+"/restore", map[string]any{"name": name}).want(t, "restore under the invalid name "+name, 400, "invalid_name")
	}
	if got := removedRooms(t, p, a.admin).Rooms; len(got) != 1 || got[0].Name != "Games" {
		t.Fatalf("removed rooms after refused restores = %+v, want old games", got)
	}

	res = adminCall(t, p, a.admin, "POST", "/api/admin/removed-rooms/"+games.ID+"/restore", map[string]any{"name": " Old games "})
	res.want(t, "restore under another name", 200, "")
	var restored api.AdminRoom
	res.decode(t, &restored)
	if restored.Id != games.ID || restored.Name != "Old games" {
		t.Errorf("restored %+v, want the old games as Old games", restored)
	}
	got := listed(t, olga)
	if got[games.ID].Name != "Old games" || got[created.Id].Name != "games" {
		t.Errorf("rooms = %+v, want Old games and the new games", got)
	}
	if ids := messageIDs(history(t, olga.api, games.ID, api.ListMessagesParams{})); !slices.Equal(ids, []string{old.Id}) {
		t.Errorf("old games history = %v", ids)
	}
	if ids := messageIDs(history(t, olga.api, created.Id, api.ListMessagesParams{})); len(ids) != 0 {
		t.Errorf("new games history = %v, want empty", ids)
	}
	wantLogged(t, p, "admin restored room", 1)
}

// An admin removes and restores only ordinary rooms, an overseer only private
// rooms; a removed room is restored only through its own kind's operation.
func TestRemovalAndRestoreAreEachForOneKindOfRoom(t *testing.T) {
	p := startPublic(t, 100)
	a := newAdmin(t, p, "Admin")
	o, _ := p.overseer(t, "Overseer")
	lounge := p.createRoom(t, "Lounge")
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club").Room.Id

	adminCall(t, p, a.admin, "DELETE", "/api/admin/rooms/"+bookClub, nil).want(t, "an admin removing a private room", 404, "room_not_found")
	adminCall(t, p, o.http, "DELETE", "/api/admin/private-rooms/"+lounge.ID, nil).want(t, "an overseer removing an ordinary room", 404, "room_not_found")
	adminCall(t, p, o.http, "DELETE", "/api/admin/rooms/"+lounge.ID, nil).want(t, "an overseer removing an ordinary room as an admin", 204, "")
	adminCall(t, p, o.http, "DELETE", "/api/admin/private-rooms/"+bookClub, nil).want(t, "an overseer removing a private room", 204, "")

	adminCall(t, p, a.admin, "POST", "/api/admin/removed-rooms/"+bookClub+"/restore", nil).want(t, "an admin restoring a private room", 404, "room_not_found")
	adminCall(t, p, o.http, "POST", "/api/admin/removed-private-rooms/"+lounge.ID+"/restore", nil).want(t, "an overseer restoring an ordinary room as a private room", 404, "room_not_found")
	if got := removedRooms(t, p, a.admin).Rooms; len(got) != 1 || got[0].Id != lounge.ID {
		t.Errorf("removed ordinary rooms = %+v, want the lounge alone", got)
	}
	if got := removedPrivateRooms(t, p, o.http).Rooms; len(got) != 1 || got[0].Id != bookClub || got[0].Name != "Book club" || got[0].Creator != (api.RoomCreator{VisitorId: alice.id, Name: "Alice"}) {
		t.Errorf("removed private rooms = %+v, want the book club alone", got)
	}
	const missing = "01JBX7A2K9D4F6H8M0P3R5T7VW"
	adminCall(t, p, a.admin, "DELETE", "/api/admin/rooms/"+missing, nil).want(t, "removing a missing room", 404, "room_not_found")
	adminCall(t, p, o.http, "DELETE", "/api/admin/private-rooms/"+missing, nil).want(t, "removing a missing private room", 404, "room_not_found")
	adminCall(t, p, a.admin, "POST", "/api/admin/removed-rooms/"+missing+"/restore", nil).want(t, "restoring a missing room", 404, "room_not_found")
	adminCall(t, p, o.http, "POST", "/api/admin/removed-private-rooms/"+missing+"/restore", nil).want(t, "restoring a missing private room", 404, "room_not_found")
	wantLogged(t, p, "admin removed room", 1)
	wantLogged(t, p, "overseer removed private room", 1)
	wantLogged(t, p, "admin restored room", 0)
	wantLogged(t, p, "overseer restored private room", 0)
}

// I5: an overseer removes a private room; its room creator can neither see
// nor restore it; an overseer restores it with the same link and room access.
func TestAnOverseerRemovesAPrivateRoomAndRestoresItWithItsLinkAndRoomAccess(t *testing.T) {
	p := startPublic(t, 100)
	o, _ := p.overseer(t, "Overseer")
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	id, secret := bookClub.Room.Id, secretOf(t, bookClub.Link)
	rita, _ := p.roomGuest(t, secret, "Rita")
	olga := p.guest(t, "Olga")
	openRoomLink(t, olga, secret)
	bob := p.account(t, "Bob", false)
	openRoomLink(t, bob, secret)
	removeAccess(t, alice, id, bob.id, http.StatusNoContent, "")
	message := posted(t, rita.api, id, "hello", "in the book club")
	file := postedAttachment(t, p, alice, id, "minutes.txt")
	aliceLive, ritaLive, olgaLive, bobLive := p.connectLive(t, alice.http), p.connectLive(t, rita.http), p.connectLive(t, olga.http), p.connectLive(t, bob.http)
	ritaVoice := p.inVoice(t, rita.api, api.Visitor{Id: rita.id}, id)
	nextOf(t, ritaLive, api.EventTypeOccupancyChanged)

	adminCall(t, p, o.http, "DELETE", "/api/admin/private-rooms/"+id, nil).want(t, "remove the book club", 204, "")
	for _, ws := range []*websocket.Conn{aliceLive, ritaLive, olgaLive} {
		accessEnded(t, ws, id, api.RoomAccessEndedReasonRoomRemoved)
	}
	sentinel(t, bobLive, bob)
	if got := p.livekit.Removed(); !slices.Equal(got, []voice.Participant{ritaVoice}) {
		t.Errorf("removed from voice %+v, want Rita", got)
	}
	for _, b := range []browser{alice, rita, olga} {
		p.wantGone(t, b, id, secret)
	}
	for _, b := range []browser{alice, rita} {
		if attachmentServed(t, p, b, file) {
			t.Error("the removed private room's file is served")
		}
	}
	// A room guest whose only room is removed keeps its session, even through
	// the access link's rotation.
	if got := me(t, rita.api); got.Id != rita.id || !got.RoomGuest {
		t.Errorf("Rita after the removal = %+v, want her room guest session", got)
	}
	if _, err := p.adminClient(t).RotateLink(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := me(t, rita.api); got.Id != rita.id {
		t.Errorf("Rita after the access link's rotation = %+v, want her session", got)
	}
	// Olga, a guest, becomes a room guest by her room access to the removed
	// room, and reconnects as one.
	if got := me(t, olga.api); got.Id != olga.id || !got.RoomGuest {
		t.Errorf("Olga after the access link's rotation = %+v, want a room guest", got)
	}
	olgaLive = p.connectLive(t, olga.http)
	// Its room creator can neither see nor restore it.
	adminCall(t, p, alice.http, "GET", "/api/admin/removed-private-rooms", nil).want(t, "the room creator listing removed private rooms", 403, "admin_required")
	adminCall(t, p, alice.http, "POST", "/api/admin/removed-private-rooms/"+id+"/restore", nil).want(t, "the room creator restoring", 403, "admin_required")
	if _, ok := overseen(t, p, o)[id]; ok {
		t.Error("the overseer's private room list shows the removed room")
	}
	list := removedPrivateRooms(t, p, o.http)
	if list.RestoreDays != 7 || len(list.Rooms) != 1 {
		t.Fatalf("removed private rooms = %+v, want the book club and seven restore days", list)
	}
	if r := list.Rooms[0]; r.Id != id || r.Name != "Book club" || r.Creator.VisitorId != alice.id || !r.WipesAt.Equal(r.RemovedAt.Add(testRestorePeriod)) {
		t.Errorf("the book club listed as %+v", r)
	}
	adminCall(t, p, o.http, "DELETE", "/api/admin/private-rooms/"+id, nil).want(t, "remove the book club again", 404, "room_not_found")

	// A removed private room does not count toward its room creator's five,
	// and restoring it may take her past them.
	for i := range rooms.MaxPrivateRooms {
		createPrivate(t, alice, "Room "+string(rune('A'+i)))
	}
	p.clock.Advance(time.Minute)
	adminCall(t, p, o.http, "POST", "/api/admin/removed-private-rooms/"+id+"/restore", nil).want(t, "restore the book club", 204, "")
	for name, tc := range map[string]struct {
		ws      *websocket.Conn
		creator bool
	}{"Alice": {aliceLive, true}, "Rita": {ritaLive, false}, "Olga": {olgaLive, false}} {
		if got := accessGained(t, tc.ws, id); got.Name != "Book club" || !got.Private || got.IsCreator != tc.creator || got.WipesAt == nil {
			t.Errorf("room.access.gained for %s = %+v", name, got)
		}
	}
	sentinel(t, bobLive, bob)
	if got := listed(t, alice); len(got) != rooms.MaxPrivateRooms+1 {
		t.Errorf("Alice lists %d rooms, want six private rooms", len(got))
	}
	if res, err := alice.api.CreatePrivateRoomWithResponse(t.Context(), api.CreatePrivateRoomRequest{Name: "Seventh"}); err != nil || res.StatusCode() != http.StatusConflict {
		t.Errorf("a seventh private room = %v, %v; want refused", res, err)
	}
	if got := p.lastUsed(t, id); got != p.clock.Now().Unix() {
		t.Errorf("last used %d, want the restore at %d", got, p.clock.Now().Unix())
	}
	if got := secretOf(t, getLink(t, alice, id)); got != secret {
		t.Error("the restored room has another room link")
	}
	for _, b := range []browser{alice, rita, olga} {
		if got := messageIDs(history(t, b.api, id, api.ListMessagesParams{})); !slices.Contains(got, message.Id) {
			t.Errorf("history after the restore = %v, want %s", got, message.Id)
		}
		if !attachmentServed(t, p, b, file) {
			t.Error("the restored private room's file is not served")
		}
	}
	openRefused(t, bob, secret, "room_access_blocked")
	if got := holders(roomAccess(t, alice, id).Access); !slices.Equal(got, []string{"Alice account creator", "Rita room_guest", "Olga room_guest"}) {
		t.Errorf("room access after the restore = %q", got)
	}
	newcomer, _ := p.roomGuest(t, secret, "Nina")
	if _, ok := listed(t, newcomer)[id]; !ok {
		t.Error("the room link does not admit a newcomer after the restore")
	}
	adminCall(t, p, o.http, "POST", "/api/admin/removed-private-rooms/"+id+"/restore", nil).want(t, "restore the book club again", 404, "room_not_found")
	wantLogged(t, p, "overseer removed private room", 1)
	wantLogged(t, p, "overseer restored private room", 1)
	if logs := p.logs.String(); strings.Count(logs, `"by":"`+o.id+`"`) < 2 || strings.Contains(logs, secret) {
		t.Errorf("logs lack the overseer or reveal the room link:\n%s", logs)
	}
}

func TestARemovedRoomIsWipedOnceItsRestorePeriodEnds(t *testing.T) {
	p := startPublic(t, 100)
	a := newAdmin(t, p, "Admin")
	o, overseerKey := p.overseer(t, "Overseer")
	lounge := p.createRoom(t, "Lounge")
	kept := p.createRoom(t, "Kept")
	olga := p.guest(t, "Olga")
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club").Room.Id
	posted(t, olga.api, lounge.ID, "hello", "in the lounge")
	posted(t, olga.api, kept.ID, "kept", "in the kept room")
	loungeFile := postedAttachment(t, p, olga, lounge.ID, "lounge.txt")
	clubFile := postedAttachment(t, p, alice, bookClub, "club.txt")
	adminCall(t, p, a.admin, "DELETE", "/api/admin/rooms/"+lounge.ID, nil).want(t, "remove the lounge", 204, "")
	adminCall(t, p, o.http, "DELETE", "/api/admin/private-rooms/"+bookClub, nil).want(t, "remove the book club", 204, "")

	p.clock.Advance(testRestorePeriod - time.Minute)
	if err := p.wipes.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	reauthenticate(t, p, a.admin, a.key)
	reauthenticate(t, p, o.http, overseerKey)
	for _, id := range []string{lounge.ID, bookClub} {
		if n := p.count(t, "SELECT count(*) FROM messages WHERE room_id='"+id+"'"); n == 0 {
			t.Errorf("a removed room within its restore period lost its messages")
		}
	}
	if got := removedRooms(t, p, a.admin).Rooms; len(got) != 1 {
		t.Fatalf("removed rooms before the restore period ends = %+v", got)
	}

	p.clock.Advance(time.Minute)
	if got := removedRooms(t, p, a.admin).Rooms; len(got) != 0 {
		t.Errorf("removed rooms once the restore period ends = %+v, want none", got)
	}
	if got := removedPrivateRooms(t, p, o.http).Rooms; len(got) != 0 {
		t.Errorf("removed private rooms once the restore period ends = %+v, want none", got)
	}
	adminCall(t, p, a.admin, "POST", "/api/admin/removed-rooms/"+lounge.ID+"/restore", nil).want(t, "restore the expired lounge", 404, "room_not_found")
	adminCall(t, p, o.http, "POST", "/api/admin/removed-private-rooms/"+bookClub+"/restore", nil).want(t, "restore the expired book club", 404, "room_not_found")
	if err := p.wipes.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{lounge.ID, bookClub} {
		p.wantRoomContent(t, id, false)
		if n := p.count(t, "SELECT count(*) FROM removed_rooms WHERE room_id='"+id+"'"); n != 0 {
			t.Errorf("removed room rows of a wiped room = %d", n)
		}
	}
	for _, file := range []string{loungeFile, clubFile} {
		if got := p.files(t, file); len(got) != 0 {
			t.Errorf("files of a wiped room's attachment = %v", got)
		}
	}
	if n := p.count(t, "SELECT count(*) FROM messages WHERE room_id='"+kept.ID+"'"); n != 1 {
		t.Errorf("the room that was never removed has %d messages, want 1", n)
	}
	if logs := p.logs.String(); strings.Count(logs, `"msg":"removed room wiped"`) != 1 || strings.Count(logs, `"msg":"private room wiped"`) != 1 {
		t.Errorf("logs lack one wipe of each kind:\n%s", logs)
	}
}

// R12, A7: a room guest whose only room is removed keeps its identity through
// the restore period, and the wipe that follows removes it as any wipe does,
// closing its connection without a second word of the room, and deletes the
// room's blocks.
func TestWipingARemovedPrivateRoomRemovesItsRoomGuestsAndBlocks(t *testing.T) {
	p := startPublic(t, 100)
	o, _ := p.overseer(t, "Overseer")
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	id, secret := bookClub.Room.Id, secretOf(t, bookClub.Link)
	rita, _ := p.roomGuest(t, secret, "Rita")
	bob := p.account(t, "Bob", false)
	openRoomLink(t, bob, secret)
	removeAccess(t, alice, id, bob.id, http.StatusNoContent, "")
	blocks := "SELECT count(*) FROM room_blocks WHERE room_id='" + id + "'"
	if n := p.count(t, blocks); n != 1 {
		t.Fatalf("blocks before the removal = %d, want Bob's", n)
	}
	ritaLive := p.connectLive(t, rita.http)
	adminCall(t, p, o.http, "DELETE", "/api/admin/private-rooms/"+id, nil).want(t, "remove the book club", 204, "")
	accessEnded(t, ritaLive, id, api.RoomAccessEndedReasonRoomRemoved)

	p.clock.Advance(testRestorePeriod - time.Minute)
	if err := p.wipes.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := me(t, rita.api); got.Id != rita.id {
		t.Errorf("Rita within the restore period = %+v, want her identity", got)
	}

	p.clock.Advance(time.Minute)
	if err := p.wipes.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	closedWithout(t, ritaLive, api.EventTypeRoomAccessEnded)
	p.wantRemoved(t, "Rita after the wipe", rita)
	if n := p.count(t, blocks); n != 0 {
		t.Errorf("blocks after the wipe = %d, want none", n)
	}
	p.wantRoomContent(t, id, false)
	if got := me(t, bob.api); got.Id != bob.id {
		t.Errorf("Bob after the wipe = %+v, want his account", got)
	}
}

// R8, RD3: the idle wipe leaves a removed private room alone, even past the
// date it would have been wiped for going unused, and restoring the room
// counts as using it, so the idle wipe does not take it at once.
func TestTheIdleWipeLeavesARemovedPrivateRoomAndARestoreUsesIt(t *testing.T) {
	p := startPublic(t, 100)
	o, overseerKey := p.overseer(t, "Overseer")
	alice := p.account(t, "Alice", true)
	id := createPrivate(t, alice, "Book club").Room.Id
	created := p.lastUsed(t, id)
	p.clock.Advance(testIdlePeriod - time.Hour)
	reauthenticate(t, p, o.http, overseerKey)
	adminCall(t, p, o.http, "DELETE", "/api/admin/private-rooms/"+id, nil).want(t, "remove the book club late in its idle period", 204, "")

	p.clock.Advance(2 * time.Hour)
	if err := p.wipes.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := p.count(t, "SELECT count(*) FROM rooms WHERE id='"+id+"'"); n != 1 {
		t.Fatal("the idle wipe took a removed private room")
	}
	if got := p.lastUsed(t, id); got != created {
		t.Fatalf("last use before the restore = %d, want the creation's %d", got, created)
	}
	reauthenticate(t, p, o.http, overseerKey)
	adminCall(t, p, o.http, "POST", "/api/admin/removed-private-rooms/"+id+"/restore", nil).want(t, "restore the book club past its idle date", 204, "")
	if got := p.lastUsed(t, id); got != p.clock.Now().Unix() {
		t.Errorf("last use after the restore = %d, want the restore's %d", got, p.clock.Now().Unix())
	}
	if err := p.wipes.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, ok := listed(t, alice)[id]; !ok {
		t.Fatal("the idle wipe took the room at once after its restore")
	}

	p.clock.Advance(testIdlePeriod)
	if err := p.wipes.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, ok := listed(t, alice)[id]; ok {
		t.Error("the restored room unused for the idle period since its restore was not wiped")
	}
	p.wantRoomContent(t, id, false)
}

// A restore waits on the lifecycle gate, which a removal holds until it has
// told those who lost the room, so no one hears of the removal after the
// restore that undid it.
func TestARestoreWaitsForTheRemovalAheadOfItToTellThoseWhoLostTheRoom(t *testing.T) {
	p := startPublic(t, 100)
	a := newAdmin(t, p, "Admin")
	o, _ := p.overseer(t, "Overseer")
	lounge := p.createRoom(t, "Lounge")
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club").Room.Id
	aliceLive := p.connectLive(t, alice.http)
	for _, tc := range []struct {
		name, roomID, remove, restore string
		by                            *http.Client
		removed                       rooms.Remover
		status                        int
	}{
		{"the lounge", lounge.ID, "/api/admin/rooms/", "/api/admin/removed-rooms/", a.admin, rooms.AdminRemover(), 200},
		{"the book club", bookClub, "/api/admin/private-rooms/", "/api/admin/removed-private-rooms/", o.http, rooms.OverseerRemover(), 204},
	} {
		adminCall(t, p, tc.by, "DELETE", tc.remove+tc.roomID, nil).want(t, "remove "+tc.name, 204, "")
		accessEnded(t, aliceLive, tc.roomID, api.RoomAccessEndedReasonRoomRemoved)
		queueBehindTheGate(t, p, tc.by, "POST", tc.restore+tc.roomID+"/restore", func() {
			if got, err := p.rooms.ListRemoved(t.Context(), tc.removed); err != nil || len(got) != 1 {
				t.Errorf("removed rooms while the gate is held = %+v, %v; want %s", got, err, tc.name)
			}
			// What a removal still holding the gate sends.
			p.events.RoomAccessEnded(tc.roomID, api.RoomAccessEndedReasonRoomRemoved, alice.id)
		}).want(t, "restore "+tc.name+" queued behind the gate", tc.status, "")
		accessEnded(t, aliceLive, tc.roomID, api.RoomAccessEndedReasonRoomRemoved)
		accessGained(t, aliceLive, tc.roomID)
	}
}

func TestARemovedRoomWhoseWipeHasBegunCannotBeRestored(t *testing.T) {
	p := startPublic(t, 100)
	a := newAdmin(t, p, "Admin")
	lounge := p.createRoom(t, "Lounge")
	adminCall(t, p, a.admin, "DELETE", "/api/admin/rooms/"+lounge.ID, nil).want(t, "remove the lounge", 204, "")
	if _, err := p.rooms.BeginWipe(t.Context(), lounge.ID, rooms.WipeByOperator(), func(context.Context, *sql.Tx, []string) ([]string, error) { return nil, nil }); err != nil {
		t.Fatalf("BeginWipe: %v", err)
	}
	if got := removedRooms(t, p, a.admin).Rooms; len(got) != 0 {
		t.Errorf("removed rooms = %+v, want none once its wipe has begun", got)
	}
	adminCall(t, p, a.admin, "POST", "/api/admin/removed-rooms/"+lounge.ID+"/restore", nil).want(t, "restore a room being wiped", 404, "room_not_found")
	if err := p.adminClient(t).WipeRoom(t.Context(), lounge.ID); err != nil {
		t.Fatalf("finishing the wipe: %v", err)
	}
	p.wantRoomContent(t, lounge.ID, false)
}

// Every request the web app's admin page loads with answers 200, for an
// admin and for an overseer, who also loads the private room lists.
func TestTheAdminPageLoadsForAnAdminAndAnOverseer(t *testing.T) {
	p := startPublic(t, 100)
	a := newAdmin(t, p, "Admin")
	o, _ := p.overseer(t, "Overseer")
	p.createRoom(t, "Lounge")
	paths := []string{"/api/admin/link", "/api/admin/invitations", "/api/admin/accounts", "/api/rooms", "/api/admin/removed-rooms"}
	for _, path := range paths {
		adminCall(t, p, a.admin, "GET", path, nil).want(t, "GET "+path+" by an admin", 200, "")
	}
	for _, path := range append(paths, "/api/admin/private-rooms", "/api/admin/removed-private-rooms") {
		adminCall(t, p, o.http, "GET", path, nil).want(t, "GET "+path+" by an overseer", 200, "")
	}
}

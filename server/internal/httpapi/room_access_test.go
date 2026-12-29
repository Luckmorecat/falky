package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kisshot/falky/server/internal/api"
	"github.com/kisshot/falky/server/internal/identity"
	"github.com/kisshot/falky/server/internal/identity/passkeytest"
	"github.com/kisshot/falky/server/internal/rooms"
)

// overseerRoutes are one request to each implemented overseer operation, in
// an order in which each answers success to an overseer with a recent proof
// when visitorID has room access to the private room privateRoomID.
func overseerRoutes(privateRoomID, visitorID string) []adminRoute {
	return []adminRoute{
		{"GET", "/api/admin/private-rooms", nil, 200},
		{"GET", "/api/admin/private-rooms/" + privateRoomID + "/link", nil, 200},
		{"POST", "/api/admin/private-rooms/" + privateRoomID + "/access", nil, 200},
		{"DELETE", "/api/admin/private-rooms/" + privateRoomID + "/access/" + visitorID, nil, 204},
		{"DELETE", "/api/admin/private-rooms/" + privateRoomID + "/blocked/" + visitorID, nil, 204},
		{"POST", "/api/admin/private-rooms/" + privateRoomID + "/link", nil, 200},
		{"DELETE", "/api/admin/private-rooms/" + privateRoomID, nil, 204},
		{"GET", "/api/admin/removed-private-rooms", nil, 200},
		{"POST", "/api/admin/removed-private-rooms/" + privateRoomID + "/restore", nil, 204},
	}
}

// overseer enrolls an account named name in a browser of its own, which
// leaves it a fresh passkey proof, and grants it the overseer grant.
func (p publicServer) overseer(t *testing.T, name string) (browser, *passkeytest.Authenticator) {
	t.Helper()
	c, hc := p.browserWithHTTP(t)
	key := passkeytest.New(t)
	id := enrollAccount(t, p, hc, name, key).Session.Visitor.ID
	if err := p.adminClient(t).GrantOverseer(t.Context(), id); err != nil {
		t.Fatalf("GrantOverseer: %v", err)
	}
	return browser{api: c, http: hc, id: id}, key
}

// roomAccess is the room access list of the private room roomID as b reads it
// through the room creator operation.
func roomAccess(t *testing.T, b browser, roomID string) api.RoomAccessList {
	t.Helper()
	res, err := b.api.ListRoomAccessWithResponse(t.Context(), roomID)
	if err != nil {
		t.Fatalf("ListRoomAccess: %v", err)
	}
	if res.StatusCode() != http.StatusOK || res.JSON200 == nil {
		t.Fatalf("ListRoomAccess = %d %s, want 200", res.StatusCode(), res.Body)
	}
	return *res.JSON200
}

// overseen is the private rooms an overseer b lists, by ID.
func overseen(t *testing.T, p publicServer, b browser) map[string]api.AdminPrivateRoom {
	t.Helper()
	res := adminCall(t, p, b.http, "GET", "/api/admin/private-rooms", nil)
	res.want(t, "GET /api/admin/private-rooms", 200, "")
	var list api.AdminPrivateRoomList
	res.decode(t, &list)
	rooms := make(map[string]api.AdminPrivateRoom)
	for _, r := range list.Rooms {
		rooms[r.Id] = r
	}
	return rooms
}

// holders is who an access list names, by identity, as "name kind", with
// " creator" for the room creator.
func holders(access []api.RoomAccessHolder) []string {
	var out []string
	for _, h := range access {
		s := h.Name + " " + string(h.Kind)
		if h.RoomCreator {
			s += " creator"
		}
		out = append(out, s)
	}
	return out
}

func blockedNames(blocked []api.BlockedIdentity) []string {
	var out []string
	for _, b := range blocked {
		out = append(out, b.Name+" "+string(b.Kind))
	}
	return out
}

// removeAccess removes visitorID's room access to roomID as the room creator
// b and fails unless the answer is status.
func removeAccess(t *testing.T, b browser, roomID, visitorID string, status int, code string) {
	t.Helper()
	res, err := b.api.RemoveRoomAccessWithResponse(t.Context(), roomID, visitorID)
	if err != nil {
		t.Fatalf("RemoveRoomAccess: %v", err)
	}
	what := "RemoveRoomAccess of " + visitorID
	if code == "" {
		if res.StatusCode() != status {
			t.Fatalf("%s = %d %s, want %d", what, res.StatusCode(), res.Body, status)
		}
		return
	}
	wantError(t, what, res.StatusCode(), res.Body, status, code)
}

// openRefused opens the room link with secret as b and fails unless it is
// refused with code.
func openRefused(t *testing.T, b browser, secret, code string) {
	t.Helper()
	res, err := b.api.OpenRoomLinkWithResponse(t.Context(), api.RoomLinkSecret{Secret: secret})
	if err != nil {
		t.Fatalf("OpenRoomLink: %v", err)
	}
	wantError(t, "OpenRoomLink", res.StatusCode(), res.Body, http.StatusForbidden, code)
}

func TestOverseerOperationsRefuseEveryoneButARecentlyVerifiedOverseer(t *testing.T) {
	p := startPublic(t, 100)
	a := newAdmin(t, p, "Admin")
	o, key := p.overseer(t, "Overseer")
	_, disabled := p.browserWithHTTP(t)
	disabledID := enrollAccount(t, p, disabled, "Former overseer", passkeytest.New(t)).Session.Visitor.ID
	if _, err := p.identity.SetOverseer(t.Context(), disabledID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := p.identity.DisableAccount(t.Context(), disabledID); err != nil {
		t.Fatal(err)
	}
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	rita, _ := p.roomGuest(t, secretOf(t, bookClub.Link), "Rita")
	_, member := p.browserWithHTTP(t)
	enrollAccount(t, p, member, "Member", passkeytest.New(t))
	g, guest := p.browserWithHTTP(t)
	p.enter(t, g, "Guest")
	_, none := p.browserWithHTTP(t)

	routes := overseerRoutes(bookClub.Room.Id, rita.id)
	for _, route := range routes {
		what := route.method + " " + route.path
		adminCall(t, p, none, route.method, route.path, route.body).want(t, what+" without a session", 401, "visitor_required")
		adminCall(t, p, disabled, route.method, route.path, route.body).want(t, what+" from a disabled overseer", 401, "visitor_required")
		adminCall(t, p, guest, route.method, route.path, route.body).want(t, what+" from a guest", 403, "admin_required")
		adminCall(t, p, member, route.method, route.path, route.body).want(t, what+" from an account that is not an admin", 403, "admin_required")
		adminCall(t, p, rita.http, route.method, route.path, route.body).want(t, what+" from a room guest with room access", 403, "admin_required")
		adminCall(t, p, alice.http, route.method, route.path, route.body).want(t, what+" from the room creator", 403, "admin_required")
		adminCall(t, p, a.admin, route.method, route.path, route.body).want(t, what+" from an admin", 403, "overseer_required")
	}
	// The overseer check comes before the proof check: an admin that is not
	// an overseer is never asked to verify a passkey.
	p.clock.Advance(identity.RecentProofTTL + time.Minute)
	for _, route := range routes {
		what := route.method + " " + route.path
		adminCall(t, p, a.admin, route.method, route.path, route.body).want(t, what+" from an admin without a recent proof", 403, "overseer_required")
		adminCall(t, p, o.http, route.method, route.path, route.body).want(t, what+" from an overseer without a recent proof", 403, "recent_proof_required")
	}
	if got := roomAccess(t, alice, bookClub.Room.Id); len(got.Access) != 2 || len(got.Blocked) != 0 {
		t.Fatalf("room access after refusals = %+v, want Alice and Rita and no one blocked", got)
	}
	if got := secretOf(t, getLink(t, alice, bookClub.Room.Id)); got != secretOf(t, bookClub.Link) {
		t.Fatal("the room link changed after refusals")
	}

	reauthenticate(t, p, o.http, key)
	for _, route := range routes {
		adminCall(t, p, o.http, route.method, route.path, route.body).want(t, route.method+" "+route.path+" from an overseer", route.success, "")
	}
}

// getLink is the room link of roomID as the room creator b reads it.
func getLink(t *testing.T, b browser, roomID string) api.RoomLink {
	t.Helper()
	res, err := b.api.GetRoomLinkWithResponse(t.Context(), roomID)
	if err != nil || res.StatusCode() != http.StatusOK || res.JSON200 == nil {
		t.Fatalf("GetRoomLink = %v, %v", res, err)
	}
	return *res.JSON200
}

func TestAnOverseerListsEveryPrivateRoomWithWhoMayEnterIt(t *testing.T) {
	p := startPublic(t, 100)
	o, _ := p.overseer(t, "Overseer")
	p.createRoom(t, "Lounge")
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	secret := secretOf(t, bookClub.Link)
	p.clock.Advance(time.Minute)
	rita, _ := p.roomGuest(t, secret, "Rita")
	p.clock.Advance(time.Minute)
	olga := p.guest(t, "Olga")
	openRoomLink(t, olga, secret)
	bob := p.account(t, "Bob", false)
	openRoomLink(t, bob, secret)
	p.clock.Advance(time.Minute)
	removeAccess(t, alice, bookClub.Room.Id, bob.id, http.StatusNoContent, "")
	carol := p.account(t, "Carol", true)
	chess := createPrivate(t, carol, "Chess")
	// A wipe that has begun and not finished leaves the room's record behind.
	wiping := createPrivate(t, carol, "Wiping")
	if _, err := p.rooms.BeginWipe(t.Context(), wiping.Room.Id, rooms.WipeByOperator(), func(context.Context, *sql.Tx, []string) ([]string, error) { return nil, nil }); err != nil {
		t.Fatalf("BeginWipe: %v", err)
	}

	list := overseen(t, p, o)
	if len(list) != 2 {
		t.Fatalf("overseer lists %+v, want Book club and Chess only", list)
	}
	book := list[bookClub.Room.Id]
	if book.Name != "Book club" || book.Creator.Name != "Alice" || book.Creator.VisitorId != alice.id {
		t.Errorf("Book club listed as %+v", book)
	}
	if !book.WipesAt.After(book.LastUsedAt) {
		t.Errorf("Book club wipes at %v, last used at %v; want a wipe after the last use", book.WipesAt, book.LastUsedAt)
	}
	if got, want := holders(book.Access), []string{"Alice account creator", "Rita room_guest", "Olga guest"}; !slices.Equal(got, want) {
		t.Errorf("Book club's room access = %q, want %q", got, want)
	}
	if got, want := blockedNames(book.Blocked), []string{"Bob account"}; !slices.Equal(got, want) {
		t.Errorf("Book club's blocked = %q, want %q", got, want)
	}
	if book.Access[1].VisitorId != rita.id || !book.Access[1].GrantedAt.Equal(p.clock.Now().Add(-2*time.Minute).Truncate(time.Second)) {
		t.Errorf("Rita's room access = %+v", book.Access[1])
	}
	if chess := list[chess.Room.Id]; chess.Name != "Chess" || len(chess.Access) != 1 || chess.Blocked == nil {
		t.Errorf("Chess listed as %+v, want its room creator alone and an empty blocked list", chess)
	}

	// The list never shows what is inside a room.
	posted(t, alice.api, bookClub.Room.Id, "secret", "words for the room only")
	raw := adminCall(t, p, o.http, "GET", "/api/admin/private-rooms", nil)
	if strings.Contains(string(raw.body), "words for the room only") || strings.Contains(string(raw.body), secret) {
		t.Errorf("the overseer list shows content or the room link: %s", raw.body)
	}
}

func TestAnOverseerWithoutRoomAccessSeesNothingInsideAPrivateRoom(t *testing.T) {
	p := startPublic(t, 100)
	o, _ := p.overseer(t, "Overseer")
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	message := posted(t, alice.api, bookClub.Room.Id, "private", "in the book club")
	file := postedAttachment(t, p, alice, bookClub.Room.Id, "secret.txt")
	live := p.connectLive(t, o.http)
	const missingRoom, missingMessage = "01JBX7A2K9D4F6H8M0P3R5T7VW", "01JBX8C4N2F6H8K0P3R5T7W9YZ"

	for _, call := range roomScopedCalls(t, p) {
		if strings.HasSuffix(call.name, "RoomAccess") {
			continue
		}
		status, body := call.do(o, bookClub.Room.Id, message.Id)
		wantStatus, wantBody := call.do(o, missingRoom, missingMessage)
		if status != wantStatus || errorCode(body) != errorCode(wantBody) || status < 400 {
			t.Errorf("%s by an overseer = %d %s; for a missing room %d %s", call.name, status, body, wantStatus, wantBody)
		}
	}
	for op, call := range attachmentScopedCalls {
		if status, _, body := attachmentRequest(t, p, o.http, call.method, strings.Replace(call.path, "%s", file, 1), "", nil); status != http.StatusNotFound {
			t.Errorf("%s by an overseer = %d %s, want 404", op, status, body)
		}
	}
	if _, ok := listed(t, o)[bookClub.Room.Id]; ok {
		t.Error("an overseer without room access lists the private room")
	}
	posted(t, alice.api, bookClub.Room.Id, "later", "later in the book club")
	sentinel(t, live, o)
}

func TestAnOverseerTakesRoomAccessLikeAnyoneWithTheLink(t *testing.T) {
	p := startPublic(t, 100)
	o, _ := p.overseer(t, "Overseer")
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	posted(t, alice.api, bookClub.Room.Id, "before", "before the overseer came")
	live := p.connectLive(t, o.http)

	res := adminCall(t, p, o.http, "POST", "/api/admin/private-rooms/"+bookClub.Room.Id+"/access", nil)
	res.want(t, "take room access", 200, "")
	var room api.Room
	res.decode(t, &room)
	if room.Id != bookClub.Room.Id || !room.Private || room.IsCreator {
		t.Errorf("take room access = %+v, want the private room as a member sees it", room)
	}
	if got, err := nextOf(t, live, api.EventTypeRoomAccessGained).Payload.AsRoom(); err != nil || got.Id != bookClub.Room.Id {
		t.Errorf("room.access.gained = %+v, %v", got, err)
	}
	if _, ok := listed(t, o)[bookClub.Room.Id]; !ok {
		t.Error("the overseer does not list the room it took room access to")
	}
	if got := history(t, o.api, bookClub.Room.Id, api.ListMessagesParams{}); len(got) != 1 {
		t.Errorf("history read by the overseer = %+v, want Alice's message", got)
	}
	if got := holders(roomAccess(t, alice, bookClub.Room.Id).Access); !slices.Contains(got, "Overseer account") {
		t.Errorf("room access = %q, want the overseer listed as anyone else", got)
	}

	adminCall(t, p, o.http, "POST", "/api/admin/private-rooms/"+bookClub.Room.Id+"/access", nil).want(t, "take room access again", 200, "")
	sentinel(t, live, o)
	if n := strings.Count(p.logs.String(), `"msg":"overseer took room access"`); n != 1 {
		t.Errorf("logs hold %d lines for taking room access, want 1:\n%s", n, p.logs.String())
	}
	if logs := p.logs.String(); !strings.Contains(logs, `"by":"`+o.id+`"`) {
		t.Errorf("logs do not name the overseer:\n%s", logs)
	}

	lounge := p.createRoom(t, "Lounge")
	for name, id := range map[string]string{"an ordinary room": lounge.ID, "a missing room": "01JBX7A2K9D4F6H8M0P3R5T7VW"} {
		adminCall(t, p, o.http, "POST", "/api/admin/private-rooms/"+id+"/access", nil).want(t, "take room access to "+name, 404, "room_not_found")
	}
}

func TestAnOverseerReadsAndReplacesAnyRoomLink(t *testing.T) {
	p := startPublic(t, 100)
	o, _ := p.overseer(t, "Overseer")
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	old := secretOf(t, bookClub.Link)
	rita, _ := p.roomGuest(t, old, "Rita")
	ritaLive := p.connectLive(t, rita.http)
	participant := p.inVoice(t, rita.api, api.Visitor{Id: rita.id}, bookClub.Room.Id)
	nextOf(t, ritaLive, api.EventTypeOccupancyChanged)

	res := adminCall(t, p, o.http, "GET", "/api/admin/private-rooms/"+bookClub.Room.Id+"/link", nil)
	res.want(t, "read the room link", 200, "")
	var link api.RoomLink
	res.decode(t, &link)
	if link != bookClub.Link {
		t.Errorf("room link read by the overseer = %+v, want %+v", link, bookClub.Link)
	}

	res = adminCall(t, p, o.http, "POST", "/api/admin/private-rooms/"+bookClub.Room.Id+"/link", nil)
	res.want(t, "replace the room link", 200, "")
	res.decode(t, &link)
	secret := secretOf(t, link)
	if secret == old || getLink(t, alice, bookClub.Room.Id) != link {
		t.Errorf("replaced room link %+v, want a new one the room creator reads too", link)
	}
	ended := nextOf(t, ritaLive, api.EventTypeRoomAccessEnded)
	if e, err := ended.Payload.AsRoomAccessEnded(); err != nil || e.RoomId != bookClub.Room.Id || e.Reason != api.RoomAccessEndedReasonLinkReplaced {
		t.Errorf("room.access.ended = %+v, %v", e, err)
	}
	if !slices.Contains(p.livekit.Removed(), participant) {
		t.Errorf("removed from voice %+v, want Rita's participant", p.livekit.Removed())
	}
	openRefused(t, p.guest(t, "Olga"), old, "invalid_link")
	logs := p.logs.String()
	if !strings.Contains(logs, `"msg":"overseer replaced room link"`) || !strings.Contains(logs, `"by":"`+o.id+`"`) {
		t.Errorf("logs lack the overseer's replacement:\n%s", logs)
	}
	if strings.Contains(logs, secret) || strings.Contains(logs, old) {
		t.Errorf("logs reveal a room link:\n%s", logs)
	}

	lounge := p.createRoom(t, "Lounge")
	for _, method := range []string{"GET", "POST"} {
		adminCall(t, p, o.http, method, "/api/admin/private-rooms/"+lounge.ID+"/link", nil).want(t, method+" the link of an ordinary room", 404, "room_not_found")
	}
}

func TestAnOverseerChangeQueuedOnTheGateStopsWhenTheGrantIsRevoked(t *testing.T) {
	p := startPublic(t, 100)
	o, _ := p.overseer(t, "Overseer")
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	rita, _ := p.roomGuest(t, secretOf(t, bookClub.Link), "Rita")

	queueBehindTheGate(t, p, o.http, "POST", "/api/admin/private-rooms/"+bookClub.Room.Id+"/link", func() {
		if err := p.adminClient(t).RevokeOverseer(t.Context(), o.id); err != nil {
			t.Fatal(err)
		}
	}).want(t, "replace queued behind a revoke", 403, "admin_required")
	if err := p.adminClient(t).GrantOverseer(t.Context(), o.id); err != nil {
		t.Fatal(err)
	}
	queueBehindTheGate(t, p, o.http, "DELETE", "/api/admin/private-rooms/"+bookClub.Room.Id+"/access/"+rita.id, func() {
		if err := p.adminClient(t).RevokeOverseer(t.Context(), o.id); err != nil {
			t.Fatal(err)
		}
	}).want(t, "removal queued behind a revoke", 403, "admin_required")
	if getLink(t, alice, bookClub.Room.Id) != bookClub.Link {
		t.Error("the room link changed after a refused replacement")
	}
	if got := roomAccess(t, alice, bookClub.Room.Id); len(got.Access) != 2 || len(got.Blocked) != 0 {
		t.Errorf("room access after a refused removal = %+v", got)
	}
}

func TestTheRoomCreatorAloneListsRoomAccessThroughTheRoom(t *testing.T) {
	p := startPublic(t, 100)
	o, _ := p.overseer(t, "Overseer")
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	rita, _ := p.roomGuest(t, secretOf(t, bookClub.Link), "Rita")

	got := roomAccess(t, alice, bookClub.Room.Id)
	if names := holders(got.Access); !slices.Equal(names, []string{"Alice account creator", "Rita room_guest"}) || got.Access[1].VisitorId != rita.id {
		t.Errorf("room access = %+v", got)
	}
	if got.Blocked == nil || len(got.Blocked) != 0 {
		t.Errorf("blocked = %#v, want an empty list", got.Blocked)
	}
	res, err := rita.api.ListRoomAccessWithResponse(t.Context(), bookClub.Room.Id)
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, "ListRoomAccess by a member", res.StatusCode(), res.Body, http.StatusForbidden, "not_room_creator")
	res, err = o.api.ListRoomAccessWithResponse(t.Context(), bookClub.Room.Id)
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, "ListRoomAccess by an overseer without room access", res.StatusCode(), res.Body, http.StatusNotFound, "room_not_found")
	adminCall(t, p, o.http, "POST", "/api/admin/private-rooms/"+bookClub.Room.Id+"/access", nil).want(t, "take room access", 200, "")
	res, err = o.api.ListRoomAccessWithResponse(t.Context(), bookClub.Room.Id)
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, "ListRoomAccess by an overseer with room access", res.StatusCode(), res.Body, http.StatusForbidden, "not_room_creator")
}

func TestRemovingRoomAccessEndsItAtOnceAndBlocksTheLinkUntilAllowed(t *testing.T) {
	p := startPublic(t, 100)
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	secret := secretOf(t, bookClub.Link)
	rita, _ := p.roomGuest(t, secret, "Rita")
	olga := p.guest(t, "Olga")
	ritaLive := p.connectLive(t, rita.http)
	participant := p.inVoice(t, rita.api, api.Visitor{Id: rita.id}, bookClub.Room.Id)
	nextOf(t, ritaLive, api.EventTypeOccupancyChanged)

	removeAccess(t, alice, bookClub.Room.Id, rita.id, http.StatusNoContent, "")
	ended := nextOf(t, ritaLive, api.EventTypeRoomAccessEnded)
	if e, err := ended.Payload.AsRoomAccessEnded(); err != nil || e.RoomId != bookClub.Room.Id || e.Reason != api.RoomAccessEndedReasonAccessRemoved {
		t.Errorf("room.access.ended = %+v, %v", e, err)
	}
	if !slices.Contains(p.livekit.Removed(), participant) {
		t.Errorf("removed from voice %+v, want Rita's participant", p.livekit.Removed())
	}
	posted(t, alice.api, bookClub.Room.Id, "after", "after Rita was removed")
	sentinel(t, ritaLive, rita)
	if _, ok := listed(t, rita)[bookClub.Room.Id]; ok {
		t.Error("Rita still lists the room")
	}
	joined := joinVoice(t, rita.api, bookClub.Room.Id)
	wantError(t, "joining the voice after removal", joined.StatusCode(), joined.Body, http.StatusNotFound, "room_not_found")
	if n := p.count(t, "SELECT count(*) FROM identities WHERE id='"+rita.id+"'"); n != 1 {
		t.Error("removing a room guest's last room access removed its identity")
	}
	got := roomAccess(t, alice, bookClub.Room.Id)
	if names := blockedNames(got.Blocked); !slices.Equal(names, []string{"Rita room_guest"}) || got.Blocked[0].VisitorId != rita.id || len(got.Access) != 1 {
		t.Errorf("room access after removal = %+v", got)
	}
	logs := p.logs.String()
	if !strings.Contains(logs, `"msg":"room access removed"`) || !strings.Contains(logs, `"identity":"`+rita.id+`"`) || !strings.Contains(logs, `"by":"`+alice.id+`"`) {
		t.Errorf("logs lack the removal:\n%s", logs)
	}

	// The link refuses Rita, and only her: a new room guest still enters.
	openRefused(t, rita, secret, "room_access_blocked")
	nina, _ := p.roomGuest(t, secret, "Nina")
	if _, ok := listed(t, nina)[bookClub.Room.Id]; !ok {
		t.Error("a new room guest entering by the link lacks the room")
	}
	// Removing again changes nothing, so logs nothing; an identity with
	// neither is unknown.
	removeAccess(t, alice, bookClub.Room.Id, rita.id, http.StatusNoContent, "")
	removeAccess(t, alice, bookClub.Room.Id, olga.id, http.StatusNotFound, "room_access_not_found")
	if got := roomAccess(t, alice, bookClub.Room.Id); len(got.Blocked) != 1 {
		t.Errorf("blocked after removing again = %+v, want Rita alone", got.Blocked)
	}
	wantLogged(t, p, "room access removed", 1)
	// Blocks outlast a replaced link.
	replaced, err := alice.api.ReplaceRoomLinkWithResponse(t.Context(), bookClub.Room.Id)
	if err != nil || replaced.StatusCode() != http.StatusOK {
		t.Fatalf("ReplaceRoomLink = %v, %v", replaced, err)
	}
	secret = secretOf(t, *replaced.JSON200)
	openRefused(t, rita, secret, "room_access_blocked")

	// Allowing her again does not give room access back; the link does.
	for range 2 {
		res, err := alice.api.AllowRoomAccessWithResponse(t.Context(), bookClub.Room.Id, rita.id)
		if err != nil || res.StatusCode() != http.StatusNoContent {
			t.Fatalf("AllowRoomAccess = %v, %v", res, err)
		}
	}
	if got := roomAccess(t, alice, bookClub.Room.Id); len(got.Blocked) != 0 || slices.ContainsFunc(got.Access, func(h api.RoomAccessHolder) bool { return h.VisitorId == rita.id }) {
		t.Errorf("room access after allowing Rita = %+v, want her neither blocked nor holding room access", got)
	}
	openRoomLink(t, rita, secret)
	if _, ok := listed(t, rita)[bookClub.Room.Id]; !ok {
		t.Error("Rita lacks the room after opening the link once allowed")
	}
	wantLogged(t, p, "room access allowed again", 1)
}

// wantLogged fails unless p's logs hold n lines with the message msg.
func wantLogged(t *testing.T, p publicServer, msg string, n int) {
	t.Helper()
	logs := p.logs.String()
	if got := strings.Count(logs, `"msg":"`+msg+`"`); got != n {
		t.Errorf("logs hold %d lines %q, want %d:\n%s", got, msg, n, logs)
	}
}

func TestAManagerWithoutAnIdentityMayManageNoRoom(t *testing.T) {
	p := startPublic(t, 100)
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	secret := secretOf(t, bookClub.Link)
	rita, _ := p.roomGuest(t, secret, "Rita")
	nina, _ := p.roomGuest(t, secret, "Nina")
	removeAccess(t, alice, bookClub.Room.Id, nina.id, http.StatusNoContent, "")

	for name, by := range map[string]rooms.Manager{"a room creator without an identity": rooms.ByCreator(""), "the zero Manager": {}} {
		calls := map[string]error{}
		_, calls["Link"] = p.rooms.Link(t.Context(), bookClub.Room.Id, by)
		_, calls["Access"] = p.rooms.Access(t.Context(), bookClub.Room.Id, by)
		_, _, calls["ReplaceLink"] = p.rooms.ReplaceLink(t.Context(), bookClub.Room.Id, by)
		_, calls["RemoveAccess"] = p.rooms.RemoveAccess(t.Context(), bookClub.Room.Id, rita.id, by)
		_, calls["Allow"] = p.rooms.Allow(t.Context(), bookClub.Room.Id, nina.id, by)
		for call, err := range calls {
			if !errors.Is(err, rooms.ErrNotFound) {
				t.Errorf("%s by %s = %v, want ErrNotFound", call, name, err)
			}
		}
	}
	if got := getLink(t, alice, bookClub.Room.Id); got != bookClub.Link {
		t.Errorf("room link = %q, want it unchanged", got)
	}
	got := roomAccess(t, alice, bookClub.Room.Id)
	if names := holders(got.Access); !slices.Equal(names, []string{"Alice account creator", "Rita room_guest"}) || !slices.Equal(blockedNames(got.Blocked), []string{"Nina room_guest"}) {
		t.Errorf("room access = %+v, want it unchanged", got)
	}
	if link, err := p.rooms.Link(t.Context(), bookClub.Room.Id, rooms.ByOverseer()); err != nil || link != secret {
		t.Errorf("Link by an overseer = %q, %v; want the room link", link, err)
	}
}

func TestOnlyTheRoomCreatorManagesRoomAccessThroughTheRoom(t *testing.T) {
	p := startPublic(t, 100)
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	rita, _ := p.roomGuest(t, secretOf(t, bookClub.Link), "Rita")
	olga := p.guest(t, "Olga")

	removeAccess(t, rita, bookClub.Room.Id, alice.id, http.StatusForbidden, "not_room_creator")
	removeAccess(t, olga, bookClub.Room.Id, rita.id, http.StatusNotFound, "room_not_found")
	allowed, err := rita.api.AllowRoomAccessWithResponse(t.Context(), bookClub.Room.Id, rita.id)
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, "AllowRoomAccess by a member", allowed.StatusCode(), allowed.Body, http.StatusForbidden, "not_room_creator")
	lounge := p.createRoom(t, "Lounge")
	removeAccess(t, alice, lounge.ID, olga.id, http.StatusForbidden, "not_room_creator")
	if got := roomAccess(t, alice, bookClub.Room.Id); len(got.Access) != 2 || len(got.Blocked) != 0 {
		t.Errorf("room access after refusals = %+v", got)
	}
}

func TestTheRoomCreatorsOwnRoomAccessCannotBeRemoved(t *testing.T) {
	p := startPublic(t, 100)
	o, _ := p.overseer(t, "Overseer")
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")

	removeAccess(t, alice, bookClub.Room.Id, alice.id, http.StatusConflict, "identity_is_room_creator")
	adminCall(t, p, o.http, "DELETE", "/api/admin/private-rooms/"+bookClub.Room.Id+"/access/"+alice.id, nil).want(t, "an overseer removing the room creator", 409, "identity_is_room_creator")
	if got := roomAccess(t, alice, bookClub.Room.Id); len(got.Access) != 1 || len(got.Blocked) != 0 {
		t.Errorf("room access = %+v, want the room creator's unchanged", got)
	}
}

func TestAnOverseerRemovesAndAllowsRoomAccessInAnyPrivateRoom(t *testing.T) {
	p := startPublic(t, 100)
	o, _ := p.overseer(t, "Overseer")
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	secret := secretOf(t, bookClub.Link)
	rita, _ := p.roomGuest(t, secret, "Rita")
	olga := p.guest(t, "Olga")
	ritaLive := p.connectLive(t, rita.http)
	base := "/api/admin/private-rooms/" + bookClub.Room.Id

	adminCall(t, p, o.http, "DELETE", base+"/access/"+rita.id, nil).want(t, "overseer removes Rita", 204, "")
	if e, err := nextOf(t, ritaLive, api.EventTypeRoomAccessEnded).Payload.AsRoomAccessEnded(); err != nil || e.Reason != api.RoomAccessEndedReasonAccessRemoved {
		t.Errorf("room.access.ended = %+v, %v", e, err)
	}
	openRefused(t, rita, secret, "room_access_blocked")
	if got := blockedNames(overseen(t, p, o)[bookClub.Room.Id].Blocked); !slices.Equal(got, []string{"Rita room_guest"}) {
		t.Errorf("blocked = %q, want Rita", got)
	}
	logs := p.logs.String()
	if !strings.Contains(logs, `"msg":"room access removed"`) || !strings.Contains(logs, `"by":"`+o.id+`"`) {
		t.Errorf("logs lack the overseer's removal:\n%s", logs)
	}
	adminCall(t, p, o.http, "DELETE", base+"/access/"+rita.id, nil).want(t, "overseer removes Rita again", 204, "")
	adminCall(t, p, o.http, "DELETE", base+"/access/"+olga.id, nil).want(t, "overseer removes an identity without room access", 404, "room_access_not_found")
	adminCall(t, p, o.http, "DELETE", "/api/admin/private-rooms/01JBX7A2K9D4F6H8M0P3R5T7VW/access/"+rita.id, nil).want(t, "overseer removes in a missing room", 404, "room_not_found")

	adminCall(t, p, o.http, "DELETE", base+"/blocked/"+rita.id, nil).want(t, "overseer allows Rita again", 204, "")
	adminCall(t, p, o.http, "DELETE", base+"/blocked/"+rita.id, nil).want(t, "overseer allows Rita once more", 204, "")
	adminCall(t, p, o.http, "DELETE", base+"/blocked/"+olga.id, nil).want(t, "overseer allows someone not blocked", 204, "")
	adminCall(t, p, o.http, "DELETE", "/api/admin/private-rooms/01JBX7A2K9D4F6H8M0P3R5T7VW/blocked/"+rita.id, nil).want(t, "overseer allows in a missing room", 404, "room_not_found")
	wantLogged(t, p, "room access removed", 1)
	wantLogged(t, p, "room access allowed again", 1)
	if _, ok := listed(t, rita)[bookClub.Room.Id]; ok {
		t.Error("allowing Rita again gave her room access back")
	}
	openRoomLink(t, rita, secret)
}

func TestARoomCreatorMayRemoveAnOverseerWhoMayTakeRoomAccessAgain(t *testing.T) {
	p := startPublic(t, 100)
	o, _ := p.overseer(t, "Overseer")
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	secret := secretOf(t, bookClub.Link)
	take := "/api/admin/private-rooms/" + bookClub.Room.Id + "/access"
	adminCall(t, p, o.http, "POST", take, nil).want(t, "take room access", 200, "")
	live := p.connectLive(t, o.http)

	removeAccess(t, alice, bookClub.Room.Id, o.id, http.StatusNoContent, "")
	if e, err := nextOf(t, live, api.EventTypeRoomAccessEnded).Payload.AsRoomAccessEnded(); err != nil || e.Reason != api.RoomAccessEndedReasonAccessRemoved {
		t.Errorf("room.access.ended = %+v, %v", e, err)
	}
	if _, ok := listed(t, o)[bookClub.Room.Id]; ok {
		t.Error("the removed overseer still lists the room")
	}
	openRefused(t, o, secret, "room_access_blocked")

	adminCall(t, p, o.http, "POST", take, nil).want(t, "take room access again", 200, "")
	nextOf(t, live, api.EventTypeRoomAccessGained)
	got := roomAccess(t, alice, bookClub.Room.Id)
	if len(got.Blocked) != 0 || !slices.Contains(holders(got.Access), "Overseer account") {
		t.Errorf("room access after the overseer took it again = %+v, want the overseer holding it and not blocked", got)
	}
}

func TestBlocksOfRemovedIdentitiesAreNotListedAndGoWithAWipe(t *testing.T) {
	p := startPublic(t, 100)
	o, _ := p.overseer(t, "Overseer")
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	rita, _ := p.roomGuest(t, secretOf(t, bookClub.Link), "Rita")
	removeAccess(t, alice, bookClub.Room.Id, rita.id, http.StatusNoContent, "")
	p.exec(t, "INSERT INTO room_blocks (room_id, identity_id, blocked_at) VALUES (?, ?, 0)", bookClub.Room.Id, "01JBX6Z8Q3M5W2K7R9T4V1C0DE")

	if got := blockedNames(roomAccess(t, alice, bookClub.Room.Id).Blocked); !slices.Equal(got, []string{"Rita room_guest"}) {
		t.Errorf("blocked = %q, want Rita alone", got)
	}
	if got := blockedNames(overseen(t, p, o)[bookClub.Room.Id].Blocked); !slices.Equal(got, []string{"Rita room_guest"}) {
		t.Errorf("blocked listed to an overseer = %q, want Rita alone", got)
	}

	wipe(t, alice, bookClub.Room.Id)
	p.wantRoomContent(t, bookClub.Room.Id, false)
	if n := p.count(t, "SELECT count(*) FROM room_blocks"); n != 0 {
		t.Errorf("%d blocks outlived the wipe of their room", n)
	}
}

// Integration acceptance I3: oversight, walked end to end.
func TestAnOverseerSeesAPrivateRoomButReadsItOnlyAfterTakingRoomAccess(t *testing.T) {
	p := startPublic(t, 100)
	o, _ := p.overseer(t, "Overseer")
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	p.roomGuest(t, secretOf(t, bookClub.Link), "Rita")
	posted(t, alice.api, bookClub.Room.Id, "first", "for the book club only")

	room, ok := overseen(t, p, o)[bookClub.Room.Id]
	if !ok || room.Name != "Book club" || room.Creator.VisitorId != alice.id {
		t.Fatalf("the overseer lists %+v, want Book club by Alice", room)
	}
	if got, want := holders(room.Access), []string{"Alice account creator", "Rita room_guest"}; !slices.Equal(got, want) {
		t.Errorf("room access the overseer sees = %q, want %q", got, want)
	}
	read, err := o.api.ListMessagesWithResponse(t.Context(), bookClub.Room.Id, &api.ListMessagesParams{})
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, "ListMessages by an overseer without room access", read.StatusCode(), read.Body, http.StatusNotFound, "room_not_found")

	p.clock.Advance(time.Minute)
	adminCall(t, p, o.http, "POST", "/api/admin/private-rooms/"+bookClub.Room.Id+"/access", nil).want(t, "take room access", 200, "")
	if got := history(t, o.api, bookClub.Room.Id, api.ListMessagesParams{}); len(got) != 1 || got[0].Body != "for the book club only" {
		t.Errorf("history read by the overseer with room access = %+v, want Alice's message", got)
	}
	if got := holders(roomAccess(t, alice, bookClub.Room.Id).Access); !slices.Equal(got, []string{"Alice account creator", "Rita room_guest", "Overseer account"}) {
		t.Errorf("room access the room creator sees = %q, want the overseer listed last", got)
	}
}

// Integration acceptance I4: an unwanted account, walked end to end.
func TestARoomCreatorRemovesAnAccountWhoseLinkIsRefusedUntilAllowedAgain(t *testing.T) {
	p := startPublic(t, 100)
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	secret := secretOf(t, bookClub.Link)
	bob := p.account(t, "Bob", false)
	openRoomLink(t, bob, secret)
	posted(t, alice.api, bookClub.Room.Id, "first", "before Bob left")
	bobLive := p.connectLive(t, bob.http)

	removeAccess(t, alice, bookClub.Room.Id, bob.id, http.StatusNoContent, "")
	if e, err := nextOf(t, bobLive, api.EventTypeRoomAccessEnded).Payload.AsRoomAccessEnded(); err != nil || e.RoomId != bookClub.Room.Id || e.Reason != api.RoomAccessEndedReasonAccessRemoved {
		t.Errorf("room.access.ended = %+v, %v", e, err)
	}
	openRefused(t, bob, secret, "room_access_blocked")
	if _, ok := listed(t, bob)[bookClub.Room.Id]; ok {
		t.Error("Bob lists the room after a refused open")
	}
	read, err := bob.api.ListMessagesWithResponse(t.Context(), bookClub.Room.Id, &api.ListMessagesParams{})
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, "ListMessages by a blocked account", read.StatusCode(), read.Body, http.StatusNotFound, "room_not_found")

	allowed, err := alice.api.AllowRoomAccessWithResponse(t.Context(), bookClub.Room.Id, bob.id)
	if err != nil || allowed.StatusCode() != http.StatusNoContent {
		t.Fatalf("AllowRoomAccess = %v, %v", allowed, err)
	}
	if room := openRoomLink(t, bob, secret); room.Id != bookClub.Room.Id {
		t.Errorf("open after allowing again = %+v, want Book club", room)
	}
	if got := history(t, bob.api, bookClub.Room.Id, api.ListMessagesParams{}); len(got) != 1 {
		t.Errorf("history read by Bob after allowing again = %+v, want Alice's message", got)
	}
}

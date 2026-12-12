package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/go-webauthn/webauthn/protocol"

	"github.com/kisshot/falky/server/internal/api"
	"github.com/kisshot/falky/server/internal/identity"
	"github.com/kisshot/falky/server/internal/identity/passkeytest"
	"github.com/kisshot/falky/server/internal/realtime"
	"github.com/kisshot/falky/server/internal/voice"
)

type adminResponse struct {
	status int
	body   []byte
	header http.Header
}

// adminCall sends a request through c with this server's origin and a JSON
// body when body is not nil, and returns the response whatever it is.
func adminCall(t *testing.T, p publicServer, c *http.Client, method, path string, body any) adminResponse {
	t.Helper()
	var raw []byte
	if body != nil {
		var err error
		if raw, err = json.Marshal(body); err != nil {
			t.Fatal(err)
		}
	}
	req, err := http.NewRequestWithContext(t.Context(), method, p.srv.URL+path, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Origin", testOrigin)
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	answer, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return adminResponse{status: res.StatusCode, body: answer, header: res.Header}
}

func (r adminResponse) want(t *testing.T, what string, status int, code string) {
	t.Helper()
	if code == "" {
		if r.status != status {
			t.Fatalf("%s = %d %s, want %d", what, r.status, r.body, status)
		}
		return
	}
	wantError(t, what, r.status, r.body, status, code)
}

func (r adminResponse) decode(t *testing.T, v any) {
	t.Helper()
	if err := json.Unmarshal(r.body, v); err != nil {
		t.Fatalf("decode %s: %v", r.body, err)
	}
}

type adminRoute struct {
	method, path string
	body         any
	// success is the status an admin with a recent proof gets the first
	// time the routes are called in order.
	success int
}

// adminRoutes are one request to each admin operation, with targets that
// exist unless a refusal comes first.
func adminRoutes(roomID, invitationID, accountID string) []adminRoute {
	return []adminRoute{
		{"POST", "/api/admin/rooms", map[string]any{"name": "Created"}, 201},
		{"PATCH", "/api/admin/rooms/" + roomID, map[string]any{"name": "Renamed"}, 200},
		{"GET", "/api/admin/link", nil, 200},
		{"POST", "/api/admin/link/rotate", nil, 200},
		{"GET", "/api/admin/invitations", nil, 200},
		{"POST", "/api/admin/invitations", nil, 201},
		{"DELETE", "/api/admin/invitations/" + invitationID, nil, 204},
		{"GET", "/api/admin/accounts", nil, 200},
		{"PUT", "/api/admin/accounts/" + accountID + "/private-rooms", nil, 204},
		{"DELETE", "/api/admin/accounts/" + accountID + "/private-rooms", nil, 204},
		{"POST", "/api/admin/accounts/" + accountID + "/disable", nil, 204},
		{"DELETE", "/api/admin/rooms/" + roomID, nil, 204},
		{"GET", "/api/admin/removed-rooms", nil, 200},
		{"POST", "/api/admin/removed-rooms/" + roomID + "/restore", map[string]any{"name": "Lounge 2"}, 200},
	}
}

type adminFixture struct {
	p       publicServer
	admin   *http.Client
	adminID string
	key     *passkeytest.Authenticator
}

// newAdmin enrolls an account, which leaves its browser with a fresh passkey
// proof, and grants it the admin flag through the operator socket.
func newAdmin(t *testing.T, p publicServer, name string) adminFixture {
	t.Helper()
	_, c := p.browserWithHTTP(t)
	key := passkeytest.New(t)
	id := enrollAccount(t, p, c, name, key).Session.Visitor.ID
	if err := p.adminClient(t).GrantAdmin(t.Context(), id); err != nil {
		t.Fatalf("GrantAdmin: %v", err)
	}
	return adminFixture{p: p, admin: c, adminID: id, key: key}
}

// newOverseer is newAdmin for an account holding only the overseer grant.
func newOverseer(t *testing.T, p publicServer, name string) adminFixture {
	t.Helper()
	_, c := p.browserWithHTTP(t)
	key := passkeytest.New(t)
	id := enrollAccount(t, p, c, name, key).Session.Visitor.ID
	if err := p.adminClient(t).GrantOverseer(t.Context(), id); err != nil {
		t.Fatalf("GrantOverseer: %v", err)
	}
	return adminFixture{p: p, admin: c, adminID: id, key: key}
}

// reauthenticate verifies key again in c's session.
func reauthenticate(t *testing.T, p publicServer, c *http.Client, key *passkeytest.Authenticator) {
	t.Helper()
	ceremony := beginAccount(t, p, c, "/api/accounts/reauthentication/begin", map[string]any{})
	var assertion protocol.CredentialAssertion
	if err := json.Unmarshal(ceremony.Options, &assertion); err != nil {
		t.Fatal(err)
	}
	accountRequest(t, p, c, "POST", "/api/accounts/reauthentication/finish", map[string]any{"ceremonyId": ceremony.ID, "credential": json.RawMessage(key.Assertion(t, &assertion, testOrigin))}, testOrigin, 200)
}

func sessionAdmin(t *testing.T, p publicServer, c *http.Client) bool {
	t.Helper()
	res := adminCall(t, p, c, "GET", "/api/accounts/session", nil)
	res.want(t, "GET /api/accounts/session", 200, "")
	var session api.AccountSession
	res.decode(t, &session)
	if !strings.Contains(string(res.body), `"admin":`) {
		t.Fatalf("session %s does not say whether it is an admin", res.body)
	}
	return session.Admin
}

func TestAdminAPIRefusesEveryCallerWhoIsNotAnEnabledAdmin(t *testing.T) {
	p := startPublic(t, 100)
	a := newAdmin(t, p, "Admin")
	room := p.createRoom(t, "Lounge")
	invite, err := p.identity.CreateInvitation(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	_, member := p.browserWithHTTP(t)
	memberID := enrollAccount(t, p, member, "Member", passkeytest.New(t)).Session.Visitor.ID
	_, stale := p.browserWithHTTP(t)
	staleKey := passkeytest.New(t)
	enrollAccount(t, p, stale, "Stale", staleKey)
	g, guest := p.browserWithHTTP(t)
	p.enter(t, g, "Guest")
	_, none := p.browserWithHTTP(t)
	_, disabled := p.browserWithHTTP(t)
	disabledAdmin := enrollAccount(t, p, disabled, "Former", passkeytest.New(t)).Session.Visitor.ID
	if err := p.adminClient(t).GrantAdmin(t.Context(), disabledAdmin); err != nil {
		t.Fatal(err)
	}
	if _, err := p.identity.DisableAccount(t.Context(), disabledAdmin); err != nil {
		t.Fatal(err)
	}
	link, err := p.identity.Link(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	for _, route := range adminRoutes(room.ID, invite.ID, memberID) {
		what := route.method + " " + route.path
		adminCall(t, p, none, route.method, route.path, route.body).want(t, what+" without a session", 401, "visitor_required")
		adminCall(t, p, disabled, route.method, route.path, route.body).want(t, what+" from a disabled admin", 401, "visitor_required")
		adminCall(t, p, guest, route.method, route.path, route.body).want(t, what+" from a guest", 403, "admin_required")
		adminCall(t, p, member, route.method, route.path, route.body).want(t, what+" from an account that is not an admin", 403, "admin_required")
	}
	// The admin check comes before the proof check: an account that is not
	// an admin is never asked to verify a passkey.
	p.clock.Advance(6 * time.Minute)
	for _, route := range adminRoutes(room.ID, invite.ID, memberID) {
		adminCall(t, p, stale, route.method, route.path, route.body).want(t, route.method+" "+route.path+" from a non-admin without proof", 403, "admin_required")
	}

	reauthenticate(t, p, a.admin, a.key)
	rooms, err := p.rooms.List(t.Context())
	if err != nil || len(rooms) != 1 || rooms[0].Name != "Lounge" {
		t.Errorf("rooms after refusals = %v, %v; want only Lounge", rooms, err)
	}
	if now, err := p.identity.Link(t.Context()); err != nil || now != link {
		t.Errorf("access link changed after refusals")
	}
	if got := listedInvitations(t, p, a.admin, invite.ID); len(got) != 1 || got[0].Revoked {
		t.Errorf("invitation after refusals = %+v, want it pending", got)
	}
	if info, err := p.identity.AccountInfo(t.Context(), memberID); err != nil || info.Disabled || info.PrivateRooms {
		t.Errorf("member after refusals = %+v, %v; want enabled and not allowed private rooms", info, err)
	}
}

func TestAdminAPIRequiresARecentPasskeyProofForEveryRequest(t *testing.T) {
	p := startPublic(t, 100)
	a := newAdmin(t, p, "Admin")
	room := p.createRoom(t, "Lounge")
	invite, err := p.identity.CreateInvitation(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	_, member := p.browserWithHTTP(t)
	memberID := enrollAccount(t, p, member, "Member", passkeytest.New(t)).Session.Visitor.ID

	adminCall(t, p, a.admin, "GET", "/api/admin/link", nil).want(t, "GET link with the enrollment proof", 200, "")
	p.clock.Advance(identity.RecentProofTTL + time.Minute)
	for _, route := range adminRoutes(room.ID, invite.ID, memberID) {
		adminCall(t, p, a.admin, route.method, route.path, route.body).want(t, route.method+" "+route.path+" without a recent proof", 403, "recent_proof_required")
	}
	reauthenticate(t, p, a.admin, a.key)
	for _, route := range adminRoutes(room.ID, invite.ID, memberID) {
		adminCall(t, p, a.admin, route.method, route.path, route.body).want(t, route.method+" "+route.path+" after verifying", route.success, "")
	}
}

// queueBehindTheGate sends the admin request while the lifecycle gate is
// held, lets it pass the first admin check and wait on the gate, then runs
// change and releases the gate. It returns the request's response.
func queueBehindTheGate(t *testing.T, p publicServer, c *http.Client, method, path string, change func()) adminResponse {
	t.Helper()
	p.lifecycle.Lock()
	done := make(chan adminResponse, 1)
	go func() { done <- adminCall(t, p, c, method, path, nil) }()
	// Nothing reports that the request is waiting on the gate. Were it slower
	// than this, the first check would refuse it and the test would still pass.
	time.Sleep(200 * time.Millisecond)
	change()
	p.lifecycle.Unlock()
	return <-done
}

func TestAdminChangesQueuedOnTheGateStopWhenTheCallerLosesItsPowers(t *testing.T) {
	p := startPublic(t, 100)
	a := newAdmin(t, p, "Admin")
	_, member := p.browserWithHTTP(t)
	memberID := enrollAccount(t, p, member, "Member", passkeytest.New(t)).Session.Visitor.ID
	link, err := p.identity.Link(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	queueBehindTheGate(t, p, a.admin, "POST", "/api/admin/link/rotate", func() {
		if err := p.adminClient(t).RevokeAdmin(t.Context(), a.adminID); err != nil {
			t.Fatal(err)
		}
	}).want(t, "rotate queued behind a revoke", 403, "admin_required")
	if now, err := p.identity.Link(t.Context()); err != nil || now != link {
		t.Fatalf("link after a refused rotate changed: %v", err)
	}
	queueBehindTheGate(t, p, a.admin, "POST", "/api/admin/accounts/"+memberID+"/disable", func() {
		if err := p.adminClient(t).RevokeAdmin(t.Context(), a.adminID); err != nil {
			t.Fatal(err)
		}
	}).want(t, "disable queued behind a revoke", 403, "admin_required")

	if err := p.adminClient(t).GrantAdmin(t.Context(), a.adminID); err != nil {
		t.Fatal(err)
	}
	// The gate is still held while the operator's disable is enforced, as
	// `falky account disable` holds it.
	queueBehindTheGate(t, p, a.admin, "POST", "/api/admin/accounts/"+memberID+"/disable", func() {
		effects, err := p.identity.DisableAccount(t.Context(), a.adminID)
		if err != nil {
			t.Fatal(err)
		}
		if err := p.lifecycle.Apply(t.Context(), effects); err != nil {
			t.Fatal(err)
		}
	}).want(t, "disable queued behind the caller's own disable", 401, "visitor_required")
	if info, err := p.identity.AccountInfo(t.Context(), memberID); err != nil || info.Disabled {
		t.Fatalf("member after refused disables = %+v, %v; want enabled", info, err)
	}
	if now, err := p.identity.Link(t.Context()); err != nil || now != link {
		t.Fatalf("link changed: %v", err)
	}
	if strings.Contains(p.logs.String(), `"msg":"admin disabled account"`) || strings.Contains(p.logs.String(), `"msg":"admin rotated access link"`) {
		t.Fatalf("a refused change was logged: %s", p.logs.String())
	}
}

func nextRoomChange(t *testing.T, ws *websocket.Conn) api.RoomChange {
	t.Helper()
	e := nextEvent(t, ws)
	if e.Type != api.EventTypeRoomChanged {
		t.Fatalf("live event = %v, want room.changed", e.Type)
	}
	got, err := e.Payload.AsRoomChange()
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestAdminAPIManagesRoomsLikeTheOperatorCommands(t *testing.T) {
	p := startPublic(t, 100)
	a := newAdmin(t, p, "Admin")
	g, guest := p.browserWithHTTP(t)
	p.enter(t, g, "Guest")
	ws := p.connectLive(t, guest)

	created := adminCall(t, p, a.admin, "POST", "/api/admin/rooms", map[string]any{"name": " Lounge "})
	created.want(t, "create room", 201, "")
	var room api.AdminRoom
	created.decode(t, &room)
	if room.Name != "Lounge" || room.Id == "" {
		t.Fatalf("created room = %+v, want Lounge with an ID", room)
	}
	if got := nextRoomChange(t, ws); got.Id != room.Id || got.Name != "Lounge" {
		t.Fatalf("live room change after create = %+v, want the new room", got)
	}
	adminCall(t, p, a.admin, "POST", "/api/admin/rooms", map[string]any{"name": "lounge"}).want(t, "create a taken name", 409, "name_taken")
	adminCall(t, p, a.admin, "POST", "/api/admin/rooms", map[string]any{"name": "  "}).want(t, "create an empty name", 400, "invalid_name")
	adminCall(t, p, a.admin, "POST", "/api/admin/rooms", map[string]any{"name": strings.Repeat("x", 33)}).want(t, "create a long name", 400, "invalid_name")

	games := p.createRoom(t, "Games")
	nextEvent(t, ws)
	renamed := adminCall(t, p, a.admin, "PATCH", "/api/admin/rooms/"+room.Id, map[string]any{"name": "Den"})
	renamed.want(t, "rename room", 200, "")
	renamed.decode(t, &room)
	if room.Name != "Den" {
		t.Fatalf("renamed room = %+v, want Den", room)
	}
	if got := nextRoomChange(t, ws); got.Id != room.Id || got.Name != "Den" {
		t.Fatalf("live room change after rename = %+v, want the new name", got)
	}
	adminCall(t, p, a.admin, "PATCH", "/api/admin/rooms/"+room.Id, map[string]any{"name": "DEN"}).want(t, "rename to own name in another case", 200, "")
	adminCall(t, p, a.admin, "PATCH", "/api/admin/rooms/"+room.Id, map[string]any{"name": "games"}).want(t, "rename to a taken name", 409, "name_taken")
	adminCall(t, p, a.admin, "PATCH", "/api/admin/rooms/"+games.ID, map[string]any{"name": ""}).want(t, "rename to an empty name", 400, "invalid_name")
	adminCall(t, p, a.admin, "PATCH", "/api/admin/rooms/01JBX6Z8Q3M5W2K7R9T4V1C0DE", map[string]any{"name": "Nowhere"}).want(t, "rename an unknown room", 404, "room_not_found")

	club := createPrivate(t, p.account(t, "Alice", true), "Book club")
	adminCall(t, p, a.admin, "PATCH", "/api/admin/rooms/"+club.Room.Id, map[string]any{"name": "Den 2"}).want(t, "rename a private room", 404, "room_not_found")
	adminCall(t, p, a.admin, "POST", "/api/admin/rooms", map[string]any{"name": "Book club"}).want(t, "create an ordinary room named as a private one", 201, "")

	logs := p.logs.String()
	for _, want := range []string{`"msg":"admin created room"`, `"msg":"admin renamed room"`, `"room":"` + room.Id + `"`, `"by":"` + a.adminID + `"`} {
		if !strings.Contains(logs, want) {
			t.Errorf("logs lack %s:\n%s", want, logs)
		}
	}
}

func TestAdminAPIRotatesTheAccessLinkLikeTheOperatorCommand(t *testing.T) {
	p := startPublic(t, 100)
	a := newAdmin(t, p, "Admin")
	room := p.createRoom(t, "Voice")
	secret := secretOf(t, createPrivate(t, p.account(t, "Alice", true), "Book club").Link)
	rita, _ := p.roomGuest(t, secret, "Rita")
	fred := p.guest(t, "Fred")
	openRoomLink(t, fred, secret)
	fredLive := p.connectLive(t, fred.http)
	b, guest := p.browserWithHTTP(t)
	guestVisitor := p.enter(t, b, "Guest")
	guestLive, adminLive := p.connectLive(t, guest), p.connectLive(t, a.admin)
	guestVoice := p.inVoice(t, b, guestVisitor, room.ID)
	for _, ws := range []*websocket.Conn{guestLive, adminLive} {
		nextOccupancy(t, func() api.Event { return nextEvent(t, ws) })
	}
	before := adminCall(t, p, a.admin, "GET", "/api/admin/link", nil)
	before.want(t, "read link", 200, "")
	var oldLink api.AdminAccessLink
	before.decode(t, &oldLink)
	if oldLink.Link != testOrigin+"/#k="+p.secret {
		t.Fatalf("link = %q, want the current access link", oldLink.Link)
	}

	rotated := adminCall(t, p, a.admin, "POST", "/api/admin/link/rotate", nil)
	rotated.want(t, "rotate link", 200, "")
	var newLink api.AdminAccessLink
	rotated.decode(t, &newLink)
	if newLink.Link == oldLink.Link || !strings.HasPrefix(newLink.Link, testOrigin+"/#k=") {
		t.Fatalf("rotated link = %q, want a new access link", newLink.Link)
	}
	readClosed(t, guestLive, realtime.StatusRevoked)
	if got := p.livekit.Removed(); !slices.Equal(got, []voice.Participant{guestVoice}) {
		t.Errorf("removed from voice %+v, want the guest", got)
	}
	gone, err := b.GetMeWithResponse(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, "guest after rotation", gone.StatusCode(), gone.Body, 401, "visitor_required")
	if got := me(t, rita.api); got.Id != rita.id || !got.RoomGuest {
		t.Errorf("room guest after rotation = %+v, want it kept as a room guest", got)
	}
	readClosed(t, fredLive, websocket.StatusGoingAway)
	if got := me(t, fred.api); got.Id != fred.id || !got.RoomGuest {
		t.Errorf("guest with room access after rotation = %+v, want the same identity as a room guest", got)
	}
	accountRequest(t, p, a.admin, "GET", "/api/me", nil, "", 200)
	p.createRoom(t, "Still live")
	for e := nextEvent(t, adminLive); e.Type != api.EventTypeRoomChanged; e = nextEvent(t, adminLive) {
	}
	var current api.AdminAccessLink
	adminCall(t, p, a.admin, "GET", "/api/admin/link", nil).decode(t, &current)
	if current.Link != newLink.Link {
		t.Errorf("link after rotation = %q, want %q", current.Link, newLink.Link)
	}
	p.secret = strings.TrimPrefix(newLink.Link, testOrigin+"/#k=")
	p.enter(t, p.browser(t), "Newcomer")

	logs := p.logs.String()
	if !strings.Contains(logs, `"msg":"admin rotated access link"`) || !strings.Contains(logs, `"by":"`+a.adminID+`"`) {
		t.Errorf("logs lack the rotation by the admin:\n%s", logs)
	}
	for _, secret := range []string{strings.TrimPrefix(oldLink.Link, testOrigin+"/#k="), p.secret} {
		if strings.Contains(logs, secret) {
			t.Errorf("logs contain an access link secret")
		}
	}
}

// listedInvitations lists the invitations through c and keeps those with the
// given IDs, in the listed order; enrolling test accounts redeems others.
func listedInvitations(t *testing.T, p publicServer, c *http.Client, ids ...string) []api.AdminInvitation {
	t.Helper()
	res := adminCall(t, p, c, "GET", "/api/admin/invitations", nil)
	res.want(t, "list invitations", 200, "")
	var list api.AdminInvitationList
	res.decode(t, &list)
	var kept []api.AdminInvitation
	for _, i := range list.Invitations {
		if slices.Contains(ids, i.Id) {
			kept = append(kept, i)
		}
	}
	return kept
}

func TestAdminAPIManagesInvitationsWithoutListingBearerLinks(t *testing.T) {
	p := startPublic(t, 100)
	a := newAdmin(t, p, "Admin")

	created := adminCall(t, p, a.admin, "POST", "/api/admin/invitations", nil)
	created.want(t, "create invitation", 201, "")
	var invite api.AdminNewInvitation
	created.decode(t, &invite)
	token, ok := strings.CutPrefix(invite.Link, testOrigin+"/#invite=")
	if !ok || token == "" || invite.Id == "" || !invite.ExpiresAt.After(invite.CreatedAt) {
		t.Fatalf("created invitation = %+v, want a reference, an invite link and a later expiry", invite)
	}
	second := adminCall(t, p, a.admin, "POST", "/api/admin/invitations", nil)
	var other api.AdminNewInvitation
	second.decode(t, &other)

	listed := adminCall(t, p, a.admin, "GET", "/api/admin/invitations", nil)
	listed.want(t, "list invitations", 200, "")
	if strings.Contains(string(listed.body), token) || strings.Contains(string(listed.body), "#invite=") || strings.Contains(strings.ToLower(string(listed.body)), "link") {
		t.Fatalf("invitation list reveals a bearer link: %s", listed.body)
	}
	list := listedInvitations(t, p, a.admin, invite.Id, other.Id)
	if len(list) != 2 || list[0].Id != invite.Id || list[0].Redeemed || list[0].Revoked || !list[0].ExpiresAt.Equal(invite.ExpiresAt) || list[1].Revoked {
		t.Fatalf("invitations = %+v, want both pending, oldest first", list)
	}

	adminCall(t, p, a.admin, "DELETE", "/api/admin/invitations/"+invite.Id, nil).want(t, "revoke invitation", 204, "")
	adminCall(t, p, a.admin, "DELETE", "/api/admin/invitations/"+invite.Id, nil).want(t, "revoke a revoked invitation", 404, "invitation_not_found")
	adminCall(t, p, a.admin, "DELETE", "/api/admin/invitations/unknown", nil).want(t, "revoke an unknown invitation", 404, "invitation_not_found")
	_, newcomer := p.browserWithHTTP(t)
	accountRequest(t, p, newcomer, "POST", "/api/accounts/registration/begin", map[string]any{"invitation": token, "name": "Late"}, testOrigin, 403)
	otherToken := strings.TrimPrefix(other.Link, testOrigin+"/#invite=")
	ceremony := beginAccount(t, p, newcomer, "/api/accounts/registration/begin", map[string]any{"invitation": otherToken, "name": "Welcome"})
	finishEnrollment(t, p, newcomer, ceremony, passkeytest.New(t), "registration")
	adminCall(t, p, a.admin, "DELETE", "/api/admin/invitations/"+other.Id, nil).want(t, "revoke a redeemed invitation", 404, "invitation_not_found")
	list = listedInvitations(t, p, a.admin, invite.Id, other.Id)
	if !list[0].Revoked || !list[1].Redeemed || list[1].Revoked {
		t.Fatalf("invitations = %+v, want the first revoked and the second redeemed", list)
	}
	if by := list[1].Redemption; list[0].Redemption != nil || by == nil || by.AccountName != "Welcome" || by.AccountId == "" || by.Location != nil {
		t.Fatalf("redemptions = %+v and %+v, want only the second, by Welcome, with no location lookup configured", list[0].Redemption, by)
	}

	logs := p.logs.String()
	for _, want := range []string{`"msg":"admin created invitation"`, `"msg":"admin revoked invitation"`, `"invitation":"` + invite.Id + `"`, `"by":"` + a.adminID + `"`} {
		if !strings.Contains(logs, want) {
			t.Errorf("logs lack %s:\n%s", want, logs)
		}
	}
	if strings.Contains(logs, token) || strings.Contains(logs, otherToken) {
		t.Error("logs contain an invitation token")
	}
}

func TestAdminAPIListsAndDisablesAccountsButNeverAnAdmin(t *testing.T) {
	p := startPublic(t, 100)
	a := newAdmin(t, p, "Admin")
	other := newAdmin(t, p, "Other admin")
	watcher := newOverseer(t, p, "Overseer")
	room := p.createRoom(t, "Voice")
	memberAPI, member := p.browserWithHTTP(t)
	memberID := enrollAccount(t, p, member, "Member", passkeytest.New(t)).Session.Visitor.ID
	memberLive := p.connectLive(t, member)
	creds := joinedVoice(t, memberAPI, room.ID)
	memberVoice := p.livekit.AddParticipant(room.ID, creds.GrantId)

	listed := adminCall(t, p, a.admin, "GET", "/api/admin/accounts", nil)
	listed.want(t, "list accounts", 200, "")
	var list api.AdminAccountList
	listed.decode(t, &list)
	want := []api.AdminAccount{
		{Id: a.adminID, Name: "Admin", Admin: true},
		{Id: other.adminID, Name: "Other admin", Admin: true},
		{Id: watcher.adminID, Name: "Overseer", Admin: true, Overseer: true},
		{Id: memberID, Name: "Member"},
	}
	if !slices.Equal(list.Accounts, want) {
		t.Fatalf("accounts = %+v, want %+v", list.Accounts, want)
	}

	for _, id := range []string{a.adminID, other.adminID, watcher.adminID} {
		adminCall(t, p, a.admin, "POST", "/api/admin/accounts/"+id+"/disable", nil).want(t, "disable an admin or overseer", 409, "account_is_admin")
	}
	adminCall(t, p, watcher.admin, "POST", "/api/admin/accounts/"+a.adminID+"/disable", nil).want(t, "an overseer disabling an admin", 409, "account_is_admin")
	adminCall(t, p, watcher.admin, "GET", "/api/admin/accounts", nil).want(t, "the overseer after refusing to disable it", 200, "")
	adminCall(t, p, a.admin, "GET", "/api/admin/accounts", nil).want(t, "the caller after refusing to disable it", 200, "")
	adminCall(t, p, other.admin, "GET", "/api/admin/accounts", nil).want(t, "the other admin after refusing to disable it", 200, "")
	adminCall(t, p, a.admin, "POST", "/api/admin/accounts/01JBX6Z8Q3M5W2K7R9T4V1C0DE/disable", nil).want(t, "disable an unknown account", 404, "account_not_found")

	adminCall(t, p, a.admin, "POST", "/api/admin/accounts/"+memberID+"/disable", nil).want(t, "disable a member", 204, "")
	readClosed(t, memberLive, realtime.StatusRevoked)
	if got := p.livekit.Removed(); !slices.Equal(got, []voice.Participant{memberVoice}) {
		t.Errorf("removed from voice %+v, want the member", got)
	}
	accountRequest(t, p, member, "GET", "/api/me", nil, "", 401)
	adminCall(t, p, a.admin, "GET", "/api/admin/accounts", nil).decode(t, &list)
	if !list.Accounts[3].Disabled || list.Accounts[0].Disabled || list.Accounts[1].Disabled || list.Accounts[2].Disabled {
		t.Fatalf("accounts after disabling = %+v, want only the member disabled", list.Accounts)
	}

	logs := p.logs.String()
	if !strings.Contains(logs, `"msg":"admin disabled account"`) || !strings.Contains(logs, `"account":"`+memberID+`"`) || !strings.Contains(logs, `"by":"`+a.adminID+`"`) {
		t.Errorf("logs lack the disabling by the admin:\n%s", logs)
	}
	adminCall(t, p, a.admin, "POST", "/api/admin/accounts/"+memberID+"/disable", nil).want(t, "disable the member again", 204, "")
	if strings.Count(p.logs.String(), `"msg":"admin disabled account"`) != 1 {
		t.Errorf("logs record a refused or repeated disabling as a change:\n%s", p.logs.String())
	}
}

func TestAdminAPIAllowsAndDisallowsPrivateRoomsLikeTheOperatorCommands(t *testing.T) {
	p := startPublic(t, 100)
	a := newAdmin(t, p, "Admin")
	alice := p.account(t, "Alice", false)
	former := p.account(t, "Former", false)
	if _, err := p.identity.DisableAccount(t.Context(), former.id); err != nil {
		t.Fatal(err)
	}
	marks := func() map[string]api.AdminAccount {
		res := adminCall(t, p, a.admin, "GET", "/api/admin/accounts", nil)
		res.want(t, "list accounts", 200, "")
		if !strings.Contains(string(res.body), `"privateRooms":`) {
			t.Fatalf("account list %s does not carry the private room mark", res.body)
		}
		var list api.AdminAccountList
		res.decode(t, &list)
		byID := map[string]api.AdminAccount{}
		for _, account := range list.Accounts {
			byID[account.Id] = account
		}
		return byID
	}
	mark := "/api/admin/accounts/" + alice.id + "/private-rooms"

	if marks()[alice.id].PrivateRooms || me(t, alice.api).MayCreatePrivateRooms {
		t.Fatal("a new account is marked, want unmarked")
	}
	for range 2 {
		adminCall(t, p, a.admin, "PUT", mark, nil).want(t, "allow private rooms", 204, "")
	}
	if !marks()[alice.id].PrivateRooms || !me(t, alice.api).MayCreatePrivateRooms {
		t.Fatal("the mark is not listed or reported after allowing")
	}
	if info, err := p.identity.AccountInfo(t.Context(), alice.id); err != nil || !info.PrivateRooms {
		t.Fatalf("account after allowing = %+v, %v; want the operator's mark", info, err)
	}
	created := createPrivate(t, alice, "Book club")

	for range 2 {
		adminCall(t, p, a.admin, "DELETE", mark, nil).want(t, "disallow private rooms", 204, "")
	}
	if marks()[alice.id].PrivateRooms || me(t, alice.api).MayCreatePrivateRooms {
		t.Fatal("the mark is listed or reported after disallowing")
	}
	res, err := alice.api.CreatePrivateRoomWithResponse(t.Context(), api.CreatePrivateRoomRequest{Name: "Reading club"})
	if err != nil {
		t.Fatalf("CreatePrivateRoom: %v", err)
	}
	wantError(t, "CreatePrivateRoom after disallowing", res.StatusCode(), res.Body, http.StatusForbidden, "private_rooms_not_allowed")
	if _, ok := listed(t, alice)[created.Room.Id]; !ok {
		t.Error("a disallowed room creator's private room is gone, want it to carry on")
	}

	for _, method := range []string{"PUT", "DELETE"} {
		adminCall(t, p, a.admin, method, "/api/admin/accounts/01JBX6Z8Q3M5W2K7R9T4V1C0DE/private-rooms", nil).want(t, method+" private rooms of an unknown account", 404, "account_not_found")
	}
	// The operator's socket route marks a disabled account too; the mark has
	// no effect while the account is disabled, which is permanent.
	adminCall(t, p, a.admin, "PUT", "/api/admin/accounts/"+former.id+"/private-rooms", nil).want(t, "allow private rooms for a disabled account", 204, "")
	if got := marks()[former.id]; !got.Disabled || !got.PrivateRooms {
		t.Fatalf("disabled account after allowing = %+v, want disabled and marked", got)
	}

	logs := p.logs.String()
	// Allowing or disallowing again changes nothing and is not logged.
	for msg, count := range map[string]int{`"msg":"admin allowed private rooms"`: 2, `"msg":"admin disallowed private rooms"`: 1} {
		if got := strings.Count(logs, msg); got != count {
			t.Errorf("logs have %d of %s, want %d:\n%s", got, msg, count, logs)
		}
	}
	for _, want := range []string{`"account":"` + alice.id + `"`, `"account":"` + former.id + `"`, `"by":"` + a.adminID + `"`} {
		if !strings.Contains(logs, want) {
			t.Errorf("logs lack %s:\n%s", want, logs)
		}
	}
}

// The admin API is exactly the operations adminRoutes and overseerRoutes
// call, so the guard tests reach every one. Issuing
// recovery, granting or revoking admin or overseer, re-enabling accounts,
// snapshots and cutting a restore period short stay with the operator.
func TestTheAdminAPIIsExactlyTheOperationsTheGuardTestsCall(t *testing.T) {
	_, ops := contractOperations(t)
	var contract, called []string
	for _, o := range ops {
		if strings.HasPrefix(o.path, "/api/admin/") {
			contract = append(contract, o.method+" "+o.path)
		}
		if strings.Contains(o.path, "/accounts/") && (strings.HasSuffix(o.path, "/admin") || strings.HasSuffix(o.path, "/overseer")) {
			t.Errorf("%s %s grants or revokes a tier over HTTP; only the operator may", o.method, o.path)
		}
	}
	routes := append(adminRoutes("{id}", "{invitationId}", "{accountId}"), overseerRoutes("{id}", "{visitorId}")...)
	for _, route := range routes {
		called = append(called, route.method+" "+route.path)
	}
	slices.Sort(contract)
	slices.Sort(called)
	if !slices.Equal(contract, called) {
		t.Fatalf("admin operations in the contract = %q, the guard tests call %q", contract, called)
	}
}

func TestAdminFlagIsReadOnEveryRequestAndOnlyShownToItsOwnSession(t *testing.T) {
	p := startPublic(t, 100)
	_, c := p.browserWithHTTP(t)
	key := passkeytest.New(t)
	id := enrollAccount(t, p, c, "Alice", key).Session.Visitor.ID
	g, guest := p.browserWithHTTP(t)
	p.enter(t, g, "Guest")
	if sessionAdmin(t, p, guest) || sessionAdmin(t, p, c) {
		t.Fatal("a guest or a new account reports admin")
	}
	operator := p.adminClient(t)
	if err := operator.GrantAdmin(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if !sessionAdmin(t, p, c) {
		t.Fatal("session does not report admin after the grant")
	}
	adminCall(t, p, c, "GET", "/api/admin/accounts", nil).want(t, "admin request after the grant", 200, "")
	for _, path := range []string{"/api/me", "/api/rooms"} {
		raw, _ := accountRequest(t, p, guest, "GET", path, nil, "", 200)
		if strings.Contains(string(raw), "admin") {
			t.Errorf("%s reveals admin status to a guest: %s", path, raw)
		}
	}

	if err := operator.RevokeAdmin(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	adminCall(t, p, c, "GET", "/api/admin/accounts", nil).want(t, "admin request after the revoke", 403, "admin_required")
	if sessionAdmin(t, p, c) {
		t.Fatal("session reports admin after the revoke")
	}
	accountRequest(t, p, c, "GET", "/api/me", nil, "", 200)

	if err := operator.GrantAdmin(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	grant, err := p.identity.IssueRecovery(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	_, recovered := p.browserWithHTTP(t)
	ceremony := beginAccount(t, p, recovered, "/api/accounts/recovery/begin", map[string]any{"accountId": id, "proof": grant.Token})
	finishEnrollment(t, p, recovered, ceremony, passkeytest.New(t), "recovery")
	if !sessionAdmin(t, p, recovered) {
		t.Fatal("an admin that recovered its passkeys lost the flag")
	}
	adminCall(t, p, recovered, "GET", "/api/admin/accounts", nil).want(t, "admin request after recovery", 200, "")
}

// An account holding only the overseer grant passes every admin check, as
// an admin does, under the same proof rule.
func TestAnOverseerPassesEveryAdminCheck(t *testing.T) {
	p := startPublic(t, 100)
	o := newOverseer(t, p, "Overseer")
	room := p.createRoom(t, "Lounge")
	invite, err := p.identity.CreateInvitation(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	_, member := p.browserWithHTTP(t)
	memberID := enrollAccount(t, p, member, "Member", passkeytest.New(t)).Session.Visitor.ID

	p.clock.Advance(identity.RecentProofTTL + time.Minute)
	for _, route := range adminRoutes(room.ID, invite.ID, memberID) {
		adminCall(t, p, o.admin, route.method, route.path, route.body).want(t, route.method+" "+route.path+" from an overseer without a recent proof", 403, "recent_proof_required")
	}
	reauthenticate(t, p, o.admin, o.key)
	for _, route := range adminRoutes(room.ID, invite.ID, memberID) {
		adminCall(t, p, o.admin, route.method, route.path, route.body).want(t, route.method+" "+route.path+" from an overseer", route.success, "")
	}
	if logs := p.logs.String(); !strings.Contains(logs, `"msg":"admin created room"`) || !strings.Contains(logs, `"by":"`+o.adminID+`"`) {
		t.Errorf("logs lack the overseer's changes:\n%s", logs)
	}
}

// sessionTiers reads c's own session and reports whether it is an admin and
// whether it is an overseer.
func sessionTiers(t *testing.T, p publicServer, c *http.Client) (admin, overseer bool) {
	t.Helper()
	res := adminCall(t, p, c, "GET", "/api/accounts/session", nil)
	res.want(t, "GET /api/accounts/session", 200, "")
	var session api.AccountSession
	res.decode(t, &session)
	return session.Admin, session.Overseer
}

func TestOverseerGrantIsReadOnEveryRequestAndOnlyShownToItsOwnSession(t *testing.T) {
	p := startPublic(t, 100)
	_, c := p.browserWithHTTP(t)
	id := enrollAccount(t, p, c, "Alice", passkeytest.New(t)).Session.Visitor.ID
	a := newAdmin(t, p, "Admin")
	g, guest := p.browserWithHTTP(t)
	p.enter(t, g, "Guest")
	listedAsOverseer := func() bool {
		t.Helper()
		var list api.AdminAccountList
		adminCall(t, p, a.admin, "GET", "/api/admin/accounts", nil).decode(t, &list)
		for _, account := range list.Accounts {
			if account.Id == id {
				return account.Overseer
			}
		}
		t.Fatalf("account %s is not listed", id)
		return false
	}
	const overseerPath = "/api/admin/private-rooms"
	if admin, overseer := sessionTiers(t, p, guest); admin || overseer {
		t.Fatal("a guest reports a tier")
	}
	if admin, overseer := sessionTiers(t, p, c); admin || overseer || listedAsOverseer() {
		t.Fatal("a new account reports or is listed with a tier")
	}

	operator := p.adminClient(t)
	if err := operator.GrantOverseer(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if admin, overseer := sessionTiers(t, p, c); !admin || !overseer {
		t.Fatalf("session after the overseer grant reports admin %v, overseer %v; want both", admin, overseer)
	}
	if !listedAsOverseer() {
		t.Fatal("the account list does not mark the overseer")
	}
	adminCall(t, p, c, "GET", overseerPath, nil).want(t, "overseer request after the grant", 200, "")
	adminCall(t, p, c, "GET", "/api/admin/accounts", nil).want(t, "admin request from an overseer", 200, "")
	for _, path := range []string{"/api/me", "/api/rooms"} {
		raw, _ := accountRequest(t, p, guest, "GET", path, nil, "", 200)
		if strings.Contains(string(raw), "overseer") {
			t.Errorf("%s reveals overseer status to a guest: %s", path, raw)
		}
	}

	if err := operator.RevokeOverseer(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	adminCall(t, p, c, "GET", overseerPath, nil).want(t, "overseer request after the revoke", 403, "admin_required")
	if admin, overseer := sessionTiers(t, p, c); admin || overseer || listedAsOverseer() {
		t.Fatal("session reports or the list marks a tier after the revoke")
	}
	accountRequest(t, p, c, "GET", "/api/me", nil, "", 200)

	if err := operator.GrantAdmin(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if admin, overseer := sessionTiers(t, p, c); !admin || overseer {
		t.Fatalf("session of an admin reports admin %v, overseer %v; want only admin", admin, overseer)
	}
	adminCall(t, p, c, "GET", overseerPath, nil).want(t, "overseer request from an admin", 403, "overseer_required")
}

func TestAdminAPIRequiresThisOriginForChangesAndIsNeverCached(t *testing.T) {
	p := startPublic(t, 100)
	a := newAdmin(t, p, "Admin")
	req, err := http.NewRequestWithContext(t.Context(), "POST", p.srv.URL+"/api/admin/link/rotate", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", "https://elsewhere.example")
	res, err := a.admin.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	wantError(t, "rotate from another origin", res.StatusCode, raw, 403, "origin_forbidden")
	got := adminCall(t, p, a.admin, "GET", "/api/admin/link", nil)
	got.want(t, "read link", 200, "")
	if got.header.Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got.header.Get("Cache-Control"))
	}
	if strings.Contains(p.logs.String(), p.secret) {
		t.Error("logs contain the access link secret")
	}
}

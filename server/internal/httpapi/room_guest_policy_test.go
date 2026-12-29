package httpapi

import (
	"bytes"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/kisshot/falky/server/internal/api"
	"github.com/kisshot/falky/server/internal/identity/passkeytest"
)

// roomGuestPolicy is what a room guest gets from an operation of the
// contract.
type roomGuestPolicy int

const (
	// needsNoSession operations need no visitor and treat a room guest's
	// cookie as they treat a guest's.
	needsNoSession roomGuestPolicy = iota + 1
	// upgradesAsGuest operations make the caller's identity an account with
	// an invitation, a room guest's as a guest's.
	upgradesAsGuest
	// ownOnly operations act on the caller's own identity or session.
	ownOnly
	// confined operations answer only with what the caller's room access and
	// server access let it see.
	confined
	// roomScoped operations answer a room the caller may not see as a room
	// that does not exist.
	roomScoped
	// attachmentScoped operations answer an attachment of a room the caller
	// may not see as an unknown attachment.
	attachmentScoped
	// refusedAsGuest operations need an account, or an account the operator
	// marked; a room guest is refused as a guest is.
	refusedAsGuest
	// sameForAnyone operations answer a room guest as they answer anyone with
	// a session: what they reveal is the same server-wide, or needs identity
	// IDs the caller already holds, which cannot be guessed.
	sameForAnyone
	// internalOnly operations are served on the internal listener only.
	internalOnly
)

// roomGuestPolicies declare, for every operation of the contract, what a room
// guest gets from it. An operation added to the contract fails
// TestEveryOperationDeclaresWhatARoomGuestGets until it is declared here.
var roomGuestPolicies = map[string]roomGuestPolicy{
	"beginSignInRequest":   needsNoSession,
	"beginQRSignIn":        needsNoSession,
	"cancelQRSignIn":       needsNoSession,
	"getSignInRequest":     needsNoSession,
	"openSignInEvents":     needsNoSession,
	"resendSignInRequest":  needsNoSession,
	"finishSignInRequest":  needsNoSession,
	"beginAuthentication":  needsNoSession,
	"finishAuthentication": needsNoSession,
	"beginRecovery":        needsNoSession,
	"finishRecovery":       needsNoSession,
	"enter":                needsNoSession,
	"previewRoomLink":      needsNoSession,
	"enterByRoomLink":      needsNoSession,

	"beginRegistration":  upgradesAsGuest,
	"finishRegistration": upgradesAsGuest,

	"getMe":                  ownOnly,
	"renameMe":               ownOnly,
	"setMyColour":            ownOnly,
	"getAccountSession":      ownOnly,
	"getMyPreferences":       ownOnly,
	"setMyPreferences":       ownOnly,
	"listMyVoiceConnections": ownOnly,
	"endMyVoiceConnection":   ownOnly,
	"logout":                 ownOnly,
	"openRoomLink":           ownOnly,
	"openAccessLink":         ownOnly,

	"listRooms": confined,
	"openLive":  confined,

	"listMessages":     roomScoped,
	"postMessage":      roomScoped,
	"editMessage":      roomScoped,
	"deleteMessage":    roomScoped,
	"addReaction":      roomScoped,
	"removeReaction":   roomScoped,
	"joinVoice":        roomScoped,
	"knock":            roomScoped,
	"getRoomLink":      roomScoped,
	"replaceRoomLink":  roomScoped,
	"uploadAttachment": roomScoped,
	"wipeRoom":         roomScoped,
	"listRoomAccess":   roomScoped,
	"removeRoomAccess": roomScoped,
	"allowRoomAccess":  roomScoped,

	"getAttachment":        attachmentScoped,
	"getAttachmentContent": attachmentScoped,
	"cancelAttachment":     attachmentScoped,

	"createPrivateRoom":         refusedAsGuest,
	"createSignInLink":          refusedAsGuest,
	"getSignInLink":             refusedAsGuest,
	"revokeSignInLink":          refusedAsGuest,
	"approveSignInLink":         refusedAsGuest,
	"denySignInRequest":         refusedAsGuest,
	"previewQRSignIn":           refusedAsGuest,
	"approveQRSignIn":           refusedAsGuest,
	"denyQRSignIn":              refusedAsGuest,
	"beginReauthentication":     refusedAsGuest,
	"finishReauthentication":    refusedAsGuest,
	"beginAddPasskey":           refusedAsGuest,
	"finishAddPasskey":          refusedAsGuest,
	"regenerateRecoveryCodes":   refusedAsGuest,
	"listPasskeys":              refusedAsGuest,
	"removePasskey":             refusedAsGuest,
	"renamePasskey":             refusedAsGuest,
	"listAccountSessions":       refusedAsGuest,
	"endAccountSession":         refusedAsGuest,
	"endOtherAccountSessions":   refusedAsGuest,
	"listSignInHistory":         refusedAsGuest,
	"adminCreateRoom":           refusedAsGuest,
	"adminRenameRoom":           refusedAsGuest,
	"adminGetAccessLink":        refusedAsGuest,
	"adminRotateAccessLink":     refusedAsGuest,
	"adminCreateInvitation":     refusedAsGuest,
	"adminListInvitations":      refusedAsGuest,
	"adminRevokeInvitation":     refusedAsGuest,
	"adminListAccounts":         refusedAsGuest,
	"adminDisableAccount":       refusedAsGuest,
	"adminAllowPrivateRooms":    refusedAsGuest,
	"adminDisallowPrivateRooms": refusedAsGuest,
	"adminRemoveRoom":           refusedAsGuest,
	"adminListRemovedRooms":     refusedAsGuest,
	"adminRestoreRoom":          refusedAsGuest,

	"overseerListPrivateRooms":        refusedAsGuest,
	"overseerRemovePrivateRoom":       refusedAsGuest,
	"overseerGetRoomLink":             refusedAsGuest,
	"overseerReplaceRoomLink":         refusedAsGuest,
	"overseerTakeRoomAccess":          refusedAsGuest,
	"overseerRemoveRoomAccess":        refusedAsGuest,
	"overseerAllowRoomAccess":         refusedAsGuest,
	"overseerListRemovedPrivateRooms": refusedAsGuest,
	"overseerRestorePrivateRoom":      refusedAsGuest,

	"lookupVisitorColours": sameForAnyone,
	"getAttachmentLimits":  sameForAnyone,

	"getLiveness":           internalOnly,
	"getReadiness":          internalOnly,
	"receiveLiveKitWebhook": internalOnly,
}

// contractOperation is one operation of the contract.
type contractOperation struct {
	method, path string
	op           *openapi3.Operation
}

// contractOperations loads the contract as written, with the operations the
// generated code leaves out, by operation ID.
func contractOperations(t *testing.T) (*openapi3.T, map[string]contractOperation) {
	t.Helper()
	doc, err := openapi3.NewLoader().LoadFromFile(filepath.Join("..", "..", "..", "api", "openapi.yaml"))
	if err != nil {
		t.Fatalf("loading the contract: %v", err)
	}
	ops := make(map[string]contractOperation)
	for path, item := range doc.Paths.Map() {
		for method, op := range item.Operations() {
			ops[op.OperationID] = contractOperation{method: method, path: path, op: op}
		}
	}
	return doc, ops
}

// needsVisitor reports whether op needs the visitor cookie.
func needsVisitor(doc *openapi3.T, op *openapi3.Operation) bool {
	security := doc.Security
	if op.Security != nil {
		security = *op.Security
	}
	return slices.ContainsFunc(security, func(r openapi3.SecurityRequirement) bool {
		_, ok := r["visitorCookie"]
		return ok
	})
}

func TestEveryOperationDeclaresWhatARoomGuestGets(t *testing.T) {
	doc, ops := contractOperations(t)
	for id, o := range ops {
		policy, ok := roomGuestPolicies[id]
		if !ok {
			t.Errorf("%s %s (%s) declares nothing a room guest gets from it; declare it in roomGuestPolicies", o.method, o.path, id)
			continue
		}
		if internal := !strings.HasPrefix(o.path, "/api/"); internal != (policy == internalOnly) {
			t.Errorf("%s is served on the internal listener only: %v; declared %v", id, internal, policy)
		}
		visitor := needsVisitor(doc, o.op)
		switch policy {
		case needsNoSession, upgradesAsGuest, internalOnly:
			if visitor {
				t.Errorf("%s needs the visitor cookie, declared as needing no session", id)
			}
		default:
			if !visitor {
				t.Errorf("%s needs no visitor cookie, declared as acting on a session", id)
			}
		}
	}
	for id := range roomGuestPolicies {
		if _, ok := ops[id]; !ok {
			t.Errorf("roomGuestPolicies declares %s, which the contract lacks", id)
		}
	}

	// Each room- and attachment-scoped operation is probed by the tests that
	// compare its answers with those for what does not exist.
	var probed []string
	for _, call := range roomScopedCalls(t, publicServer{}) {
		probed = append(probed, call.name)
		if roomGuestPolicies[call.name] != roomScoped {
			t.Errorf("roomScopedCalls probes %s, not declared room-scoped", call.name)
		}
	}
	for id := range attachmentScopedCalls {
		if roomGuestPolicies[id] != attachmentScoped {
			t.Errorf("attachmentScopedCalls probes %s, not declared attachment-scoped", id)
		}
	}
	for id, policy := range roomGuestPolicies {
		if _, ok := attachmentScopedCalls[id]; policy == roomScoped && !slices.Contains(probed, id) || policy == attachmentScoped && !ok {
			t.Errorf("%s is declared scoped but no test probes it", id)
		}
	}
}

// contractRequest sends the operation id with placeholder parameters and an
// empty or given JSON body through hc, from its own client address, and
// returns the answer's status and body.
func contractRequest(t *testing.T, p publicServer, hc *http.Client, o contractOperation, body string, address int) (int, []byte) {
	t.Helper()
	path := o.path
	for _, param := range []string{"{id}", "{linkId}", "{requestId}", "{credentialId}", "{messageId}", "{invitationId}", "{accountId}", "{visitorId}", "{sessionId}"} {
		path = strings.ReplaceAll(path, param, "01JBX6Z8Q3M5W2K7R9T4V1C0DE")
	}
	path = strings.ReplaceAll(path, "{reaction}", string(api.MessageReactionHeart))
	if strings.Contains(path, "{") {
		t.Fatalf("%s has a parameter contractRequest does not fill", o.path)
	}
	if body == "" && o.op.RequestBody != nil {
		body = "{}"
	}
	headers := http.Header{"Origin": {testOrigin}, "X-Forwarded-For": {fmt.Sprintf("198.51.100.%d", address)}}
	media := ""
	if body != "" {
		media = "application/json"
	}
	status, _, out := attachmentRequest(t, p, hc, o.method, path, media, bytes.NewBufferString(body), headers)
	return status, out
}

func TestARoomGuestIsRefusedAsAGuestWhereAnAccountIsNeeded(t *testing.T) {
	p := startPublic(t, 100)
	alice := p.account(t, "Alice", true)
	rita, _ := p.roomGuest(t, secretOf(t, createPrivate(t, alice, "Book club").Link), "Rita")
	gus := p.guest(t, "Gus")
	_, ops := contractOperations(t)
	address := 0
	for id, policy := range roomGuestPolicies {
		if policy != refusedAsGuest {
			continue
		}
		body := map[string]string{
			"createPrivateRoom": `{"name":"Mine"}`,
			"previewQRSignIn":   `{"token":"opaque-bearer"}`,
			"approveQRSignIn":   `{"token":"opaque-bearer"}`,
			"denyQRSignIn":      `{"token":"opaque-bearer"}`,
			"approveSignInLink": `{"code":"0000"}`,
		}[id]
		address++
		status, out := contractRequest(t, p, rita.http, ops[id], body, address)
		address++
		wantStatus, wantOut := contractRequest(t, p, gus.http, ops[id], body, address)
		if status != wantStatus || errorCode(out) != errorCode(wantOut) || status < 400 {
			t.Errorf("%s: a room guest gets %d %s, a guest %d %s; want the guest's refusal", id, status, out, wantStatus, wantOut)
		}
	}
}

func TestARoomGuestGetsWhatAnyoneGetsFromServerWideOperations(t *testing.T) {
	p := startPublic(t, 100)
	alice := p.account(t, "Alice", true)
	rita, _ := p.roomGuest(t, secretOf(t, createPrivate(t, alice, "Book club").Link), "Rita")
	gus := p.guest(t, "Gus")
	_, ops := contractOperations(t)
	bodies := map[string]string{"lookupVisitorColours": `{"visitorIds":["` + alice.id + `","` + gus.id + `"]}`}
	address := 0
	for id, policy := range roomGuestPolicies {
		if policy != sameForAnyone {
			continue
		}
		address++
		status, out := contractRequest(t, p, rita.http, ops[id], bodies[id], address)
		address++
		wantStatus, wantOut := contractRequest(t, p, gus.http, ops[id], bodies[id], address)
		if status != http.StatusOK || wantStatus != http.StatusOK || !bytes.Equal(out, wantOut) {
			t.Errorf("%s: a room guest gets %d %s, a guest %d %s; want the same", id, status, out, wantStatus, wantOut)
		}
	}
	for id, policy := range roomGuestPolicies {
		if policy != internalOnly {
			continue
		}
		address++
		status, out := contractRequest(t, p, rita.http, ops[id], "", address)
		wantError(t, id+" on the public listener", status, out, http.StatusNotFound, "not_found")
	}
}

func TestARoomGuestActsOnlyOnItsOwnSession(t *testing.T) {
	p := startPublic(t, 100)
	alice := p.account(t, "Alice", true)
	secret := secretOf(t, createPrivate(t, alice, "Book club").Link)
	rita, _ := p.roomGuest(t, secret, "Rita")
	other, _ := p.roomGuest(t, secret, "Rosa")

	session, err := rita.api.GetAccountSessionWithResponse(t.Context())
	if err != nil || session.JSON200 == nil {
		t.Fatalf("GetAccountSession = %v, %v", session, err)
	}
	if got := *session.JSON200; got.Kind != api.AccountSessionKindGuest || got.Visitor.Id != rita.id || !got.Visitor.RoomGuest {
		t.Errorf("a room guest's session = %+v, want its own guest session marked as a room guest", got)
	}
	_, ops := contractOperations(t)
	if status, out := contractRequest(t, p, rita.http, ops["logout"], "", 1); status != http.StatusOK {
		t.Fatalf("Logout = %d %s, want 200", status, out)
	}
	gone, err := rita.api.GetMeWithResponse(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, "a room guest after logging out", gone.StatusCode(), gone.Body, http.StatusUnauthorized, "visitor_required")
	if got := me(t, other.api); got.Id != other.id || !got.RoomGuest {
		t.Errorf("another room guest after the logout = %+v", got)
	}
}

func TestAnInvitationMakesARoomGuestAnAccountAsItDoesAGuest(t *testing.T) {
	p := startPublic(t, 100)
	lounge := p.createRoom(t, "Lounge")
	alice := p.account(t, "Alice", true)
	bookClub := createPrivate(t, alice, "Book club")
	rita, _ := p.roomGuest(t, secretOf(t, bookClub.Link), "Rita")
	written := posted(t, rita.api, bookClub.Room.Id, "before", "written as a room guest")

	enrolled := enrollAccount(t, p, rita.http, "Rita", passkeytest.New(t))
	if enrolled.Session.Visitor.ID != rita.id {
		t.Fatalf("enrolled as %s, want the room guest's identity %s", enrolled.Session.Visitor.ID, rita.id)
	}
	if got := me(t, rita.api); got.RoomGuest || got.Id != rita.id {
		t.Errorf("after enrolling = %+v, want an account with server access", got)
	}
	if got := listed(t, rita); got[lounge.ID].Id == "" || got[bookClub.Room.Id].Id == "" {
		t.Errorf("after enrolling lists %+v, want the ordinary and the private room", got)
	}
	if got := history(t, rita.api, bookClub.Room.Id, api.ListMessagesParams{}); len(got) != 1 || got[0].Id != written.Id || got[0].AuthorId != rita.id {
		t.Errorf("history = %+v, want the room guest's message under the account", got)
	}
}

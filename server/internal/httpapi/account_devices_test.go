package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/go-webauthn/webauthn/protocol"

	"github.com/kisshot/falky/server/internal/api"
	"github.com/kisshot/falky/server/internal/identity/passkeytest"
	"github.com/kisshot/falky/server/internal/realtime"
)

const testFirefoxLinux = "Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0"

// userAgent sends every request of a test browser with ua.
type userAgent struct {
	base http.RoundTripper
	ua   string
}

func (u userAgent) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("User-Agent", u.ua)
	return u.base.RoundTrip(r)
}

func withOrigin(_ context.Context, r *http.Request) error {
	r.Header.Set("Origin", testOrigin)
	return nil
}

// accountBrowser registers an account in a new browser and returns it with
// the passkey that signs in.
func accountBrowser(t *testing.T, p publicServer, name string) (*api.ClientWithResponses, *http.Client, *passkeytest.Authenticator) {
	t.Helper()
	b, hc := p.browserWithHTTP(t)
	invite, err := p.identity.CreateInvitation(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	begin := beginAccount(t, p, hc, "/api/accounts/registration/begin", map[string]any{"invitation": invite.Token, "name": name})
	var options protocol.CredentialCreation
	if err := json.Unmarshal(begin.Options, &options); err != nil {
		t.Fatal(err)
	}
	key := passkeytest.New(t)
	accountRequest(t, p, hc, "POST", "/api/accounts/registration/finish", map[string]any{"ceremonyId": begin.ID, "credential": json.RawMessage(key.Registration(t, &options, testOrigin)), "label": "Laptop"}, testOrigin, 200)
	return b, hc, key
}

// signInBrowser signs key's account in from a new browser that says it is ua.
func signInBrowser(t *testing.T, p publicServer, key *passkeytest.Authenticator, ua string) (*api.ClientWithResponses, *http.Client) {
	t.Helper()
	_, hc := p.browserWithHTTP(t)
	hc.Transport = userAgent{base: hc.Transport, ua: ua}
	b, err := api.NewClientWithResponses(p.srv.URL, api.WithHTTPClient(hc))
	if err != nil {
		t.Fatal(err)
	}
	login := beginAccount(t, p, hc, "/api/accounts/authentication/begin", map[string]any{})
	var assertion protocol.CredentialAssertion
	if err := json.Unmarshal(login.Options, &assertion); err != nil {
		t.Fatal(err)
	}
	accountRequest(t, p, hc, "POST", "/api/accounts/authentication/finish", map[string]any{"ceremonyId": login.ID, "credential": json.RawMessage(key.Assertion(t, &assertion, testOrigin))}, testOrigin, 200)
	return b, hc
}

func TestAccountSessionsListDevicesAndEndOthersWithLiveEnforcement(t *testing.T) {
	p := startPublic(t, 100)
	alice, _, key := accountBrowser(t, p, "Alice")
	p.clock.Advance(time.Minute)
	laptop, laptopHTTP := signInBrowser(t, p, key, testFirefoxLinux)

	res, err := alice.ListAccountSessionsWithResponse(t.Context())
	if err != nil || res.JSON200 == nil {
		t.Fatalf("list = %v %v", res, err)
	}
	if strings.Contains(string(res.Body), "127.0.0.1") || strings.Contains(strings.ToLower(string(res.Body)), `"ip`) {
		t.Fatalf("sessions reveal an address: %s", res.Body)
	}
	sessions := res.JSON200.Sessions
	if len(sessions) != 2 || sessions[0].Current || !sessions[1].Current || sessions[0].Device != (api.DeviceDescription{Browser: "Firefox", Os: "Linux"}) || sessions[0].LastActiveAt == nil {
		t.Fatalf("sessions = %+v", sessions)
	}
	other := sessions[0].Id

	ws := p.connectLive(t, laptopHTTP)
	ended, err := alice.EndAccountSessionWithResponse(t.Context(), other)
	if err != nil {
		t.Fatal(err)
	}
	if ended.StatusCode() != http.StatusForbidden {
		t.Fatalf("end without Origin = %d %s", ended.StatusCode(), ended.Body)
	}
	ended, err = alice.EndAccountSessionWithResponse(t.Context(), sessions[1].Id, withOrigin)
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, "end current", ended.StatusCode(), ended.Body, http.StatusConflict, "current_session")
	ended, err = alice.EndAccountSessionWithResponse(t.Context(), other, withOrigin)
	if err != nil || ended.StatusCode() != http.StatusOK {
		t.Fatalf("end other = %v %v", ended, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	for {
		if _, _, err := ws.Read(ctx); err != nil {
			if status := websocket.CloseStatus(err); status != realtime.StatusRevoked {
				t.Fatalf("ended browser's live connection closed with %v, want %d", err, realtime.StatusRevoked)
			}
			break
		}
	}
	if me, err := laptop.GetMeWithResponse(t.Context()); err != nil || me.StatusCode() != http.StatusUnauthorized {
		t.Fatalf("ended browser = %v %v", me, err)
	}

	signInBrowser(t, p, key, testFirefoxLinux)
	signInBrowser(t, p, key, "")
	all, err := alice.EndOtherAccountSessionsWithResponse(t.Context(), api.AccountEmpty{}, withOrigin)
	if err != nil || all.JSON200 == nil || all.JSON200.Ended != 2 {
		t.Fatalf("end others = %v %v", all, err)
	}
	if res, err := alice.ListAccountSessionsWithResponse(t.Context()); err != nil || res.JSON200 == nil || len(res.JSON200.Sessions) != 1 {
		t.Fatalf("after ending others = %v %v", res, err)
	}
}

func TestEndingSessionsNeedsRecentProof(t *testing.T) {
	p := startPublic(t, 100)
	alice, _, key := accountBrowser(t, p, "Alice")
	signInBrowser(t, p, key, testFirefoxLinux)
	p.clock.Advance(6 * time.Minute)
	all, err := alice.EndOtherAccountSessionsWithResponse(t.Context(), api.AccountEmpty{}, withOrigin)
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, "end others without proof", all.StatusCode(), all.Body, http.StatusForbidden, "recent_proof_required")
}

func TestPasskeyRenameAndDetailsOverHTTP(t *testing.T) {
	p := startPublic(t, 100)
	alice, _, _ := accountBrowser(t, p, "Alice")
	keys, err := alice.ListPasskeysWithResponse(t.Context())
	if err != nil || keys.JSON200 == nil || len(keys.JSON200.Passkeys) != 1 || keys.JSON200.Passkeys[0].LastUsedAt == nil {
		t.Fatalf("passkeys = %v %v", keys, err)
	}
	id := keys.JSON200.Passkeys[0].Id
	renamed, err := alice.RenamePasskeyWithResponse(t.Context(), id, api.PasskeyRename{Label: "Phone"}, withOrigin)
	if err != nil || renamed.JSON200 == nil || renamed.JSON200.Label != "Phone" || renamed.JSON200.Id != id {
		t.Fatalf("rename = %v %v", renamed, err)
	}
	long, err := alice.RenamePasskeyWithResponse(t.Context(), id, api.PasskeyRename{Label: strings.Repeat("x", 129)}, withOrigin)
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, "long label", long.StatusCode(), long.Body, http.StatusBadRequest, "invalid_name")
	bob, _, _ := accountBrowser(t, p, "Bob")
	foreign, err := bob.RenamePasskeyWithResponse(t.Context(), id, api.PasskeyRename{Label: "Mine"}, withOrigin)
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, "foreign rename", foreign.StatusCode(), foreign.Body, http.StatusForbidden, "invalid_proof")
}

func TestSignInHistoryOverHTTPListsNothingBeforeAnyLinkOrQRSignIn(t *testing.T) {
	p := startPublic(t, 100)
	alice, _, _ := accountBrowser(t, p, "Alice")
	history, err := alice.ListSignInHistoryWithResponse(t.Context())
	if err != nil || history.JSON200 == nil || len(history.JSON200.SignIns) != 0 {
		t.Fatalf("history = %v %v", history, err)
	}
}

func TestPreferencesSyncToEveryConnectionOfTheIdentity(t *testing.T) {
	p := startPublic(t, 100)
	b, hc := p.browserWithHTTP(t)
	p.enter(t, b, "Bob")
	other, otherHTTP := p.browserWithHTTP(t)
	p.enter(t, other, "Alice")
	first := p.connectLive(t, hc)
	second := p.connectLive(t, hc)
	stranger := p.connectLive(t, otherHTTP)

	empty, err := b.GetMyPreferencesWithResponse(t.Context())
	if err != nil || empty.JSON200 == nil || empty.JSON200.Revision != 0 || empty.JSON200.Preferences != nil {
		t.Fatalf("unsaved = %v %v", empty, err)
	}
	values := api.PreferenceValues{
		Theme: api.PreferenceValuesThemeLight, Language: api.PreferenceValuesLanguageEn, OrbLight: api.PreferenceValuesOrbLightFlat,
		AwayMinutes: api.PreferenceValuesAwayMinutesN10, Sounds: true,
		Shortcuts: api.Shortcuts{
			Mute: api.Shortcut{Code: "KeyM", Label: "M"}, Deafen: api.Shortcut{Code: "KeyD", Label: "D"}, Camera: api.Shortcut{Code: "KeyV", Label: "V"},
			PushToTalk: api.Shortcut{Code: "Space", Label: "Space"}, Leave: api.Shortcut{Code: "KeyL", Label: "L"},
		},
	}
	saved, err := b.SetMyPreferencesWithResponse(t.Context(), values)
	if err != nil || saved.JSON200 == nil || saved.JSON200.Revision != 1 || saved.JSON200.Preferences.Theme != api.PreferenceValuesThemeLight {
		t.Fatalf("save = %v %v", saved, err)
	}
	for _, ws := range []*websocket.Conn{first, second} {
		e := nextEvent(t, ws)
		if e.Type != api.EventTypePreferencesChanged {
			t.Fatalf("event = %s", e.Type)
		}
		got, err := e.Payload.AsPreferences()
		if err != nil || got.Revision != 1 || got.Preferences == nil || !got.Preferences.Sounds || got.Preferences.Language != api.PreferenceValuesLanguageEn {
			t.Fatalf("payload = %+v %v", got, err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if _, data, err := stranger.Read(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("another identity received %s, %v", data, err)
	}

	values.Theme = "sepia"
	bad, err := b.SetMyPreferencesWithResponse(t.Context(), values)
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, "unknown theme", bad.StatusCode(), bad.Body, http.StatusBadRequest, "invalid_preferences")
	read, err := b.GetMyPreferencesWithResponse(t.Context())
	if err != nil || read.JSON200 == nil || read.JSON200.Revision != 1 || read.JSON200.Preferences.Theme != api.PreferenceValuesThemeLight {
		t.Fatalf("read = %v %v", read, err)
	}
}

func TestOwnVoiceConnectionsCanBeListedAndEndedFromAnotherDevice(t *testing.T) {
	p := startPublic(t, 100)
	lounge := p.createRoom(t, "Lounge")
	alice, _, key := accountBrowser(t, p, "Alice")
	laptop, _ := signInBrowser(t, p, key, testFirefoxLinux)
	bob := p.browser(t)
	p.enter(t, bob, "Bob")

	away := joinedVoice(t, laptop, lounge.ID)
	bobs := joinedVoice(t, bob, lounge.ID)
	p.livekit.AddParticipant(lounge.ID, away.GrantId)
	p.livekit.AddParticipant(lounge.ID, bobs.GrantId)

	res, err := alice.ListMyVoiceConnectionsWithResponse(t.Context())
	if err != nil || res.JSON200 == nil || len(res.JSON200.Connections) != 1 {
		t.Fatalf("alice's connections = %v %v", res, err)
	}
	c := res.JSON200.Connections[0]
	if c.ConnectionId != away.GrantId || c.RoomId != lounge.ID || c.ThisSession || c.Device != (api.DeviceDescription{Browser: "Firefox", Os: "Linux"}) {
		t.Fatalf("connection = %+v", c)
	}
	if own, err := laptop.ListMyVoiceConnectionsWithResponse(t.Context()); err != nil || own.JSON200 == nil || !own.JSON200.Connections[0].ThisSession {
		t.Fatalf("laptop's view = %v %v", own, err)
	}

	denied, err := alice.EndMyVoiceConnectionWithResponse(t.Context(), away.GrantId)
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, "no Origin", denied.StatusCode(), denied.Body, http.StatusForbidden, "origin_forbidden")
	foreign, err := alice.EndMyVoiceConnectionWithResponse(t.Context(), bobs.GrantId, withOrigin)
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, "someone else's", foreign.StatusCode(), foreign.Body, http.StatusNotFound, "voice_connection_not_found")
	ended, err := alice.EndMyVoiceConnectionWithResponse(t.Context(), away.GrantId, withOrigin)
	if err != nil || ended.StatusCode() != http.StatusNoContent {
		t.Fatalf("end = %v %v", ended, err)
	}
	removed := p.livekit.Removed()
	if len(removed) != 1 || removed[0].Identity != away.GrantId {
		t.Fatalf("removed from LiveKit = %+v", removed)
	}
	if res, err := alice.ListMyVoiceConnectionsWithResponse(t.Context()); err != nil || res.JSON200 == nil || len(res.JSON200.Connections) != 0 {
		t.Fatalf("after ending = %v %v", res, err)
	}
	if res, err := bob.ListMyVoiceConnectionsWithResponse(t.Context()); err != nil || res.JSON200 == nil || len(res.JSON200.Connections) != 1 {
		t.Fatalf("bob's connections = %v %v", res, err)
	}
}

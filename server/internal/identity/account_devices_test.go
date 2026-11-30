package identity_test

import (
	"database/sql"
	"encoding/base64"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/kisshot/falky/server/internal/identity"
	"github.com/kisshot/falky/server/internal/identity/passkeytest"
	"github.com/kisshot/falky/server/internal/platform"
)

const (
	firefoxLinux  = "Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0"
	safariIPhone  = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.5 Mobile/15E148 Safari/604.1"
	chromeWindows = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/138.0.0.0 Safari/537.36"
)

func TestDescribeDeviceNamesBrowserAndSystem(t *testing.T) {
	for _, tc := range []struct {
		ua   string
		want identity.Device
	}{
		{firefoxLinux, identity.Device{Browser: "Firefox", OS: "Linux"}},
		{safariIPhone, identity.Device{Browser: "Safari", OS: "iPhone"}},
		{chromeWindows, identity.Device{Browser: "Chrome", OS: "Windows"}},
		{"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/138.0.0.0 Safari/537.36 Edg/138.0.0.0", identity.Device{Browser: "Edge", OS: "Windows"}},
		{"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.5 Safari/605.1.15", identity.Device{Browser: "Safari", OS: "macOS"}},
		{"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.5 Mobile/15E148 Safari/604.1", identity.Device{Browser: "Safari", OS: "iPad"}},
		{"Mozilla/5.0 (Linux; Android 15; Pixel 9) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/138.0.0.0 Mobile Safari/537.36", identity.Device{Browser: "Chrome", OS: "Android"}},
		{"Mozilla/5.0 (iPhone; CPU iPhone OS 18_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/138.0.0.0 Mobile/15E148 Safari/604.1", identity.Device{Browser: "Chrome", OS: "iPhone"}},
		{"", identity.Device{}},
		{"curl/8.0", identity.Device{}},
	} {
		if got := identity.DescribeDevice(tc.ua); got != tc.want {
			t.Errorf("DescribeDevice(%q) = %+v, want %+v", tc.ua, got, tc.want)
		}
	}
}

// signIn signs the account in again from another browser with user agent ua.
func signIn(t *testing.T, f fixture, key *passkeytest.Authenticator, ua string) identity.Enrollment {
	t.Helper()
	ctx := identity.WithUserAgent(t.Context(), ua)
	c, err := f.ident.BeginAuthentication(ctx, "browser-"+ua)
	if err != nil {
		t.Fatal(err)
	}
	e, err := f.ident.FinishAuthentication(ctx, c.ID, "browser-"+ua, key.Assertion(t, c.Assertion, "https://falky.example"))
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func reauthenticate(t *testing.T, f fixture, key *passkeytest.Authenticator, token string) {
	t.Helper()
	c, err := f.ident.BeginReauthentication(t.Context(), token, "browser")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.ident.FinishReauthentication(t.Context(), token, c.ID, "browser", key.Assertion(t, c.Assertion, "https://falky.example")); err != nil {
		t.Fatal(err)
	}
}

func TestDeviceSessionsListEveryBrowserWithItsDeviceAndActivity(t *testing.T) {
	f := newFixture(t, filepath.Join(t.TempDir(), "falky.db"))
	account, key := enroll(t, f, "Alice")
	f.clock.Advance(time.Minute)
	laptop := signIn(t, f, key, firefoxLinux)
	f.clock.Advance(time.Minute)
	phone := signIn(t, f, key, safariIPhone)
	bob, _ := enroll(t, f, "Bob")

	sessions, err := f.ident.DeviceSessions(t.Context(), laptop.Token)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 3 {
		t.Fatalf("sessions = %+v", sessions)
	}
	if sessions[0].ID != phone.Session.ID || sessions[1].ID != laptop.Session.ID || sessions[2].ID != account.Session.ID {
		t.Fatalf("not newest first: %+v", sessions)
	}
	if sessions[0].Device != (identity.Device{Browser: "Safari", OS: "iPhone"}) || sessions[2].Device != (identity.Device{}) {
		t.Fatalf("devices = %+v / %+v", sessions[0].Device, sessions[2].Device)
	}
	if sessions[0].Current || !sessions[1].Current || sessions[2].Current {
		t.Fatalf("current flags = %v %v %v", sessions[0].Current, sessions[1].Current, sessions[2].Current)
	}
	for _, s := range sessions {
		if s.ID == bob.Session.ID {
			t.Fatal("another account's session was listed")
		}
	}

	signedIn := *sessions[1].LastActiveAt
	f.clock.Advance(time.Minute)
	if err := f.ident.TouchSession(t.Context(), laptop.Session); err != nil {
		t.Fatal(err)
	}
	if got := lastActive(t, f, laptop.Token, laptop.Session.ID); !got.Equal(signedIn) {
		t.Fatalf("activity written within the resolution: %v, signed in %v", got, signedIn)
	}
	f.clock.Advance(identity.ActivityResolution)
	if err := f.ident.TouchSession(t.Context(), laptop.Session); err != nil {
		t.Fatal(err)
	}
	if got := lastActive(t, f, laptop.Token, laptop.Session.ID); !got.Equal(f.clock.Now()) {
		t.Fatalf("activity = %v, want %v", got, f.clock.Now())
	}
}

func lastActive(t *testing.T, f fixture, token, id string) time.Time {
	t.Helper()
	sessions, err := f.ident.DeviceSessions(t.Context(), token)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range sessions {
		if s.ID == id && s.LastActiveAt != nil {
			return *s.LastActiveAt
		}
	}
	t.Fatalf("no activity for %s", id)
	return time.Time{}
}

func TestEndingOtherSessionsNeedsRecentProofAndSparesTheCurrentOne(t *testing.T) {
	f := newFixture(t, filepath.Join(t.TempDir(), "falky.db"))
	account, key := enroll(t, f, "Alice")
	laptop := signIn(t, f, key, firefoxLinux)
	phone := signIn(t, f, key, safariIPhone)
	bob, _ := enroll(t, f, "Bob")
	f.clock.Advance(identity.RecentProofTTL)

	if _, err := f.ident.EndDeviceSession(t.Context(), account.Token, phone.Session.ID); !errors.Is(err, identity.ErrRecentProof) {
		t.Fatalf("end without proof = %v", err)
	}
	if _, err := f.ident.EndOtherDeviceSessions(t.Context(), account.Token); !errors.Is(err, identity.ErrRecentProof) {
		t.Fatalf("end others without proof = %v", err)
	}
	reauthenticate(t, f, key, account.Token)
	if _, err := f.ident.EndDeviceSession(t.Context(), account.Token, account.Session.ID); !errors.Is(err, identity.ErrCurrentSession) {
		t.Fatalf("end current = %v", err)
	}
	if _, err := f.ident.EndDeviceSession(t.Context(), account.Token, bob.Session.ID); !errors.Is(err, identity.ErrInvalidProof) {
		t.Fatalf("end another account's session = %v", err)
	}
	effects, err := f.ident.EndDeviceSession(t.Context(), account.Token, phone.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(effects.RevokedSessions) != 1 || effects.RevokedSessions[0].ID != phone.Session.ID {
		t.Fatalf("effects = %+v", effects)
	}
	if _, err := f.ident.ResolveSession(t.Context(), phone.Token); !errors.Is(err, identity.ErrNoVisitor) {
		t.Fatalf("ended session still resolves: %v", err)
	}
	if _, err := f.ident.ResolveSession(t.Context(), laptop.Token); err != nil {
		t.Fatal("ending one session ended another:", err)
	}

	effects, err = f.ident.EndOtherDeviceSessions(t.Context(), account.Token)
	if err != nil {
		t.Fatal(err)
	}
	if len(effects.RevokedSessions) != 1 || effects.RevokedSessions[0].ID != laptop.Session.ID {
		t.Fatalf("end others effects = %+v", effects)
	}
	if _, err := f.ident.ResolveSession(t.Context(), account.Token); err != nil {
		t.Fatal("signing out everywhere else ended this session:", err)
	}
	if _, err := f.ident.ResolveSession(t.Context(), bob.Token); err != nil {
		t.Fatal("another account was signed out:", err)
	}
	sessions, err := f.ident.DeviceSessions(t.Context(), account.Token)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("remaining = %+v, %v", sessions, err)
	}
}

func TestPasskeysReportProviderAndLastUseAndCanBeRenamed(t *testing.T) {
	f := newFixture(t, filepath.Join(t.TempDir(), "falky.db"))
	i, err := f.ident.CreateInvitation(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	c, err := f.ident.BeginRegistration(t.Context(), identity.RegistrationInput{Invitation: i.Token, Name: "Alice", BrowserContext: "browser-secret"})
	if err != nil {
		t.Fatal(err)
	}
	key := passkeytest.New(t)
	// Google Password Manager.
	key.AAGUID = []byte{0xea, 0x9b, 0x8d, 0x66, 0x4d, 0x01, 0x1d, 0x21, 0x3c, 0xe4, 0xb6, 0xb4, 0x8c, 0xb5, 0x75, 0xd4}
	account, err := f.ident.FinishRegistration(t.Context(), c.ID, "browser-secret", key.Registration(t, c.Creation, "https://falky.example"), "Laptop")
	if err != nil {
		t.Fatal(err)
	}
	registeredAt := f.clock.Now()
	// Passkeys list in enrollment order, so the second one is enrolled later.
	f.clock.Advance(time.Minute)

	add, err := f.ident.BeginAddPasskey(t.Context(), account.Token, "browser")
	if err != nil {
		t.Fatal(err)
	}
	other := passkeytest.New(t)
	added, err := f.ident.FinishAddPasskey(t.Context(), account.Token, add.ID, "browser", other.Registration(t, add.Creation, "https://falky.example"), "Key")
	if err != nil {
		t.Fatal(err)
	}
	if added.LastUsedAt != nil || added.Provider != "" || added.Label != "Key" {
		t.Fatalf("added passkey = %+v", added)
	}
	keys, err := f.ident.Passkeys(t.Context(), account.Token)
	if err != nil || len(keys) != 2 {
		t.Fatalf("passkeys = %+v, %v", keys, err)
	}
	if keys[0].Provider != "Google Password Manager" || keys[0].LastUsedAt == nil || !keys[0].LastUsedAt.Equal(registeredAt) {
		t.Fatalf("registered passkey = %+v", keys[0])
	}

	f.clock.Advance(time.Hour)
	reauthenticate(t, f, other, account.Token)
	keys, err = f.ident.Passkeys(t.Context(), account.Token)
	if err != nil {
		t.Fatal(err)
	}
	if keys[1].LastUsedAt == nil || !keys[1].LastUsedAt.Equal(f.clock.Now()) || !keys[0].LastUsedAt.Equal(registeredAt) {
		t.Fatalf("after verification: %+v / %+v", keys[0], keys[1])
	}
	f.clock.Advance(time.Hour)
	signIn(t, f, key, firefoxLinux)
	keys, err = f.ident.Passkeys(t.Context(), account.Token)
	if err != nil || !keys[0].LastUsedAt.Equal(f.clock.Now()) {
		t.Fatalf("after sign-in: %+v, %v", keys, err)
	}

	renamed, err := f.ident.RenamePasskey(t.Context(), account.Token, keys[1].ID, "Work laptop")
	if err != nil || renamed.Label != "Work laptop" || renamed.ID != keys[1].ID || renamed.LastUsedAt == nil {
		t.Fatalf("rename = %+v, %v", renamed, err)
	}
	if renamed, err := f.ident.RenamePasskey(t.Context(), account.Token, keys[1].ID, ""); err != nil || renamed.Label != "Passkey" {
		t.Fatalf("empty rename = %+v, %v", renamed, err)
	}
	if _, err := f.ident.RenamePasskey(t.Context(), account.Token, keys[1].ID, strings.Repeat("x", 129)); !errors.Is(err, identity.ErrInvalidName) {
		t.Fatalf("long rename = %v", err)
	}
	bob, _ := enroll(t, f, "Bob")
	if _, err := f.ident.RenamePasskey(t.Context(), bob.Token, keys[1].ID, "Mine"); !errors.Is(err, identity.ErrInvalidProof) {
		t.Fatalf("foreign rename = %v", err)
	}
	if _, err := f.ident.RenamePasskey(t.Context(), account.Token, base64.RawURLEncoding.EncodeToString([]byte("unknown")), "X"); !errors.Is(err, identity.ErrInvalidProof) {
		t.Fatalf("unknown rename = %v", err)
	}
}

func TestPasskeyLastUseMigrationTakesEachPasskeysLatestRecordedUse(t *testing.T) {
	legacy := fstest.MapFS{}
	entries, err := fs.ReadDir(identity.Migrations(), ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() >= "0019" {
			continue
		}
		body, err := fs.ReadFile(identity.Migrations(), entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		legacy[entry.Name()] = &fstest.MapFile{Data: body}
	}
	db, err := platform.OpenDB(t.Context(), filepath.Join(t.TempDir(), "upgrade.db"), platform.NewLogger(io.Discard, 0))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	previous, err := platform.LoadMigrations(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Migrate(t.Context(), previous); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		for _, query := range []string{
			`INSERT INTO identities(id,name,created_at) VALUES('alice','Alice','2026-11-01')`,
			`INSERT INTO accounts(identity_id,name_key,created_at) VALUES('alice','alice',1000)`,
			`INSERT INTO passkeys(credential_id,identity_id,label,credential,created_at) VALUES(X'01','alice','Used','{}',1000),(X'02','alice','Unused','{}',1000)`,
			`INSERT INTO sessions(id,token_hash,identity_id,account_id,generation,created_at,expires_at) VALUES('session',randomblob(32),'alice','alice',1,1000,9000)`,
			`INSERT INTO session_authentications(session_id,method,purpose,authenticated_at,passkey_credential_id,recent_proof) VALUES('session','passkey','sign_in',2000,X'01',1),('session','passkey','reauthentication',3000,X'01',1)`,
		} {
			if _, err := tx.ExecContext(t.Context(), query); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	all, err := platform.LoadMigrations(identity.Migrations())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Migrate(t.Context(), all); err != nil {
		t.Fatal(err)
	}
	var used, unused sql.NullInt64
	if err := db.Read().QueryRowContext(t.Context(), `SELECT (SELECT last_used_at FROM passkeys WHERE credential_id=X'01'),(SELECT last_used_at FROM passkeys WHERE credential_id=X'02')`).Scan(&used, &unused); err != nil {
		t.Fatal(err)
	}
	if used.Int64 != 3000 || unused.Valid {
		t.Fatalf("last use = %v / %v", used, unused)
	}
}

func TestSignInHistoryShowsTheAccountsRecentRequestsAndOutcomes(t *testing.T) {
	f := newFixture(t, filepath.Join(t.TempDir(), "falky.db"))
	account, _ := enroll(t, f, "Alice")
	bob, _ := enroll(t, f, "Bob")

	// Approved and signed in through a link, which cancels its other candidate.
	link, _, err := f.ident.CreateSignInLink(t.Context(), account.Token)
	if err != nil {
		t.Fatal(err)
	}
	approved, _, err := f.ident.BeginSignInRequest(t.Context(), link.Token, "", "", safariIPhone)
	if err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(time.Second)
	withdrawn, _, err := f.ident.BeginSignInRequest(t.Context(), link.Token, "", "", chromeWindows)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.ident.ApproveSignInLink(t.Context(), account.Token, link.Link.ID, approved.Code); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ident.FinishSignInRequest(t.Context(), approved.Request.ID, approved.BrowserSecret, link.Token, ""); err != nil {
		t.Fatal(err)
	}

	// Denied through a second link.
	f.clock.Advance(time.Minute)
	link2, _, err := f.ident.CreateSignInLink(t.Context(), account.Token)
	if err != nil {
		t.Fatal(err)
	}
	denied, _, err := f.ident.BeginSignInRequest(t.Context(), link2.Token, "", "", chromeWindows)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.ident.DenySignInRequest(t.Context(), account.Token, link2.Link.ID, denied.Request.ID); err != nil {
		t.Fatal(err)
	}

	// Left to expire on a third link.
	f.clock.Advance(time.Minute)
	link3, _, err := f.ident.CreateSignInLink(t.Context(), account.Token)
	if err != nil {
		t.Fatal(err)
	}
	expired, _, err := f.ident.BeginSignInRequest(t.Context(), link3.Token, "", "", firefoxLinux)
	if err != nil {
		t.Fatal(err)
	}
	history, err := f.ident.SignInHistory(t.Context(), account.Token)
	if err != nil || len(history) != 4 || history[0].ID != expired.Request.ID || history[0].Outcome != "pending" {
		t.Fatalf("history while pending = %+v, %v", history, err)
	}
	f.clock.Advance(identity.SignInTTL)
	if _, err := f.ident.MaintainSignIns(t.Context()); err != nil {
		t.Fatal(err)
	}

	// A QR request Bob approves is his, not Alice's.
	qr, _, err := f.ident.BeginQRSignIn(t.Context(), "", "", firefoxLinux, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.ident.ApproveQRSignIn(t.Context(), bob.Token, qr.QRToken); err != nil {
		t.Fatal(err)
	}

	history, err = f.ident.SignInHistory(t.Context(), account.Token)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 4 {
		t.Fatalf("history = %+v", history)
	}
	want := []struct {
		id, outcome string
		device      identity.Device
	}{
		{expired.Request.ID, "expired", identity.Device{Browser: "Firefox", OS: "Linux"}},
		{denied.Request.ID, "denied", identity.Device{Browser: "Chrome", OS: "Windows"}},
		{withdrawn.Request.ID, "cancelled", identity.Device{Browser: "Chrome", OS: "Windows"}},
		{approved.Request.ID, "approved", identity.Device{Browser: "Safari", OS: "iPhone"}},
	}
	for i, w := range want {
		if history[i].ID != w.id || history[i].Outcome != w.outcome || history[i].Device != w.device || history[i].Type != "link" {
			t.Errorf("history[%d] = %+v, want %+v", i, history[i], w)
		}
	}
	if history[3].ApprovedAt == nil || history[3].SignedInAt == nil || history[1].ApprovedAt != nil {
		t.Fatalf("times = %+v / %+v", history[3], history[1])
	}
	bobs, err := f.ident.SignInHistory(t.Context(), bob.Token)
	if err != nil || len(bobs) != 1 || bobs[0].ID != qr.Request.ID || bobs[0].Type != "qr" || bobs[0].Outcome != "approved" {
		t.Fatalf("bob's history = %+v, %v", bobs, err)
	}

	f.clock.Advance(identity.SignInHistoryWindow)
	if history, err := f.ident.SignInHistory(t.Context(), account.Token); err != nil || len(history) != 0 {
		t.Fatalf("history older than the window = %+v, %v", history, err)
	}
}

func TestPreferencesAreStoredWithTheIdentityAndRevisedOnEverySave(t *testing.T) {
	f := newFixture(t, filepath.Join(t.TempDir(), "falky.db"))
	alice, _ := f.enter(t, "Alice")
	bob, _ := f.enter(t, "Bob")
	if p, err := f.ident.Preferences(t.Context(), alice.ID); err != nil || p.Revision != 0 || p.Values != nil {
		t.Fatalf("unsaved preferences = %+v, %v", p, err)
	}
	values := identity.PreferenceValues{
		Theme: "light", Language: "en", OrbLight: "volume", Sounds: true, AwayMinutes: "30",
		Shortcuts: map[string]identity.Shortcut{
			"mute": {Code: "KeyQ", Label: "Q"}, "deafen": {Code: "KeyD", Label: "D"}, "camera": {Code: "KeyV", Label: "V"},
			"pushToTalk": {Code: "Space", Label: "Space"}, "leave": {Code: "KeyL", Label: "L"},
		},
	}
	saved, err := f.ident.SetPreferences(t.Context(), alice.ID, values)
	if err != nil || saved.Revision != 1 {
		t.Fatalf("first save = %+v, %v", saved, err)
	}
	if saved, err = f.ident.SetPreferences(t.Context(), alice.ID, values); err != nil || saved.Revision != 2 {
		t.Fatalf("unchanged save = %+v, %v", saved, err)
	}
	got, err := f.ident.Preferences(t.Context(), alice.ID)
	if err != nil || got.Revision != 2 || got.Values.Theme != "light" || got.Values.Shortcuts["mute"].Code != "KeyQ" || !got.Values.Sounds {
		t.Fatalf("read back = %+v, %v", got, err)
	}
	if p, err := f.ident.Preferences(t.Context(), bob.ID); err != nil || p.Revision != 0 {
		t.Fatalf("another identity's preferences = %+v, %v", p, err)
	}

	for name, change := range map[string]func(*identity.PreferenceValues){
		"theme":     func(v *identity.PreferenceValues) { v.Theme = "sepia" },
		"language":  func(v *identity.PreferenceValues) { v.Language = "ru" },
		"orb":       func(v *identity.PreferenceValues) { v.OrbLight = "glass" },
		"away":      func(v *identity.PreferenceValues) { v.AwayMinutes = "60" },
		"missing":   func(v *identity.PreferenceValues) { delete(v.Shortcuts, "leave") },
		"empty key": func(v *identity.PreferenceValues) { v.Shortcuts["leave"] = identity.Shortcut{Code: "", Label: "L"} },
		"duplicate": func(v *identity.PreferenceValues) { v.Shortcuts["leave"] = identity.Shortcut{Code: "KeyQ", Label: "Q"} },
	} {
		bad := values
		bad.Shortcuts = map[string]identity.Shortcut{}
		for k, v := range values.Shortcuts {
			bad.Shortcuts[k] = v
		}
		change(&bad)
		if _, err := f.ident.SetPreferences(t.Context(), alice.ID, bad); !errors.Is(err, identity.ErrInvalidPreferences) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got, _ := f.ident.Preferences(t.Context(), alice.ID); got.Revision != 2 {
		t.Fatalf("refused save changed the revision: %d", got.Revision)
	}
}

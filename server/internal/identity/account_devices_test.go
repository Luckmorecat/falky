package identity_test

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/kisshot/falky/server/internal/identity"
	"github.com/kisshot/falky/server/internal/identity/passkeytest"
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

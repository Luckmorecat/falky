package identity_test

import (
	"database/sql"
	"io"
	"io/fs"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/kisshot/falky/server/internal/identity"
	"github.com/kisshot/falky/server/internal/identity/passkeytest"
	"github.com/kisshot/falky/server/internal/platform"
)

func redeem(t *testing.T, f fixture, invite identity.Invitation, name string, ip ...string) identity.Enrollment {
	t.Helper()
	c, err := f.ident.BeginRegistration(t.Context(), identity.RegistrationInput{Invitation: invite.Token, Name: name, BrowserContext: "browser-secret"})
	if err != nil {
		t.Fatal(err)
	}
	r, err := f.ident.FinishRegistration(t.Context(), c.ID, "browser-secret", passkeytest.New(t).Registration(t, c.Creation, "https://falky.example"), "Laptop", ip...)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestInvitationListNamesWhoRedeemedItAndFromWhere(t *testing.T) {
	f := newFixture(t, filepath.Join(t.TempDir(), "falky.db"))
	var invites []identity.Invitation
	for range 4 {
		invite, err := f.ident.CreateInvitation(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		invites = append(invites, invite)
		f.clock.Advance(time.Minute)
	}
	redeemedAt := f.clock.Now().UTC()
	alice := redeem(t, f, invites[1], "Alice", "::ffff:203.0.113.42")
	bob := redeem(t, f, invites[2], "Bob")
	carol := redeem(t, f, invites[3], "Carol", "not an address")
	if err := f.ident.SetRedeemerLocation(t.Context(), alice.Session.Visitor.ID, identity.Location{CountryCode: "UA", City: "Kyiv"}); err != nil {
		t.Fatal(err)
	}

	list, err := f.ident.Invitations(t.Context())
	if err != nil || len(list) != 4 {
		t.Fatalf("Invitations = %+v, %v", list, err)
	}
	if list[0].Redeemed || list[0].Redemption != nil {
		t.Errorf("pending invitation = %+v, want no redemption", list[0])
	}
	for i, want := range []identity.Redemption{
		{At: redeemedAt, AccountID: alice.Session.Visitor.ID, AccountName: "Alice", IP: "203.0.113.42", Location: identity.Location{CountryCode: "UA", City: "Kyiv"}},
		{At: redeemedAt, AccountID: bob.Session.Visitor.ID, AccountName: "Bob"},
		{At: redeemedAt, AccountID: carol.Session.Visitor.ID, AccountName: "Carol"},
	} {
		got := list[i+1]
		if !got.Redeemed || got.Redemption == nil || *got.Redemption != want {
			t.Errorf("invitation %d redemption = %+v, want %+v", i+1, got.Redemption, want)
		}
	}
}

func TestRedeemerMigrationMatchesOnlyUnambiguousEarlierRedemptions(t *testing.T) {
	legacy := fstest.MapFS{}
	entries, err := fs.ReadDir(identity.Migrations(), ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() >= "0022" {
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
		for _, account := range []struct {
			id      string
			created int64
		}{
			{"alone", 100},
			{"second-early", 299},
			{"twin-a", 200},
			{"twin-b", 200},
			{"neighbour-a", 399},
			{"neighbour-b", 400},
			{"claimed-twice", 500},
			{"chain-a", 600},
			{"chain-b", 601},
		} {
			if _, err := tx.ExecContext(t.Context(), "INSERT INTO identities(id,name,created_at) VALUES(?,?,'2026-11-09T12:00:00Z')", account.id, "Name "+account.id); err != nil {
				return err
			}
			if _, err := tx.ExecContext(t.Context(), "INSERT INTO accounts(identity_id,name_key,created_at) VALUES(?,?,?)", account.id, account.id, account.created); err != nil {
				return err
			}
		}
		for _, invitation := range []struct {
			id       string
			redeemed any
		}{
			{"1-alone", 100},
			{"2-second-late", 300},
			{"3-twin", 200},
			{"4-twin", 200},
			{"5-two-accounts", 400},
			{"6-claims", 500},
			{"7-claims", 501},
			{"8-chain", 601},
			{"9-chain", 602},
			{"pending", nil},
		} {
			if _, err := tx.ExecContext(t.Context(), "INSERT INTO account_invitations(id,token_hash,created_at,expires_at,redeemed_at) VALUES(?,?,50,1000,?)", invitation.id, []byte(invitation.id), invitation.redeemed); err != nil {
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
	if applied, err := db.Migrate(t.Context(), all); err != nil || applied != 6 {
		t.Fatalf("migration=%d, %v; want invitation redeemers, account grants, session devices, passkey last use, sign-in request endings and preferences", applied, err)
	}
	list, err := identity.New(db, "https://falky.example").Invitations(t.Context())
	if err != nil || len(list) != 10 {
		t.Fatalf("Invitations = %+v, %v", list, err)
	}
	for i, want := range []identity.Redemption{
		{At: time.Unix(100, 0).UTC(), AccountID: "alone", AccountName: "Name alone"},
		{At: time.Unix(300, 0).UTC(), AccountID: "second-early", AccountName: "Name second-early"},
	} {
		if got := list[i].Redemption; got == nil || *got != want {
			t.Errorf("redemption %s = %+v, want %+v", list[i].ID, got, want)
		}
	}
	for _, invitation := range list[2:9] {
		if got := invitation.Redemption; got == nil || *got != (identity.Redemption{At: got.At}) {
			t.Errorf("ambiguous redemption %s = %+v, want it redeemed by an unknown account", invitation.ID, got)
		}
	}
	if list[9].Redeemed || list[9].Redemption != nil {
		t.Errorf("pending invitation = %+v, want no redemption", list[9])
	}
}

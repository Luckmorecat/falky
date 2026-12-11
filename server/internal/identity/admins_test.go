package identity_test

import (
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/kisshot/falky/server/internal/identity"
	"github.com/kisshot/falky/server/internal/platform"
)

func TestAdminMigrationLeavesExistingAccountsWithoutTheFlag(t *testing.T) {
	legacy := fstest.MapFS{}
	entries, err := fs.ReadDir(identity.Migrations(), ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		// The current service enrolls Alice and requires the invitation
		// redeemer columns.
		if entry.Name() >= "0021" && entry.Name() != "0022_invitation_redeemers.sql" {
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
	c := &clock{now: time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)}
	service := identity.New(db, "https://falky.example", identity.WithClock(c.Now))
	if _, err := service.EnsureLink(t.Context()); err != nil {
		t.Fatal(err)
	}
	access, err := service.Link(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	f := fixture{db: db, ident: service, clock: c, secret: strings.TrimPrefix(access, "https://falky.example/#k=")}
	alice, _ := enroll(t, f, "Alice")

	all, err := platform.LoadMigrations(identity.Migrations())
	if err != nil {
		t.Fatal(err)
	}
	if applied, err := db.Migrate(t.Context(), all); err != nil || applied != 1 {
		t.Fatalf("migration=%d, %v", applied, err)
	}
	accounts, err := service.Accounts(t.Context())
	if err != nil || len(accounts) != 1 || accounts[0].ID != alice.Session.Visitor.ID || accounts[0].Admin || accounts[0].Disabled {
		t.Fatalf("accounts after migrating = %+v, %v; want Alice, enabled and not an admin", accounts, err)
	}
	if admin, err := service.Admin(t.Context(), alice.Session); err != nil || admin {
		t.Fatalf("Admin after migrating = %v, %v; want false", admin, err)
	}
}

func TestSetAdminNamesUnknownAndDisabledAccounts(t *testing.T) {
	f := newFixture(t, filepath.Join(t.TempDir(), "falky.db"))
	alice, _ := enroll(t, f, "Alice")
	bob, _ := enroll(t, f, "Bob")
	id := alice.Session.Visitor.ID

	if err := f.ident.SetAdmin(t.Context(), "unknown", true); !errors.Is(err, identity.ErrNoVisitor) {
		t.Errorf("grant to an unknown account = %v, want ErrNoVisitor", err)
	}
	if err := f.ident.SetAdmin(t.Context(), "unknown", false); !errors.Is(err, identity.ErrNoVisitor) {
		t.Errorf("revoke from an unknown account = %v, want ErrNoVisitor", err)
	}
	if err := f.ident.SetAdmin(t.Context(), id, true); err != nil {
		t.Fatal(err)
	}
	if info, err := f.ident.AccountInfo(t.Context(), id); err != nil || !info.Admin {
		t.Fatalf("after grant = %+v, %v; want an admin", info, err)
	}
	if admin, err := f.ident.Admin(t.Context(), bob.Session); err != nil || admin {
		t.Errorf("another account = %v, %v; want not an admin", admin, err)
	}

	if _, err := f.ident.DisableAccountUnlessAdmin(t.Context(), id); !errors.Is(err, identity.ErrAccountIsAdmin) {
		t.Fatalf("disable an admin from the app = %v, want ErrAccountIsAdmin", err)
	}
	if info, err := f.ident.AccountInfo(t.Context(), id); err != nil || info.Disabled || info.Generation != 1 {
		t.Fatalf("refused disable changed the account: %+v, %v", info, err)
	}
	if _, err := f.ident.ValidateSession(t.Context(), alice.Session); err != nil {
		t.Fatalf("refused disable ended the session: %v", err)
	}

	// The operator still disables an admin, which then has no powers.
	if _, err := f.ident.DisableAccount(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if admin, err := f.ident.Admin(t.Context(), alice.Session); err != nil || admin {
		t.Errorf("a disabled admin = %v, %v; want no admin powers", admin, err)
	}
	if err := f.ident.SetAdmin(t.Context(), id, true); !errors.Is(err, identity.ErrDisabled) {
		t.Errorf("grant to a disabled account = %v, want ErrDisabled", err)
	}
	if err := f.ident.SetAdmin(t.Context(), id, false); err != nil {
		t.Errorf("revoke from a disabled account = %v, want success", err)
	}
	if info, err := f.ident.AccountInfo(t.Context(), id); err != nil || info.Admin || !info.Disabled {
		t.Errorf("after revoking from a disabled account = %+v, %v", info, err)
	}
}

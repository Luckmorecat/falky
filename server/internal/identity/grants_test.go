package identity_test

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/kisshot/falky/server/internal/identity"
	"github.com/kisshot/falky/server/internal/platform"
)

// migratedBefore opens a database migrated with the identity migrations
// whose names sort before version, and the later ones named in also.
func migratedBefore(t *testing.T, version string, also ...string) *platform.DB {
	t.Helper()
	legacy := fstest.MapFS{}
	entries, err := fs.ReadDir(identity.Migrations(), ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() >= version && !slices.Contains(also, entry.Name()) {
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
	return db
}

func migrateAll(t *testing.T, db *platform.DB) int {
	t.Helper()
	all, err := platform.LoadMigrations(identity.Migrations())
	if err != nil {
		t.Fatal(err)
	}
	applied, err := db.Migrate(t.Context(), all)
	if err != nil {
		t.Fatal(err)
	}
	return applied
}

func TestAdminMigrationLeavesExistingAccountsWithoutTheFlag(t *testing.T) {
	// The current service enrolls Alice and requires the invitation redeemer,
	// session device and passkey last use columns.
	db := migratedBefore(t, "0021", "0022_invitation_redeemers.sql", "0026_session_devices.sql", "0027_passkey_last_used.sql")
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

	if applied := migrateAll(t, db); applied != 4 {
		t.Fatalf("applied %d migrations, want account admins, account grants, sign-in request endings and preferences", applied)
	}
	accounts, err := service.Accounts(t.Context())
	if err != nil || len(accounts) != 1 || accounts[0].ID != alice.Session.Visitor.ID || accounts[0].Admin || accounts[0].Disabled {
		t.Fatalf("accounts after migrating = %+v, %v; want Alice, enabled and not an admin", accounts, err)
	}
	if can, err := service.Can(t.Context(), alice.Session, identity.ManageServer); err != nil || can {
		t.Fatalf("ManageServer after migrating = %v, %v; want false", can, err)
	}
}

// The grants migration turns every admin flag and private room mark into a
// grant, disabled accounts' included, and drops both columns. It runs after
// the invitation redeemers migration, whose reference to the account an
// invitation registered must survive the dropped columns.
func TestGrantsMigrationCarriesAdminFlagsAndPrivateRoomMarksOver(t *testing.T) {
	db := migratedBefore(t, "0022")
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	type account struct {
		id                              string
		disabled, admin, privateRooms   bool
		manage, oversee, createsPrivate bool
	}
	accounts := []account{
		{id: "alice", admin: true, manage: true},
		{id: "bob", privateRooms: true, createsPrivate: true},
		{id: "carol", disabled: true, admin: true, privateRooms: true},
		{id: "dave"},
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		for i, a := range accounts {
			if _, err := tx.ExecContext(t.Context(), "INSERT INTO identities(id,name,created_at) VALUES(?,?,?)", a.id, a.id, now.Format(time.RFC3339Nano)); err != nil {
				return err
			}
			if _, err := tx.ExecContext(t.Context(), "INSERT INTO accounts(identity_id,name_key,created_at,disabled,admin,private_rooms) VALUES(?,?,?,?,?,?)", a.id, a.id, now.Unix()+int64(10*i), a.disabled, a.admin, a.privateRooms); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(t.Context(), "INSERT INTO account_invitations(id,token_hash,created_at,expires_at,redeemed_at) VALUES('alice-invite',x'01',?,?,?)", now.Unix()-60, now.Unix()+60, now.Unix())
		return err
	}); err != nil {
		t.Fatal(err)
	}

	if applied := migrateAll(t, db); applied != 6 {
		t.Fatalf("applied %d migrations, want invitation redeemers, account grants, session devices, passkey last use, sign-in request endings and preferences", applied)
	}
	var broken int
	if err := db.Read().QueryRowContext(t.Context(), "SELECT count(*) FROM pragma_foreign_key_check").Scan(&broken); err != nil || broken != 0 {
		t.Errorf("foreign key violations after migrating = %d, %v; want none", broken, err)
	}
	var columns int
	if err := db.Read().QueryRowContext(t.Context(), "SELECT count(*) FROM pragma_table_info('accounts') WHERE name IN ('admin','private_rooms')").Scan(&columns); err != nil || columns != 0 {
		t.Errorf("accounts keeps %d of the old columns, %v; want both dropped", columns, err)
	}
	var grants int
	if err := db.Read().QueryRowContext(t.Context(), "SELECT count(*) FROM account_grants WHERE granted_at>0").Scan(&grants); err != nil || grants != 4 {
		t.Errorf("grants after migrating = %d, %v; want 4 with a grant time", grants, err)
	}
	service := identity.New(db, "https://falky.example")
	if invitations, err := service.Invitations(t.Context()); err != nil || len(invitations) != 1 || invitations[0].Redemption == nil || invitations[0].Redemption.AccountID != "alice" {
		t.Errorf("invitations after migrating = %+v, %v; want one redeemed by alice", invitations, err)
	}
	for _, a := range accounts {
		info, err := service.AccountInfo(t.Context(), a.id)
		if err != nil || info.Admin != a.admin || info.PrivateRooms != a.privateRooms || info.Overseer || info.Disabled != a.disabled {
			t.Errorf("%s after migrating = %+v, %v; want admin %v, private rooms %v, disabled %v", a.id, info, err, a.admin, a.privateRooms, a.disabled)
		}
		for p, want := range map[identity.Permission]bool{identity.ManageServer: a.manage, identity.OverseePrivateRooms: a.oversee, identity.CreatePrivateRooms: a.createsPrivate} {
			if got, err := identity.Permitted(t.Context(), db.Read(), a.id, p); err != nil || got != want {
				t.Errorf("%s may %s = %v, %v; want %v", a.id, p, got, err, want)
			}
		}
		if got, err := identity.MayCreatePrivateRooms(t.Context(), db.Read(), a.id); err != nil || got != a.createsPrivate {
			t.Errorf("%s may create private rooms = %v, %v; want %v", a.id, got, err, a.createsPrivate)
		}
	}
}

func TestAGrantWithAnUnknownNameGivesNoPermission(t *testing.T) {
	f := newFixture(t, filepath.Join(t.TempDir(), "falky.db"))
	alice, _ := enroll(t, f, "Alice")
	id := alice.Session.Visitor.ID
	if err := f.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), "INSERT INTO account_grants(identity_id,name,granted_at) VALUES(?,'superuser',1),(?,'Admin',1),(?,'',1)", id, id, id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []identity.Permission{identity.ManageServer, identity.OverseePrivateRooms, identity.CreatePrivateRooms, "superuser"} {
		if got, err := f.ident.Can(t.Context(), alice.Session, p); err != nil || got {
			t.Errorf("may %s = %v, %v; want false", p, got, err)
		}
	}
	if _, err := f.ident.AdminSession(t.Context(), alice.Token); !errors.Is(err, identity.ErrAdminRequired) {
		t.Errorf("AdminSession = %v, want ErrAdminRequired", err)
	}
	info, err := f.ident.AccountInfo(t.Context(), id)
	if err != nil || info.Admin || info.Overseer || info.PrivateRooms || !slices.Equal(info.Grants, []string{"", "Admin", "superuser"}) {
		t.Errorf("account = %+v, %v; want no powers and the stored grants listed", info, err)
	}
}

func TestPermissionsAreReadOnEveryCheckAndADisabledAccountHasNone(t *testing.T) {
	f := newFixture(t, filepath.Join(t.TempDir(), "falky.db"))
	alice, _ := enroll(t, f, "Alice")
	id := alice.Session.Visitor.ID
	ctx := t.Context()
	can := func() []identity.Permission {
		t.Helper()
		var got []identity.Permission
		for _, p := range []identity.Permission{identity.ManageServer, identity.OverseePrivateRooms, identity.CreatePrivateRooms} {
			ok, err := f.ident.Can(ctx, alice.Session, p)
			if err != nil {
				t.Fatal(err)
			}
			if ok {
				got = append(got, p)
			}
		}
		return got
	}

	if _, err := f.ident.SetOverseer(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	if got := can(); !slices.Equal(got, []identity.Permission{identity.ManageServer, identity.OverseePrivateRooms}) {
		t.Fatalf("an overseer may %v, want to manage the server and oversee private rooms", got)
	}
	for name, check := range map[string]func(context.Context, string) (identity.Session, error){"AdminSession": f.ident.AdminSession, "OverseerSession": f.ident.OverseerSession} {
		if _, err := check(ctx, alice.Token); err != nil {
			t.Errorf("%s of an overseer = %v", name, err)
		}
	}
	if _, err := f.ident.SetOverseer(ctx, id, false); err != nil {
		t.Fatal(err)
	}
	if got := can(); len(got) != 0 {
		t.Fatalf("after revoking overseer the account may %v, want nothing", got)
	}
	if _, err := f.ident.OverseerSession(ctx, alice.Token); !errors.Is(err, identity.ErrAdminRequired) {
		t.Errorf("OverseerSession after the revoke = %v, want ErrAdminRequired", err)
	}
	if _, err := f.ident.ValidateSession(ctx, alice.Session); err != nil {
		t.Fatalf("a revoke ended the session: %v", err)
	}

	for _, grant := range []func(context.Context, string, bool) (bool, error){f.ident.SetAdmin, f.ident.SetOverseer, f.ident.SetPrivateRooms} {
		if changed, err := grant(ctx, id, true); err != nil || !changed {
			t.Fatalf("granting = %v, %v; want a change", changed, err)
		}
		if changed, err := grant(ctx, id, true); err != nil || changed {
			t.Errorf("granting again = %v, %v; want no change", changed, err)
		}
	}
	if _, err := f.ident.DisableAccount(ctx, id); err != nil {
		t.Fatal(err)
	}
	for _, p := range []identity.Permission{identity.ManageServer, identity.OverseePrivateRooms, identity.CreatePrivateRooms} {
		if got, err := identity.Permitted(ctx, f.db.Read(), id, p); err != nil || got {
			t.Errorf("a disabled account holding every grant may %s = %v, %v; want false", p, got, err)
		}
	}
	if info, err := f.ident.AccountInfo(ctx, id); err != nil || !info.Admin || !info.Overseer || !info.PrivateRooms || !info.Disabled {
		t.Errorf("disabled account = %+v, %v; want its grants still listed", info, err)
	}
}

// The overseer check comes after the admin check and before the proof
// check, so only an overseer is ever asked for a proof.
func TestOverseerSessionChecksTheTiersBeforeTheProof(t *testing.T) {
	f := newFixture(t, filepath.Join(t.TempDir(), "falky.db"))
	member, _ := enroll(t, f, "Member")
	admin, _ := enroll(t, f, "Admin")
	overseer, _ := enroll(t, f, "Overseer")
	_, guest := f.enter(t, "Guest")
	if _, err := f.ident.SetAdmin(t.Context(), admin.Session.Visitor.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ident.SetOverseer(t.Context(), overseer.Session.Visitor.ID, true); err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(identity.RecentProofTTL + time.Minute)
	for _, tc := range []struct {
		who, token string
		want       error
	}{
		{"a guest", guest, identity.ErrAdminRequired},
		{"an account", member.Token, identity.ErrAdminRequired},
		{"an admin", admin.Token, identity.ErrOverseerRequired},
		{"an overseer", overseer.Token, identity.ErrRecentProof},
	} {
		if _, err := f.ident.OverseerSession(t.Context(), tc.token); !errors.Is(err, tc.want) {
			t.Errorf("OverseerSession of %s without a recent proof = %v, want %v", tc.who, err, tc.want)
		}
	}
	if _, err := f.ident.AdminSession(t.Context(), overseer.Token); !errors.Is(err, identity.ErrRecentProof) {
		t.Errorf("AdminSession of an overseer without a recent proof = %v, want ErrRecentProof", err)
	}
}

func TestADisabledOverseerFailsTheOverseerGuard(t *testing.T) {
	f := newFixture(t, filepath.Join(t.TempDir(), "falky.db"))
	overseer, _ := enroll(t, f, "Overseer")
	id := overseer.Session.Visitor.ID
	if _, err := f.ident.SetOverseer(t.Context(), id, true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ident.OverseerSession(t.Context(), overseer.Token); err != nil {
		t.Fatalf("OverseerSession of an enabled overseer: %v", err)
	}
	if _, err := f.ident.DisableAccount(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	for name, guard := range map[string]func(context.Context, string) (identity.Session, error){
		"OverseerSession": f.ident.OverseerSession, "AdminSession": f.ident.AdminSession,
	} {
		if session, err := guard(t.Context(), overseer.Token); err == nil || session != (identity.Session{}) {
			t.Errorf("%s of a disabled overseer = %+v, %v; want a refusal", name, session, err)
		}
	}
	if ok, err := identity.Permitted(t.Context(), f.db.Read(), id, identity.OverseePrivateRooms); err != nil || ok {
		t.Errorf("Permitted(OverseePrivateRooms) of a disabled overseer = %v, %v; want false", ok, err)
	}
}

// A guard for a permission with no refusal of its own refuses rather than
// passing, as does a guard asked for no permission at all.
func TestTheSessionGuardFailsClosed(t *testing.T) {
	f := newFixture(t, filepath.Join(t.TempDir(), "falky.db"))
	member, _ := enroll(t, f, "Member")
	marked, _ := enroll(t, f, "Marked")
	if _, err := f.ident.SetPrivateRooms(t.Context(), marked.Session.Visitor.ID, true); err != nil {
		t.Fatal(err)
	}
	if session, err := f.ident.PermittedSession(t.Context(), member.Token, identity.CreatePrivateRooms); err == nil || session != (identity.Session{}) {
		t.Errorf("guard for an unmapped permission the account lacks = %+v, %v; want a refusal", session, err)
	}
	if session, err := f.ident.PermittedSession(t.Context(), member.Token, identity.Permission("unknown")); err == nil || session != (identity.Session{}) {
		t.Errorf("guard for an unknown permission = %+v, %v; want a refusal", session, err)
	}
	if session, err := f.ident.PermittedSession(t.Context(), member.Token); err == nil || session != (identity.Session{}) {
		t.Errorf("guard asked for no permission = %+v, %v; want a refusal", session, err)
	}
	if _, err := f.ident.PermittedSession(t.Context(), marked.Token, identity.CreatePrivateRooms); err != nil {
		t.Errorf("guard for an unmapped permission the account holds: %v", err)
	}
}

func TestSetAdminNamesUnknownAndDisabledAccounts(t *testing.T) {
	f := newFixture(t, filepath.Join(t.TempDir(), "falky.db"))
	alice, _ := enroll(t, f, "Alice")
	bob, _ := enroll(t, f, "Bob")
	id := alice.Session.Visitor.ID

	if _, err := f.ident.SetAdmin(t.Context(), "unknown", true); !errors.Is(err, identity.ErrNoVisitor) {
		t.Errorf("grant to an unknown account = %v, want ErrNoVisitor", err)
	}
	if _, err := f.ident.SetAdmin(t.Context(), "unknown", false); !errors.Is(err, identity.ErrNoVisitor) {
		t.Errorf("revoke from an unknown account = %v, want ErrNoVisitor", err)
	}
	if _, err := f.ident.SetAdmin(t.Context(), id, true); err != nil {
		t.Fatal(err)
	}
	if info, err := f.ident.AccountInfo(t.Context(), id); err != nil || !info.Admin || info.Overseer || !slices.Equal(info.Grants, []string{"admin"}) {
		t.Fatalf("after grant = %+v, %v; want an admin", info, err)
	}
	if admin, err := f.ident.Can(t.Context(), bob.Session, identity.ManageServer); err != nil || admin {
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
	if admin, err := f.ident.Can(t.Context(), alice.Session, identity.ManageServer); err != nil || admin {
		t.Errorf("a disabled admin = %v, %v; want no admin powers", admin, err)
	}
	if _, err := f.ident.SetAdmin(t.Context(), id, true); !errors.Is(err, identity.ErrDisabled) {
		t.Errorf("grant to a disabled account = %v, want ErrDisabled", err)
	}
	if _, err := f.ident.SetAdmin(t.Context(), id, false); err != nil {
		t.Errorf("revoke from a disabled account = %v, want success", err)
	}
	if info, err := f.ident.AccountInfo(t.Context(), id); err != nil || info.Admin || !info.Disabled {
		t.Errorf("after revoking from a disabled account = %+v, %v", info, err)
	}
}

func TestSetOverseerNamesUnknownAndDisabledAccountsAndTheAppNeverDisablesAnOverseer(t *testing.T) {
	f := newFixture(t, filepath.Join(t.TempDir(), "falky.db"))
	alice, _ := enroll(t, f, "Alice")
	id := alice.Session.Visitor.ID

	for _, held := range []bool{true, false} {
		if _, err := f.ident.SetOverseer(t.Context(), "unknown", held); !errors.Is(err, identity.ErrNoVisitor) {
			t.Errorf("set overseer %v for an unknown account = %v, want ErrNoVisitor", held, err)
		}
	}
	for range 2 {
		if _, err := f.ident.SetOverseer(t.Context(), id, true); err != nil {
			t.Fatal(err)
		}
	}
	if info, err := f.ident.AccountInfo(t.Context(), id); err != nil || !info.Admin || !info.Overseer || !slices.Equal(info.Grants, []string{"overseer"}) {
		t.Fatalf("after granting overseer = %+v, %v; want an overseer, so an admin too", info, err)
	}
	if _, err := f.ident.DisableAccountUnlessAdmin(t.Context(), id); !errors.Is(err, identity.ErrAccountIsAdmin) {
		t.Fatalf("disable an overseer from the app = %v, want ErrAccountIsAdmin", err)
	}
	if info, err := f.ident.AccountInfo(t.Context(), id); err != nil || info.Disabled {
		t.Fatalf("refused disable changed the account: %+v, %v", info, err)
	}

	if _, err := f.ident.DisableAccount(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ident.SetOverseer(t.Context(), id, true); !errors.Is(err, identity.ErrDisabled) {
		t.Errorf("grant overseer to a disabled account = %v, want ErrDisabled", err)
	}
	if _, err := f.ident.SetOverseer(t.Context(), id, false); err != nil {
		t.Errorf("revoke overseer from a disabled account = %v, want success", err)
	}
	if info, err := f.ident.AccountInfo(t.Context(), id); err != nil || info.Overseer || info.Admin || len(info.Grants) != 0 {
		t.Errorf("after revoking from a disabled account = %+v, %v", info, err)
	}
}

// Grants are read and written in grants.go only; everything else asks for a
// permission.
func TestOnlyTheGrantsCodeReadsGrants(t *testing.T) {
	for _, root := range []string{"..", "../../cmd"} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || path == filepath.Join("..", "identity", "grants.go") {
				return err
			}
			body, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if strings.Contains(string(body), "account_grants") {
				t.Errorf("%s reads grants; ask identity for a permission instead", path)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

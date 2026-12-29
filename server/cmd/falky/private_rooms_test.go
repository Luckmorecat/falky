package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"io"
	"io/fs"
	"maps"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/kisshot/falky/server/internal/admin"
	"github.com/kisshot/falky/server/internal/identity"
	"github.com/kisshot/falky/server/internal/platform"
	"github.com/kisshot/falky/server/internal/rooms"
	"github.com/kisshot/falky/server/internal/voice"
	"github.com/kisshot/falky/server/internal/voice/voicetest"
)

// privateRoomsVersion is the first migration of private rooms and room
// guests.
const privateRoomsVersion = 18

// privateRoomWipesVersion is the migration that lets a private room's wipe
// stop part-way and be finished later.
const privateRoomWipesVersion = 20

// wantForeignKeysHold fails the test unless db enforces foreign keys and
// every row's references hold.
func wantForeignKeysHold(t *testing.T, db *platform.DB) {
	t.Helper()
	ctx := t.Context()
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		var enforced bool
		if err := tx.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&enforced); err != nil || !enforced {
			t.Errorf("foreign keys enforced = %v, %v; want enforced", enforced, err)
		}
		rows, err := tx.QueryContext(ctx, "PRAGMA foreign_key_check")
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var table, parent string
			var row sql.NullInt64
			var fk int
			if err := rows.Scan(&table, &row, &parent, &fk); err != nil {
				return err
			}
			t.Errorf("row %v of %s refers to a missing %s", row, table, parent)
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
}

// migrationsBefore are the migrations of every module older than version.
func migrationsBefore(t *testing.T, version int) platform.Migrations {
	t.Helper()
	older := fstest.MapFS{}
	for _, source := range migrationSources {
		entries, err := fs.ReadDir(source, ".")
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if v, err := strconv.Atoi(entry.Name()[:4]); err != nil || v >= version {
				continue
			}
			raw, err := fs.ReadFile(source, entry.Name())
			if err != nil {
				t.Fatal(err)
			}
			older[entry.Name()] = &fstest.MapFile{Data: raw}
		}
	}
	ms, err := platform.LoadMigrations(older)
	if err != nil {
		t.Fatal(err)
	}
	return ms
}

func TestUpgradingCarriesRoomsTheirContentAndSessionsThroughPrivateRooms(t *testing.T) {
	ctx := t.Context()
	db, err := platform.OpenDB(ctx, filepath.Join(t.TempDir(), "falky.db"), platform.NewLogger(io.Discard, 0))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Migrate(ctx, migrationsBefore(t, privateRoomsVersion)); err != nil {
		t.Fatalf("migrating to the schema before private rooms: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	stamp := now.Format(time.RFC3339Nano)
	hash := func(token string) []byte {
		sum := sha256.Sum256([]byte(token))
		return sum[:]
	}
	seed := []struct {
		query string
		args  []any
	}{
		{"INSERT INTO access(id,link_secret,generation,rotated_at) VALUES(1,'secret',3,?)", []any{stamp}},
		{"INSERT INTO identities(id,name,created_at) VALUES('guest','Gus',?),('account','Alice',?),('stale','Sam',?)", []any{stamp, stamp, stamp}},
		{"INSERT INTO accounts(identity_id,name_key,created_at) VALUES('account','alice',?)", []any{now.Unix()}},
		{"INSERT INTO sessions(id,token_hash,identity_id,account_id,generation,created_at,expires_at) VALUES('guest-session',?,'guest',NULL,3,?,?)", []any{hash("guest-cookie"), now.Unix(), now.Add(time.Hour).Unix()}},
		{"INSERT INTO sessions(id,token_hash,identity_id,account_id,generation,created_at,expires_at) VALUES('account-session',?,'account','account',1,?,?)", []any{hash("account-cookie"), now.Unix(), now.Add(time.Hour).Unix()}},
		{"INSERT INTO sessions(id,token_hash,identity_id,account_id,generation,created_at,expires_at) VALUES('stale-session',?,'stale',NULL,2,?,?)", []any{hash("stale-cookie"), now.Unix(), now.Add(time.Hour).Unix()}},
		{"INSERT INTO rooms(id,name,created_at) VALUES('lounge','Lounge',?),('games','Games',?)", []any{stamp, stamp}},
		{"INSERT INTO messages(id,room_id,author_id,author_name,body,request_key,created_at) VALUES('m1','lounge','guest','Gus','hello','k1',?)", []any{stamp}},
		{"INSERT INTO messages(id,room_id,author_id,author_name,body,request_key,created_at,reply_to,edited_at) VALUES('m2','lounge','account','Alice','hi','k2',?,'m1',?)", []any{stamp, stamp}},
		{"INSERT INTO message_reactions(message_id,visitor_id,reaction,created_at) VALUES('m1','account','heart',?)", []any{stamp}},
		{"INSERT INTO attachments(id,owner_id,room_id,filename,state,allocation,reserved,message_id,position) VALUES('a1','guest','lounge','note.txt','posted','posted',5,'m1',0)", nil},
		{"INSERT INTO attachments(id,owner_id,room_id,filename,state,expires_at,allocation,reserved) VALUES('a2','account','games','draft.txt','ready',?,'staging',5)", []any{now.Add(time.Hour).Unix()}},
		{"INSERT INTO voice_grants(transport,session_id,identity_id,session_kind,generation,room_id) VALUES('guest-voice','guest-session','guest','guest',3,'lounge'),('account-voice','account-session','account','account',1,'games')", nil},
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		for _, s := range seed {
			if _, err := tx.ExecContext(ctx, s.query, s.args...); err != nil {
				t.Errorf("%s: %v", s.query, err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if t.Failed() {
		t.FailNow()
	}
	counts := func() map[string]int {
		n := map[string]int{}
		for _, table := range []string{"identities", "accounts", "sessions", "rooms", "messages", "message_reactions", "attachments", "voice_grants"} {
			var c int
			if err := db.Read().QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&c); err != nil {
				t.Fatal(err)
			}
			n[table] = c
		}
		return n
	}
	before := counts()

	all, err := platform.LoadMigrations(migrationSources...)
	if err != nil {
		t.Fatal(err)
	}
	applied, err := db.Migrate(ctx, all)
	if err != nil {
		t.Fatalf("migrating through private rooms: %v", err)
	}
	if applied != 13 {
		t.Errorf("applied %d migrations, want the thirteen of private rooms, room guests, private room wipes, account admins, invitation redeemers, account grants, room blocks, room removals, session devices, passkey last use, sign-in request endings, preferences and voice grant devices", applied)
	}
	wantForeignKeysHold(t, db)
	if after := counts(); !maps.Equal(before, after) {
		t.Errorf("rows before %v, after %v; want every row kept", before, after)
	}
	for _, check := range []struct {
		query string
		want  int
	}{
		{"SELECT count(*) FROM sessions WHERE id='guest-session' AND access_generation=3", 1},
		{"SELECT count(*) FROM sessions WHERE id='stale-session' AND access_generation=2", 1},
		{"SELECT count(*) FROM sessions WHERE id='account-session' AND access_generation IS NULL", 1},
		{"SELECT count(*) FROM account_grants", 0},
		{"SELECT count(*) FROM private_rooms", 0},
		{"SELECT count(*) FROM room_access", 0},
		{"SELECT count(*) FROM room_blocks", 0},
		{"SELECT count(*) FROM removed_rooms", 0},
		{"SELECT count(*) FROM voice_grants WHERE revoked=0", 2},
	} {
		var got int
		if err := db.Read().QueryRowContext(ctx, check.query).Scan(&got); err != nil || got != check.want {
			t.Errorf("%s = %d, %v; want %d", check.query, got, err, check.want)
		}
	}

	// Every room is still an ordinary room, open to whoever had server
	// access before the upgrade and to nobody else.
	ident := identity.New(db, "https://falky.example", identity.WithRoomAccess(rooms.HasRoomAccess))
	if err := ident.InitializeColours(ctx); err != nil {
		t.Fatal(err)
	}
	rs := rooms.New(db, rooms.WithNameCheck(ident.NameTaken))
	listed, err := rs.List(ctx)
	if err != nil || len(listed) != 2 {
		t.Fatalf("ordinary rooms after the upgrade = %+v, %v; want both rooms", listed, err)
	}
	for id, want := range map[string]bool{"guest": true, "account": true, "stale": false} {
		got, err := identity.ServerAccess(ctx, db.Read(), id, time.Now())
		if err != nil || got != want {
			t.Errorf("server access of %s = %v, %v; want %v", id, got, err, want)
		}
	}
	for _, token := range []string{"guest-cookie", "account-cookie"} {
		session, err := ident.ResolveSession(ctx, token)
		if err != nil || session.RoomGuest {
			t.Errorf("session of %s = %+v, %v; want it valid and not a room guest", token, session, err)
			continue
		}
		if err := rs.Authorize(ctx, session.Visitor, "lounge", rooms.ReadMessages); err != nil {
			t.Errorf("%s reading the lounge after the upgrade: %v", token, err)
		}
	}
	if _, err := ident.ResolveSession(ctx, "stale-cookie"); err == nil {
		t.Error("a session of a replaced access link resolves after the upgrade")
	}

	// Voice grants made before the upgrade stay valid.
	vs := voice.New(voicetest.New(), ident, rs, voice.Config{APIKey: "key", APISecret: "secret", RoomCap: 8}, voice.WithDB(db))
	if err := vs.ValidateGrants(ctx); err != nil {
		t.Fatalf("ValidateGrants: %v", err)
	}
	var revoked int
	if err := db.Read().QueryRowContext(ctx, "SELECT count(*) FROM voice_grants WHERE revoked=1").Scan(&revoked); err != nil || revoked != 0 {
		t.Errorf("revoked voice grants after validating = %d, %v; want none", revoked, err)
	}
}

func TestAccountCommandsMarkAnAccountForPrivateRooms(t *testing.T) {
	dir := t.TempDir()
	vars := map[string]string{platform.EnvDBPath: filepath.Join(dir, "falky.db"), platform.EnvAdminSocket: filepath.Join(dir, "admin.sock"), platform.EnvPublicOrigin: "https://falky.example"}
	cfg, err := platform.LoadConfig(env(vars))
	if err != nil {
		t.Fatal(err)
	}
	var logs syncBuffer
	startServer(t, cfg, &logs)
	db, err := platform.OpenDB(t.Context(), cfg.DBPath, platform.NewLogger(io.Discard, 0))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(t.Context(), "INSERT INTO identities(id,name,created_at) VALUES('01JBX6Z8Q3M5W2K7R9T4V1C0DE','Alice',?)", time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
			return err
		}
		_, err := tx.ExecContext(t.Context(), "INSERT INTO accounts(identity_id,name_key,created_at) VALUES('01JBX6Z8Q3M5W2K7R9T4V1C0DE','alice',?)", time.Now().Unix())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	marked := func() bool {
		t.Helper()
		code, out, stderr := runCommand(t, env(vars), "account", "list")
		var accounts []struct {
			ID           string
			PrivateRooms bool
		}
		if code != 0 || stderr != "" || json.Unmarshal([]byte(out), &accounts) != nil || len(accounts) != 1 {
			t.Fatalf("account list = %d %q %q", code, out, stderr)
		}
		return accounts[0].PrivateRooms
	}

	if marked() {
		t.Fatal("a new account is marked for private rooms")
	}
	if code, out, stderr := runCommand(t, env(vars), "account", "allow-private-rooms", "01JBX6Z8Q3M5W2K7R9T4V1C0DE"); code != 0 || stderr != "" {
		t.Fatalf("allow-private-rooms = %d %q %q", code, out, stderr)
	}
	if !marked() {
		t.Error("account list does not show the mark after allow-private-rooms")
	}
	if code, out, stderr := runCommand(t, env(vars), "account", "disallow-private-rooms", "01JBX6Z8Q3M5W2K7R9T4V1C0DE"); code != 0 || stderr != "" {
		t.Fatalf("disallow-private-rooms = %d %q %q", code, out, stderr)
	}
	if marked() {
		t.Error("account list shows the mark after disallow-private-rooms")
	}
	if code, _, stderr := runCommand(t, env(vars), "account", "allow-private-rooms", "01JBX8C4N2F6H8K0P3R5T7W9YZ"); code == 0 || stderr == "" {
		t.Errorf("allow-private-rooms of an unknown account = %d %q, want a failure", code, stderr)
	}
	if code, _, stderr := runCommand(t, env(vars), "account", "allow-private-rooms"); code == 0 || stderr == "" {
		t.Errorf("allow-private-rooms without an ID = %d %q, want a usage failure", code, stderr)
	}
}

func TestUpgradingKeepsPrivateRoomsAndTheirContentThroughWipes(t *testing.T) {
	ctx := t.Context()
	db, err := platform.OpenDB(ctx, filepath.Join(t.TempDir(), "falky.db"), platform.NewLogger(io.Discard, 0))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Migrate(ctx, migrationsBefore(t, privateRoomWipesVersion)); err != nil {
		t.Fatalf("migrating to the schema before private room wipes: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	stamp := now.Format(time.RFC3339Nano)
	used := now.Add(-time.Hour).Unix()
	linkHash := sha256.Sum256([]byte("room-secret"))
	cookieHash := sha256.Sum256([]byte("rita-cookie"))
	seed := []struct {
		query string
		args  []any
	}{
		{"INSERT INTO access(id,link_secret,generation,rotated_at) VALUES(1,'secret',1,?)", []any{stamp}},
		{"INSERT INTO identities(id,name,created_at) VALUES('alice','Alice',?),('rita','Rita',?)", []any{stamp, stamp}},
		{"INSERT INTO accounts(identity_id,name_key,created_at,private_rooms) VALUES('alice','alice',?,1)", []any{now.Unix()}},
		{"INSERT INTO sessions(id,token_hash,identity_id,account_id,generation,created_at,expires_at) VALUES('rita-session',?,'rita',NULL,1,?,?)", []any{cookieHash[:], now.Unix(), now.Add(time.Hour).Unix()}},
		{"INSERT INTO rooms(id,name,created_at) VALUES('lounge','Lounge',?),('club','private club',?)", []any{stamp, stamp}},
		{"INSERT INTO private_rooms(room_id,name,creator_id,link_secret,link_hash,created_at,last_used_at) VALUES('club','Book club','alice','room-secret',?,?,?)", []any{linkHash[:], used, used}},
		{"INSERT INTO room_access(identity_id,room_id,granted_at) VALUES('alice','club',?),('rita','club',?)", []any{used, used}},
		{"INSERT INTO messages(id,room_id,author_id,author_name,body,request_key,created_at) VALUES('m1','club','rita','Rita','hello','k1',?)", []any{stamp}},
		{"INSERT INTO messages(id,room_id,author_id,author_name,body,request_key,created_at,reply_to) VALUES('m2','club','alice','Alice','hi','k2',?,'m1')", []any{stamp}},
		{"INSERT INTO message_reactions(message_id,visitor_id,reaction,created_at) VALUES('m1','alice','heart',?)", []any{stamp}},
		{"INSERT INTO attachments(id,owner_id,room_id,filename,state,allocation,reserved,message_id,position) VALUES('a1','rita','club','note.txt','posted','posted',5,'m1',0)", nil},
		{"INSERT INTO voice_grants(transport,session_id,identity_id,session_kind,generation,room_id) VALUES('rita-voice','rita-session','rita','guest',1,'club')", nil},
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		for _, s := range seed {
			if _, err := tx.ExecContext(ctx, s.query, s.args...); err != nil {
				t.Errorf("%s: %v", s.query, err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if t.Failed() {
		t.FailNow()
	}
	counts := func() map[string]int {
		n := map[string]int{}
		for _, table := range []string{"identities", "accounts", "sessions", "rooms", "private_rooms", "room_access", "messages", "message_reactions", "attachments", "voice_grants"} {
			var c int
			if err := db.Read().QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&c); err != nil {
				t.Fatal(err)
			}
			n[table] = c
		}
		return n
	}
	before := counts()

	all, err := platform.LoadMigrations(migrationSources...)
	if err != nil {
		t.Fatal(err)
	}
	if applied, err := db.Migrate(ctx, all); err != nil || applied != 11 {
		t.Fatalf("migrating through private room wipes applied %d, %v; want it, account admins, invitation redeemers, account grants, room blocks, room removals, session devices, passkey last use, sign-in request endings, preferences and voice grant devices", applied, err)
	}
	wantForeignKeysHold(t, db)
	if after := counts(); !maps.Equal(before, after) {
		t.Errorf("rows before %v, after %v; want every row kept", before, after)
	}

	// The room is not being wiped, keeps its last use and is not due.
	rs := rooms.New(db, rooms.WithIdlePeriod(30*24*time.Hour))
	list, err := rs.PrivateRooms(ctx)
	if err != nil || len(list) != 1 || list[0].ID != "club" || list[0].Wiping || list[0].LastUsed.Unix() != used {
		t.Fatalf("private rooms after the upgrade = %+v, %v", list, err)
	}
	if idle, expired, unfinished, err := rs.Due(ctx); err != nil || len(idle) != 0 || len(expired) != 0 || len(unfinished) != 0 {
		t.Errorf("due after the upgrade = %v, %v, %v, %v; want nothing", idle, expired, unfinished, err)
	}
	if removed, err := rs.ListRemoved(ctx, rooms.OperatorRemover()); err != nil || len(removed) != 0 {
		t.Errorf("removed rooms after the upgrade = %+v, %v; want none", removed, err)
	}
	// Its room guest still reads it.
	ident := identity.New(db, "https://falky.example", identity.WithRoomAccess(rooms.HasRoomAccess))
	if err := ident.InitializeColours(ctx); err != nil {
		t.Fatal(err)
	}
	session, err := ident.ResolveSession(ctx, "rita-cookie")
	if err != nil || !session.RoomGuest {
		t.Fatalf("Rita's session after the upgrade = %+v, %v; want a room guest", session, err)
	}
	if err := rs.Authorize(ctx, session.Visitor, "club", rooms.ReadMessages); err != nil {
		t.Errorf("Rita reading the private room after the upgrade: %v", err)
	}
}

func TestRoomCommandsListAndWipePrivateRooms(t *testing.T) {
	dir := t.TempDir()
	vars := map[string]string{platform.EnvDBPath: filepath.Join(dir, "falky.db"), platform.EnvAdminSocket: filepath.Join(dir, "admin.sock"), platform.EnvPublicOrigin: "https://falky.example"}
	cfg, err := platform.LoadConfig(env(vars))
	if err != nil {
		t.Fatal(err)
	}
	var logs syncBuffer
	startServer(t, cfg, &logs)
	db, err := platform.OpenDB(t.Context(), cfg.DBPath, platform.NewLogger(io.Discard, 0))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	const alice, club = "01JBX6Z8Q3M5W2K7R9T4V1C0DE", "01JBX7A2K9D4F6H8M0P3R5T7VW"
	now := time.Now()
	linkHash := sha256.Sum256([]byte("room-secret"))
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		for _, s := range []struct {
			query string
			args  []any
		}{
			{"INSERT INTO identities(id,name,created_at) VALUES(?,'Alice',?)", []any{alice, now.UTC().Format(time.RFC3339Nano)}},
			{"INSERT INTO accounts(identity_id,name_key,created_at) VALUES(?,'alice',?)", []any{alice, now.Unix()}},
			{"INSERT INTO account_grants(identity_id,name,granted_at) VALUES(?,'private_rooms',?)", []any{alice, now.Unix()}},
			{"INSERT INTO rooms(id,name,created_at) VALUES(?,'private '||?,?)", []any{club, club, now.UTC().Format(time.RFC3339Nano)}},
			{"INSERT INTO private_rooms(room_id,name,creator_id,link_secret,link_hash,created_at,last_used_at) VALUES(?,'Book club',?,'room-secret',?,?,?)", []any{club, alice, linkHash[:], now.Unix(), now.Unix()}},
			{"INSERT INTO room_access(identity_id,room_id,granted_at) VALUES(?,?,?)", []any{alice, club, now.Unix()}},
			{"INSERT INTO messages(id,room_id,author_id,author_name,body,request_key,created_at) VALUES('01JBX8C4N2F6H8K0P3R5T7W9YZ',?,?,'Alice','hello','k1',?)", []any{club, alice, now.UTC().Format(time.RFC3339Nano)}},
		} {
			if _, err := tx.ExecContext(t.Context(), s.query, s.args...); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	listed := func() []admin.PrivateRoom {
		t.Helper()
		code, out, stderr := runCommand(t, env(vars), "room", "list-private")
		var list []admin.PrivateRoom
		if code != 0 || stderr != "" || json.Unmarshal([]byte(out), &list) != nil {
			t.Fatalf("room list-private = %d %q %q", code, out, stderr)
		}
		return list
	}

	list := listed()
	if len(list) != 1 || list[0].ID != club || list[0].Name != "Book club" || list[0].CreatorID != alice || list[0].CreatorName != "Alice" ||
		list[0].LastUsed.Unix() != now.Unix() || !list[0].WipesAt.Equal(list[0].LastUsed.Add(cfg.PrivateRoomIdle)) || list[0].Wiping {
		t.Fatalf("room list-private = %+v, want the book club with its creator, last use and wipe date", list)
	}
	if code, out, stderr := runCommand(t, env(vars), "room", "wipe", club); code != 0 || out != "" || stderr != "" {
		t.Fatalf("room wipe = %d %q %q", code, out, stderr)
	}
	if list := listed(); len(list) != 0 {
		t.Errorf("room list-private after the wipe = %+v, want none", list)
	}
	for _, query := range []string{"SELECT count(*) FROM rooms WHERE id=?", "SELECT count(*) FROM messages WHERE room_id=?", "SELECT count(*) FROM room_access WHERE room_id=?"} {
		var n int
		if err := db.Read().QueryRowContext(t.Context(), query, club).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s = %d, %v; want none", query, n, err)
		}
	}
	if code, _, stderr := runCommand(t, env(vars), "room", "wipe", club); code != 1 || !strings.Contains(stderr, "no private room or removed room has the ID") {
		t.Errorf("wiping the wiped room = %d %q, want it unknown", code, stderr)
	}
	if code, _, stderr := runCommand(t, env(vars), "room", "wipe"); code != 2 || stderr == "" {
		t.Errorf("room wipe without an ID = %d %q, want a usage failure", code, stderr)
	}
}

package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kisshot/falky/server/internal/admin"
	"github.com/kisshot/falky/server/internal/platform"
	"github.com/kisshot/falky/server/internal/rooms"
)

func TestRoomCommandsRemoveRestoreAndListRemovedRoomsOfBothKinds(t *testing.T) {
	dir := t.TempDir()
	vars := map[string]string{
		platform.EnvDBPath: filepath.Join(dir, "falky.db"), platform.EnvAdminSocket: filepath.Join(dir, "admin.sock"),
		platform.EnvPublicOrigin: "https://falky.example", platform.EnvRoomRestoreDays: "3",
	}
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
			{"INSERT INTO rooms(id,name,created_at) VALUES(?,'private '||?,?)", []any{club, club, now.UTC().Format(time.RFC3339Nano)}},
			{"INSERT INTO private_rooms(room_id,name,creator_id,link_secret,link_hash,created_at,last_used_at) VALUES(?,'Book club',?,'room-secret',?,?,?)", []any{club, alice, linkHash[:], now.Unix(), now.Unix()}},
			{"INSERT INTO room_access(identity_id,room_id,granted_at) VALUES(?,?,?)", []any{alice, club, now.Unix()}},
		} {
			if _, err := tx.ExecContext(t.Context(), s.query, s.args...); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ok := func(args ...string) string {
		t.Helper()
		code, out, stderr := runCommand(t, env(vars), args...)
		if code != 0 || stderr != "" {
			t.Fatalf("%s = %d %q %q", strings.Join(args, " "), code, out, stderr)
		}
		return out
	}
	fails := func(want string, args ...string) {
		t.Helper()
		if code, _, stderr := runCommand(t, env(vars), args...); code != 1 || !strings.Contains(stderr, want) {
			t.Errorf("%s = %d %q, want a failure saying %q", strings.Join(args, " "), code, stderr, want)
		}
	}
	removed := func() admin.RemovedRooms {
		t.Helper()
		var list admin.RemovedRooms
		if err := json.Unmarshal([]byte(ok("room", "list-removed")), &list); err != nil {
			t.Fatal(err)
		}
		return list
	}

	games := strings.TrimSpace(ok("room", "create", "Games"))
	if out := ok("room", "remove", games); out != "" {
		t.Errorf("room remove printed %q", out)
	}
	fails("no room that is not removed has the ID", "room", "remove", games)
	ok("room", "remove", club)
	list := removed()
	byID := map[string]rooms.RemovedRoom{}
	for _, r := range list.Rooms {
		byID[r.ID] = r
	}
	if list.RestoreDays != 3 || len(byID) != 2 {
		t.Fatalf("room list-removed = %+v, want Book club and Games and three restore days", list)
	}
	if r := byID[club]; !r.Private || r.Name != "Book club" || r.CreatorName != "Alice" || !r.WipesAt.Equal(r.RemovedAt.Add(3*24*time.Hour)) {
		t.Errorf("Book club listed as %+v", r)
	}
	if r := byID[games]; r.Private || r.Name != "Games" {
		t.Errorf("Games listed as %+v", r)
	}

	// The name is free at once; the old room comes back under another.
	ok("room", "create", "Games")
	fails("another room has this name", "room", "restore", games)
	if got := ok("room", "restore", games, "Old games"); got != "Old games\n" {
		t.Errorf("room restore under another name printed %q", got)
	}
	fails("restored under its own name", "room", "restore", club, "Other")
	if got := ok("room", "restore", club); got != "Book club\n" {
		t.Errorf("room restore of the private room printed %q", got)
	}
	fails("no removed room that can still be restored has the ID", "room", "restore", club)
	if list := removed(); len(list.Rooms) != 0 {
		t.Errorf("removed rooms after restoring both = %+v", list.Rooms)
	}

	// A removed ordinary room can be wiped, and is then gone for good.
	ok("room", "remove", games)
	ok("room", "wipe", games)
	fails("no removed room that can still be restored has the ID", "room", "restore", games)
	fails("no room that is not removed has the ID", "room", "remove", games)
	var left int
	if err := db.Read().QueryRowContext(t.Context(), "SELECT count(*) FROM rooms WHERE id=?", games).Scan(&left); err != nil || left != 0 {
		t.Errorf("rooms left with the wiped room's ID = %d, %v", left, err)
	}

	for want, n := range map[string]int{`"msg":"operator removed room"`: 3, `"msg":"operator restored room"`: 2} {
		if got := strings.Count(logs.String(), want); got != n {
			t.Errorf("logs have %d %s, want %d", got, want, n)
		}
	}
	if strings.Contains(logs.String(), "room-secret") {
		t.Error("logs reveal the room link")
	}
	for _, args := range [][]string{{"remove"}, {"restore"}, {"restore", club, "a", "b"}, {"list-removed", club}} {
		if code, _, stderr := runCommand(t, env(vars), append([]string{"room"}, args...)...); code != 2 || stderr == "" {
			t.Errorf("room %s = %d %q, want a usage failure", strings.Join(args, " "), code, stderr)
		}
	}
}

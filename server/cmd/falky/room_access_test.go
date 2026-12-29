package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kisshot/falky/server/internal/platform"
	"github.com/kisshot/falky/server/internal/rooms"
)

func TestRoomCommandsManageRoomAccessAndTheRoomLink(t *testing.T) {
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
	const alice, rita, club = "01JBX6Z8Q3M5W2K7R9T4V1C0DE", "01JBX9D6P4G8J0M2Q5S7V9XZAB", "01JBX7A2K9D4F6H8M0P3R5T7VW"
	now := time.Now()
	linkHash := sha256.Sum256([]byte("room-secret"))
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		for _, s := range []struct {
			query string
			args  []any
		}{
			{"INSERT INTO identities(id,name,created_at) VALUES(?,'Alice',?)", []any{alice, now.UTC().Format(time.RFC3339Nano)}},
			{"INSERT INTO accounts(identity_id,name_key,created_at) VALUES(?,'alice',?)", []any{alice, now.Unix()}},
			{"INSERT INTO identities(id,name,created_at) VALUES(?,'Rita',?)", []any{rita, now.UTC().Format(time.RFC3339Nano)}},
			{"INSERT INTO rooms(id,name,created_at) VALUES(?,'private '||?,?)", []any{club, club, now.UTC().Format(time.RFC3339Nano)}},
			{"INSERT INTO private_rooms(room_id,name,creator_id,link_secret,link_hash,created_at,last_used_at) VALUES(?,'Book club',?,'room-secret',?,?,?)", []any{club, alice, linkHash[:], now.Unix(), now.Unix()}},
			{"INSERT INTO room_access(identity_id,room_id,granted_at) VALUES(?,?,?)", []any{alice, club, now.Unix()}},
			{"INSERT INTO room_access(identity_id,room_id,granted_at) VALUES(?,?,?)", []any{rita, club, now.Unix() + 1}},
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
	access := func() (holders, blocked []string) {
		t.Helper()
		var a rooms.Access
		if err := json.Unmarshal([]byte(ok("room", "access", club)), &a); err != nil {
			t.Fatal(err)
		}
		for _, h := range a.Holders {
			s := h.Name + " " + string(h.Kind)
			if h.RoomCreator {
				s += " creator"
			}
			holders = append(holders, s)
		}
		for _, b := range a.Blocked {
			blocked = append(blocked, b.Name+" "+string(b.Kind))
		}
		return holders, blocked
	}

	if holders, blocked := access(); !slices.Equal(holders, []string{"Alice account creator", "Rita room_guest"}) || len(blocked) != 0 {
		t.Fatalf("room access = %q, blocked %q", holders, blocked)
	}
	if got := ok("room", "link", club); got != "https://falky.example/#room=room-secret\n" {
		t.Errorf("room link = %q", got)
	}

	if out := ok("room", "remove-access", club, rita); out != "" {
		t.Errorf("room remove-access printed %q", out)
	}
	if holders, blocked := access(); !slices.Equal(holders, []string{"Alice account creator"}) || !slices.Equal(blocked, []string{"Rita room_guest"}) {
		t.Errorf("room access after removal = %q, blocked %q", holders, blocked)
	}
	if code, _, stderr := runCommand(t, env(vars), "room", "remove-access", club, alice); code != 1 || !strings.Contains(stderr, "room creator") {
		t.Errorf("removing the room creator = %d %q", code, stderr)
	}
	ok("room", "allow-access", club, rita)
	if _, blocked := access(); len(blocked) != 0 {
		t.Errorf("blocked after allowing = %q, want none", blocked)
	}

	replaced := ok("room", "replace-link", club)
	if !strings.HasPrefix(replaced, "https://falky.example/#room=") || replaced == "https://falky.example/#room=room-secret\n" || ok("room", "link", club) != replaced {
		t.Errorf("room replace-link = %q, want a new link that room link then prints", replaced)
	}
	for _, want := range []string{`"msg":"room access removed"`, `"msg":"room access allowed again"`, `"msg":"room link replaced"`} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("logs lack %s", want)
		}
	}
	if secret := strings.TrimSpace(strings.TrimPrefix(replaced, "https://falky.example/#room=")); strings.Contains(logs.String(), secret) {
		t.Error("logs reveal the room link")
	}

	const missing = "01JBX8C4N2F6H8K0P3R5T7W9YZ"
	for _, args := range [][]string{{"access", missing}, {"link", missing}, {"replace-link", missing}, {"remove-access", missing, rita}, {"allow-access", missing, rita}} {
		if code, _, stderr := runCommand(t, env(vars), append([]string{"room"}, args...)...); code != 1 || !strings.Contains(stderr, "no private room has the ID") {
			t.Errorf("room %s of a missing room = %d %q", strings.Join(args, " "), code, stderr)
		}
	}
	for _, args := range [][]string{{"access"}, {"link"}, {"replace-link"}, {"remove-access", club}, {"allow-access", club}} {
		if code, _, stderr := runCommand(t, env(vars), append([]string{"room"}, args...)...); code != 2 || stderr == "" {
			t.Errorf("room %s = %d %q, want a usage failure", strings.Join(args, " "), code, stderr)
		}
	}
}

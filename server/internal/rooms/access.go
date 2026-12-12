package rooms

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/kisshot/falky/server/internal/identity"
)

// ErrIsCreator reports removing the room creator's own room access, which
// cannot be removed.
var ErrIsCreator = errors.New("the identity is the room creator")

// ErrNoAccess reports an identity that has no room access to a private room
// and is not blocked in it either.
var ErrNoAccess = errors.New("no room access to the room")

// Manager says who manages a private room's room link and room access, which
// decides whether they may. Build one with ByCreator or ByOverseer: the zero
// Manager, like a room creator without an identity, may manage no room.
type Manager struct {
	creatorID string
	overseer  bool
}

// ByCreator is the identity creatorID managing a private room through the
// public API: only its room creator may, and a room it may not see answers as
// Authorize does. An empty creatorID may manage no room.
func ByCreator(creatorID string) Manager {
	return Manager{creatorID: creatorID}
}

// ByOverseer is an overseer or the operator, who may manage any private room
// that is not removed and whose wipe has not begun. Callers check that the
// caller is one first.
func ByOverseer() Manager {
	return Manager{overseer: true}
}

// manage runs then when by may manage the room roomID, read through q, and
// fails as Link describes otherwise.
func (s *Service) manage(ctx context.Context, q identity.Querier, roomID string, by Manager, then func() error) error {
	switch {
	case by.overseer:
		if err := checkManaged(ctx, q, roomID); err != nil {
			return err
		}
		return then()
	case by.creatorID != "":
		return s.creatorOnly(ctx, q, roomID, by.creatorID, func(identity.Querier) error { return then() })
	default:
		return ErrNotFound
	}
}

// checkManaged fails with ErrNotFound unless the room roomID is a private room
// an overseer or the operator may manage, read through q: one that is not
// removed and whose wipe has not begun.
func checkManaged(ctx context.Context, q identity.Querier, roomID string) error {
	var ok bool
	if err := q.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM private_rooms WHERE room_id=?1 AND wiped_at IS NULL) AND NOT EXISTS(SELECT 1 FROM removed_rooms WHERE room_id=?1)", roomID).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	return nil
}

// Access is who has room access to a private room and who is blocked in it.
type Access struct {
	// Holders have room access, in the order they gained it.
	Holders []AccessHolder
	// Blocked are blocked, in the order they were blocked.
	Blocked []Block
}

// AccessHolder is an identity with room access to a private room.
type AccessHolder struct {
	identity.Profile
	GrantedAt time.Time
	// RoomCreator marks the room's room creator, whose room access cannot be
	// removed.
	RoomCreator bool
}

// Block is an identity whose room access to a private room was removed, which
// the room's link no longer admits.
type Block struct {
	identity.Profile
	BlockedAt time.Time
}

// Access returns who has room access to the private room roomID and who is
// blocked in it, to by, who may as Link describes. A block of an identity
// removed since is left out. It fails as Link does.
func (s *Service) Access(ctx context.Context, roomID string, by Manager) (Access, error) {
	var a Access
	err := s.readOnly(ctx, func(tx *sql.Tx) error {
		return s.manage(ctx, tx, roomID, by, func() error {
			var creator string
			if err := tx.QueryRowContext(ctx, "SELECT creator_id FROM private_rooms WHERE room_id=?", roomID).Scan(&creator); err != nil {
				return err
			}
			var err error
			a, err = s.access(ctx, tx, roomID, creator)
			return err
		})
	})
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrNotCreator) {
		return Access{}, err
	}
	if err != nil {
		return Access{}, fmt.Errorf("list room access: %w", err)
	}
	return a, nil
}

// OverseenRoom is a private room as overseers see it: its record, its room
// creator's name, and who has or is refused room access. Nothing of what is
// inside it.
type OverseenRoom struct {
	PrivateRoomInfo
	CreatorName string
	Access      Access
}

// Overseen returns every private room that is not removed and whose wipe has
// not begun, in the order they were created, as overseers see it.
func (s *Service) Overseen(ctx context.Context) ([]OverseenRoom, error) {
	list := []OverseenRoom{}
	err := s.readOnly(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, "SELECT room_id, name, creator_id, last_used_at FROM private_rooms WHERE wiped_at IS NULL AND room_id NOT IN (SELECT room_id FROM removed_rooms) ORDER BY room_id")
		if err != nil {
			return err
		}
		for rows.Next() {
			var info PrivateRoomInfo
			var lastUsed int64
			if err := rows.Scan(&info.ID, &info.Name, &info.CreatorID, &lastUsed); err != nil {
				_ = rows.Close()
				return err
			}
			r := s.private(info.ID, info.Name, info.CreatorID, lastUsed)
			info.LastUsed, info.WipesAt = r.LastUsed, r.WipesAt
			list = append(list, OverseenRoom{PrivateRoomInfo: info})
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for i, room := range list {
			creator, err := identity.Profiles(ctx, tx, []string{room.CreatorID}, s.now())
			if err != nil {
				return err
			}
			list[i].CreatorName = creator[room.CreatorID].Name
			if list[i].Access, err = s.access(ctx, tx, room.ID, room.CreatorID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list private rooms: %w", err)
	}
	return list, nil
}

// access reads, within tx, who has room access to the private room roomID,
// whose room creator is creatorID, and who is blocked in it.
func (s *Service) access(ctx context.Context, tx *sql.Tx, roomID, creatorID string) (Access, error) {
	type row struct {
		id string
		at int64
	}
	read := func(query string) ([]row, error) {
		rows, err := tx.QueryContext(ctx, query, roomID)
		if err != nil {
			return nil, err
		}
		var out []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.id, &r.at); err != nil {
				_ = rows.Close()
				return nil, err
			}
			out = append(out, r)
		}
		return out, errors.Join(rows.Err(), rows.Close())
	}
	holders, err := read("SELECT identity_id, granted_at FROM room_access WHERE room_id=? ORDER BY granted_at, identity_id")
	if err != nil {
		return Access{}, err
	}
	blocked, err := read("SELECT identity_id, blocked_at FROM room_blocks WHERE room_id=? ORDER BY blocked_at, identity_id")
	if err != nil {
		return Access{}, err
	}
	ids := make([]string, 0, len(holders)+len(blocked))
	for _, r := range append(holders, blocked...) {
		ids = append(ids, r.id)
	}
	profiles, err := identity.Profiles(ctx, tx, ids, s.now())
	if err != nil {
		return Access{}, err
	}
	a := Access{Holders: []AccessHolder{}, Blocked: []Block{}}
	for _, r := range holders {
		if p, ok := profiles[r.id]; ok {
			a.Holders = append(a.Holders, AccessHolder{Profile: p, GrantedAt: time.Unix(r.at, 0).UTC(), RoomCreator: r.id == creatorID})
		}
	}
	for _, r := range blocked {
		if p, ok := profiles[r.id]; ok {
			a.Blocked = append(a.Blocked, Block{Profile: p, BlockedAt: time.Unix(r.at, 0).UTC()})
		}
	}
	return a, nil
}

// RemoveAccess ends the room access of the identity identityID to the private
// room roomID and blocks it, so the room link admits it no more until Allow.
// It reports whether room access ended: removing a blocked identity again
// changes nothing. by may as Link describes, and it fails as Link does, with
// ErrIsCreator for the room's room creator, or ErrNoAccess for an identity
// that neither has room access nor is blocked.
func (s *Service) RemoveAccess(ctx context.Context, roomID, identityID string, by Manager) (bool, error) {
	var ended bool
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		return s.manage(ctx, tx, roomID, by, func() error {
			var creator string
			if err := tx.QueryRowContext(ctx, "SELECT creator_id FROM private_rooms WHERE room_id=?", roomID).Scan(&creator); err != nil {
				return err
			}
			if identityID == creator {
				return ErrIsCreator
			}
			res, err := tx.ExecContext(ctx, "DELETE FROM room_access WHERE identity_id=? AND room_id=?", identityID, roomID)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			ended = n == 1
			res, err = tx.ExecContext(ctx, `INSERT INTO room_blocks (room_id, identity_id, blocked_at) VALUES (?, ?, ?)
				ON CONFLICT (room_id, identity_id) DO NOTHING`, roomID, identityID, s.now().Unix())
			if err != nil {
				return err
			}
			if n, err = res.RowsAffected(); err != nil {
				return err
			}
			if !ended && n == 1 {
				return ErrNoAccess
			}
			return nil
		})
	})
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrNotCreator) || errors.Is(err, ErrIsCreator) || errors.Is(err, ErrNoAccess) {
		return false, err
	}
	if err != nil {
		return false, fmt.Errorf("remove room access: %w", err)
	}
	return ended, nil
}

// Allow ends the block of the identity identityID in the private room roomID,
// so the room link admits it again; it does not give room access back. It
// reports whether a block ended: allowing an identity that is not blocked
// changes nothing. by may as Link describes, and it fails as Link does.
func (s *Service) Allow(ctx context.Context, roomID, identityID string, by Manager) (bool, error) {
	var allowed bool
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		return s.manage(ctx, tx, roomID, by, func() error {
			res, err := tx.ExecContext(ctx, "DELETE FROM room_blocks WHERE room_id=? AND identity_id=?", roomID, identityID)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			allowed = n == 1
			return err
		})
	})
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrNotCreator) {
		return false, err
	}
	if err != nil {
		return false, fmt.Errorf("allow room access: %w", err)
	}
	return allowed, nil
}

// TakeAccess gives the overseer overseerID room access to the private room
// roomID, which an overseer may manage as Link describes, and returns the room
// as the overseer sees it and whether the room access is new. A block never
// binds an overseer: taking room access ends the overseer's own block in the
// room. It fails with ErrNotFound as Link does.
func (s *Service) TakeAccess(ctx context.Context, roomID, overseerID string) (Room, bool, error) {
	var gained bool
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		return s.manage(ctx, tx, roomID, ByOverseer(), func() error {
			if _, err := tx.ExecContext(ctx, "DELETE FROM room_blocks WHERE room_id=? AND identity_id=?", roomID, overseerID); err != nil {
				return err
			}
			res, err := tx.ExecContext(ctx, `INSERT INTO room_access (identity_id, room_id, granted_at) VALUES (?, ?, ?)
				ON CONFLICT (identity_id, room_id) DO NOTHING`, overseerID, roomID, s.now().Unix())
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			gained = n == 1
			return err
		})
	})
	if errors.Is(err, ErrNotFound) {
		return Room{}, false, err
	}
	if err != nil {
		return Room{}, false, fmt.Errorf("take room access: %w", err)
	}
	r, err := s.Get(ctx, roomID, overseerID)
	return r, gained, err
}

// readOnly runs read in a read-only transaction, so what it reads is
// consistent.
func (s *Service) readOnly(ctx context.Context, read func(*sql.Tx) error) error {
	tx, err := s.db.Read().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	return read(tx)
}

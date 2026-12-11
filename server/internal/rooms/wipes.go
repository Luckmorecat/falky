package rooms

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/kisshot/falky/server/internal/identity"
)

// ErrNotDue reports a private room used within the idle period, which going
// unused does not wipe yet.
var ErrNotDue = errors.New("private room used within the idle period")

// ErrNotWiping reports a room whose wipe has not begun, whose content must
// stay.
var ErrNotWiping = errors.New("the room's wipe has not begun")

// ErrWipeUnfinished reports a wipe that began, so the room is gone for
// everyone, but whose content is not all removed yet. Wiping the room again
// finishes it.
var ErrWipeUnfinished = errors.New("the room is wiped, but not all of its content is removed yet")

// Wiper says who wipes a private room, which decides whether it may. The zero
// Wiper is the operator, who may wipe any private room.
type Wiper struct {
	// CreatorID, when set, is the identity wiping the room through the public
	// API: only its room creator may, and a room it may not see answers as
	// Authorize does.
	CreatorID string
	// Idle wipes the room only if it has gone unused for the idle period.
	Idle bool
}

// Wipe is what beginning a wipe did.
type Wipe struct {
	// Began reports that this call began the wipe; it is false when an
	// earlier call had, and only the room's content is left to remove.
	Began bool
	// Holders are the identities whose room access the wipe ended.
	Holders []string
	// Removed are the room guests the wipe removed, holders or not: those
	// left with no room access and no content outside rooms being wiped.
	Removed []string
}

// GuestRemover removes, within tx, the room guests whom the wipe leaves with
// nothing of theirs, among holders and among those the remover knows to have
// content in the room, and returns the ones it removed. It runs once the
// room's wipe has begun, so Wiping lists the room.
type GuestRemover func(ctx context.Context, tx *sql.Tx, holders []string) ([]string, error)

// BeginWipe begins wiping the private room roomID, if by may. In one
// transaction its room access ends, its room link stops admitting anyone, and
// removeGuests runs with the identities that had room access. From then on the
// room is gone for everyone: Authorize answers ErrNotFound and its link
// ErrInvalidLink. Its content stays until FinishWipe, which runs in the
// transaction that removes it. Beginning a wipe that has begun changes
// nothing.
//
// It fails with ErrNotFound for a room that is not a private room, or one
// by.CreatorID may not see; ErrNotCreator; or ErrNotDue.
func (s *Service) BeginWipe(ctx context.Context, roomID string, by Wiper, removeGuests GuestRemover) (Wipe, error) {
	var w Wipe
	now := s.now()
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		if by.CreatorID != "" {
			if err := s.creatorOnly(ctx, tx, roomID, by.CreatorID, func(identity.Querier) error { return nil }); err != nil {
				return err
			}
		}
		var lastUsed int64
		var wipedAt sql.NullInt64
		err := tx.QueryRowContext(ctx, "SELECT last_used_at, wiped_at FROM private_rooms WHERE room_id=?", roomID).Scan(&lastUsed, &wipedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil || wipedAt.Valid {
			return err
		}
		if by.Idle && !s.due(lastUsed, now) {
			return ErrNotDue
		}
		holders, err := accessHolders(ctx, tx, roomID)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE private_rooms SET wiped_at=max(created_at, ?) WHERE room_id=?", now.Unix(), roomID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM room_access WHERE room_id=?", roomID); err != nil {
			return err
		}
		removed, err := removeGuests(ctx, tx, holders)
		if err != nil {
			return err
		}
		w = Wipe{Began: true, Holders: holders, Removed: removed}
		return nil
	})
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrNotCreator) || errors.Is(err, ErrNotDue) {
		return Wipe{}, err
	}
	if err != nil {
		return Wipe{}, fmt.Errorf("begin wiping room: %w", err)
	}
	return w, nil
}

// CheckWiping fails with ErrNotWiping, read through q, unless the wipe of the
// private room roomID has begun.
func CheckWiping(ctx context.Context, q identity.Querier, roomID string) error {
	var wiping bool
	err := q.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM private_rooms WHERE room_id=? AND wiped_at IS NOT NULL)", roomID).Scan(&wiping)
	if err != nil {
		return err
	}
	if !wiping {
		return ErrNotWiping
	}
	return nil
}

// Wiping returns, within tx, the private rooms whose wipe has begun and not
// finished. Their content is going, so it keeps no one.
func Wiping(ctx context.Context, tx *sql.Tx) ([]string, error) {
	rows, err := tx.QueryContext(ctx, "SELECT room_id FROM private_rooms WHERE wiped_at IS NOT NULL ORDER BY room_id")
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, errors.Join(rows.Err(), rows.Close())
}

// FinishWipe removes, within tx, what is left of the private room roomID once
// everything else that refers to it is gone: its blocks, its private room row
// and the room itself. It fails with ErrNotWiping unless the room's wipe has begun.
func FinishWipe(ctx context.Context, tx *sql.Tx, roomID string) error {
	if err := CheckWiping(ctx, tx, roomID); err != nil {
		return err
	}
	for _, query := range []string{
		"DELETE FROM room_access WHERE room_id=?",
		"DELETE FROM room_blocks WHERE room_id=?",
		"DELETE FROM private_rooms WHERE room_id=?",
		"DELETE FROM rooms WHERE id=?",
	} {
		if _, err := tx.ExecContext(ctx, query, roomID); err != nil {
			return err
		}
	}
	return nil
}

// Due returns the private rooms a recurring pass wipes: idle ones, unused for
// the idle period, and unfinished ones, whose wipe began but stopped part-way.
func (s *Service) Due(ctx context.Context) (idle, unfinished []string, err error) {
	rows, err := s.db.Read().QueryContext(ctx, "SELECT room_id, last_used_at, wiped_at IS NOT NULL FROM private_rooms ORDER BY room_id")
	if err != nil {
		return nil, nil, fmt.Errorf("list rooms to wipe: %w", err)
	}
	defer func() { _ = rows.Close() }()
	now := s.now()
	for rows.Next() {
		var id string
		var lastUsed int64
		var wiping bool
		if err := rows.Scan(&id, &lastUsed, &wiping); err != nil {
			return nil, nil, fmt.Errorf("list rooms to wipe: %w", err)
		}
		switch {
		case wiping:
			unfinished = append(unfinished, id)
		case s.due(lastUsed, now):
			idle = append(idle, id)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("list rooms to wipe: %w", err)
	}
	return idle, unfinished, nil
}

// due reports whether a private room last used at lastUsed, in Unix seconds,
// has gone unused for the idle period at now. Without an idle period no room
// is due.
func (s *Service) due(lastUsed int64, now time.Time) bool {
	return s.idle > 0 && !time.Unix(lastUsed, 0).Add(s.idle).After(now)
}

// Use records, within tx, that the room roomID is used at at, as posting a
// message in it does: a private room's last use moves to at unless it is
// later already. It fails with ErrNotFound for a private room whose wipe has
// begun, in which nothing may be posted any more, and for a room that no
// longer exists, as one whose wipe finished after the poster was authorized.
func Use(ctx context.Context, tx *sql.Tx, roomID string, at time.Time) error {
	var private, wiping, exists bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM private_rooms WHERE room_id=?1),
		EXISTS(SELECT 1 FROM private_rooms WHERE room_id=?1 AND wiped_at IS NOT NULL),
		EXISTS(SELECT 1 FROM rooms WHERE id=?1)`, roomID).Scan(&private, &wiping, &exists)
	switch {
	case err != nil:
		return err
	case !exists || wiping:
		return ErrNotFound
	case !private:
		return nil
	}
	return markUsed(ctx, tx, roomID, at)
}

// markUsed moves, within tx, the last use of the private room roomID to at
// unless it is later already or the room's wipe has begun.
func markUsed(ctx context.Context, tx *sql.Tx, roomID string, at time.Time) error {
	_, err := tx.ExecContext(ctx, "UPDATE private_rooms SET last_used_at=max(last_used_at, ?) WHERE room_id=? AND wiped_at IS NULL", at.Unix(), roomID)
	return err
}

// MarkUsed records that each of the rooms roomIDs is used now, as having
// someone in its voice does. Ordinary rooms and rooms being wiped are left as
// they are.
func (s *Service) MarkUsed(ctx context.Context, roomIDs []string) error {
	if len(roomIDs) == 0 {
		return nil
	}
	now := s.now()
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		for _, id := range roomIDs {
			if err := markUsed(ctx, tx, id, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("mark rooms used: %w", err)
	}
	return nil
}

// IsPrivate reports, within tx, whether the room roomID is a private room.
func IsPrivate(ctx context.Context, tx *sql.Tx, roomID string) (bool, error) {
	var private bool
	err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM private_rooms WHERE room_id=?)", roomID).Scan(&private)
	return private, err
}

// PrivateRoomInfo is a private room's record: its room creator, its last use
// and the state of its wipe.
type PrivateRoomInfo struct {
	ID   string
	Name string
	// CreatorID is the room creator's identity.
	CreatorID string
	// LastUsed is when the room was last used, and WipesAt when it is wiped
	// if it stays unused; zero when private rooms are never wiped for going
	// unused.
	LastUsed time.Time
	WipesAt  time.Time
	// Wiping reports a wipe that began but has not removed all of the room's
	// content yet.
	Wiping bool
}

// PrivateRooms returns every private room, in the order they were created.
func (s *Service) PrivateRooms(ctx context.Context) ([]PrivateRoomInfo, error) {
	rows, err := s.db.Read().QueryContext(ctx, "SELECT room_id, name, creator_id, last_used_at, wiped_at IS NOT NULL FROM private_rooms ORDER BY room_id")
	if err != nil {
		return nil, fmt.Errorf("list private rooms: %w", err)
	}
	defer func() { _ = rows.Close() }()
	list := []PrivateRoomInfo{}
	for rows.Next() {
		var info PrivateRoomInfo
		var lastUsed int64
		if err := rows.Scan(&info.ID, &info.Name, &info.CreatorID, &lastUsed, &info.Wiping); err != nil {
			return nil, fmt.Errorf("list private rooms: %w", err)
		}
		r := s.private(info.ID, info.Name, info.CreatorID, lastUsed)
		info.LastUsed, info.WipesAt = r.LastUsed, r.WipesAt
		list = append(list, info)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list private rooms: %w", err)
	}
	return list, nil
}

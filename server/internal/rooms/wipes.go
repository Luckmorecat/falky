package rooms

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/kisshot/falky/server/internal/identity"
)

// ErrNotDue reports a room an idle or expired wipe does not wipe yet: a
// private room used within the idle period, or a removed room within its
// restore period.
var ErrNotDue = errors.New("the room is not due to be wiped")

// ErrNotWiping reports a room whose wipe has not begun, whose content must
// stay.
var ErrNotWiping = errors.New("the room's wipe has not begun")

// ErrWipeUnfinished reports a wipe that began, so the room is gone for
// everyone, but whose content is not all removed yet. Wiping the room again
// finishes it.
var ErrWipeUnfinished = errors.New("the room is wiped, but not all of its content is removed yet")

// Wiper says who or what wipes a room, which decides whether it may. Build
// one with WipeByCreator, WipeByOperator, WipeIdle or WipeExpired: the zero
// Wiper, like a room creator without an identity, may wipe no room.
type Wiper struct {
	creatorID string
	operator  bool
	idle      bool
	expired   bool
}

// WipeByCreator is the identity creatorID wiping a private room through the
// public API: only its room creator may, and a room it may not see, a removed
// one included, answers as Authorize does. An empty creatorID may wipe no room.
func WipeByCreator(creatorID string) Wiper {
	return Wiper{creatorID: creatorID}
}

// WipeByOperator is the operator, who may wipe any private room and any
// removed room, cutting its restore period short.
func WipeByOperator() Wiper {
	return Wiper{operator: true}
}

// WipeIdle wipes a private room that is not removed only if it has gone
// unused for the idle period.
func WipeIdle() Wiper {
	return Wiper{idle: true}
}

// WipeExpired wipes a removed room only once its restore period has passed.
func WipeExpired() Wiper {
	return Wiper{expired: true}
}

// ByCreator reports whether w is a room creator's wipe.
func (w Wiper) ByCreator() bool { return w.creatorID != "" }

// Idle reports whether w wipes only a room gone unused for the idle period.
func (w Wiper) Idle() bool { return w.idle }

// Expired reports whether w wipes only a removed room whose restore period has
// passed.
func (w Wiper) Expired() bool { return w.expired }

// Wipe is what beginning a wipe did.
type Wipe struct {
	// Began reports that this call began the wipe; it is false when an
	// earlier call had, and only the room's content is left to remove.
	Began bool
	// Private reports that the room is a private room.
	Private bool
	// Holders are the identities whose room access the wipe ended. A removed
	// room has none: its holders were told when it was removed.
	Holders []string
	// Removed are the room guests the wipe removed, holders or not: those
	// left with no room access and no content outside rooms being wiped. A
	// room guest blocked from the room is among them.
	Removed []string
}

// GuestRemover removes, within tx, the room guests whom the wipe leaves with
// nothing of theirs, among known, the room's access holders and the
// identities blocked from it, and among those the remover knows to have
// content in the room, and returns the ones it removed. It runs once the
// room's wipe has begun, so Wiping lists the room.
type GuestRemover func(ctx context.Context, tx *sql.Tx, known []string) ([]string, error)

// BeginWipe begins wiping the room roomID, a private room or a removed room,
// if by may. In one transaction its room access ends, its room link stops
// admitting anyone, and removeGuests runs with the identities that had room
// access. From then on the room is gone for everyone: Authorize answers
// ErrNotFound and its link ErrInvalidLink, and it can no longer be restored.
// Its content stays until FinishWipe, which runs in the transaction that
// removes it. Beginning a wipe that has begun changes nothing.
//
// It fails with ErrNotFound for a room that is neither a private room nor
// removed, one the room creator by may not see, and every room for the zero
// Wiper; ErrNotCreator; or ErrNotDue for an idle wipe of a room used within
// the idle period or removed, and an expired wipe of a room that is not
// removed or whose restore period has not passed.
func (s *Service) BeginWipe(ctx context.Context, roomID string, by Wiper, removeGuests GuestRemover) (Wipe, error) {
	var w Wipe
	now := s.now()
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		switch {
		case by.creatorID != "":
			if err := s.creatorOnly(ctx, tx, roomID, by.creatorID, func(identity.Querier) error { return nil }); err != nil {
				return err
			}
		case !by.operator && !by.idle && !by.expired:
			return ErrNotFound
		}
		var private, removed, wiping bool
		var lastUsed, removedAt int64
		err := tx.QueryRowContext(ctx, `SELECT p.room_id IS NOT NULL, coalesce(p.last_used_at, 0), d.room_id IS NOT NULL, coalesce(d.removed_at, 0),
				p.wiped_at IS NOT NULL OR d.wiped_at IS NOT NULL
			FROM rooms r LEFT JOIN private_rooms p ON p.room_id = r.id LEFT JOIN removed_rooms d ON d.room_id = r.id
			WHERE r.id = ?`, roomID).Scan(&private, &lastUsed, &removed, &removedAt, &wiping)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return ErrNotFound
		case err != nil:
			return err
		case !private && !removed:
			return ErrNotFound
		case wiping:
			return nil
		case by.idle && (removed || !s.due(lastUsed, now)),
			by.expired && (!removed || !s.expired(removedAt, now)):
			return ErrNotDue
		}
		holders, err := accessHolders(ctx, tx, roomID)
		if err != nil {
			return err
		}
		if private {
			_, err = tx.ExecContext(ctx, "UPDATE private_rooms SET wiped_at=max(created_at, ?) WHERE room_id=?", now.Unix(), roomID)
		} else {
			_, err = tx.ExecContext(ctx, "UPDATE removed_rooms SET wiped_at=max(removed_at, ?) WHERE room_id=?", now.Unix(), roomID)
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM room_access WHERE room_id=?", roomID); err != nil {
			return err
		}
		blocked, err := blockedFrom(ctx, tx, roomID)
		if err != nil {
			return err
		}
		gone, err := removeGuests(ctx, tx, slices.Concat(holders, blocked))
		if err != nil {
			return err
		}
		w = Wipe{Began: true, Private: private, Removed: gone}
		if !removed {
			w.Holders = holders
		}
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
// room roomID has begun.
func CheckWiping(ctx context.Context, q identity.Querier, roomID string) error {
	var wiping bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM private_rooms WHERE room_id=?1 AND wiped_at IS NOT NULL)
		OR EXISTS(SELECT 1 FROM removed_rooms WHERE room_id=?1 AND wiped_at IS NOT NULL)`, roomID).Scan(&wiping)
	if err != nil {
		return err
	}
	if !wiping {
		return ErrNotWiping
	}
	return nil
}

// Wiping returns, within tx, the rooms whose wipe has begun and not finished.
// Their content is going, so it keeps no one.
func Wiping(ctx context.Context, tx *sql.Tx) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT room_id FROM private_rooms WHERE wiped_at IS NOT NULL
		UNION SELECT room_id FROM removed_rooms WHERE wiped_at IS NOT NULL ORDER BY 1`)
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

// FinishWipe removes, within tx, what is left of the room roomID once
// everything else that refers to it is gone: its blocks, its private room and
// removed room rows, and the room itself. It fails with ErrNotWiping unless
// the room's wipe has begun.
func FinishWipe(ctx context.Context, tx *sql.Tx, roomID string) error {
	if err := CheckWiping(ctx, tx, roomID); err != nil {
		return err
	}
	for _, query := range []string{
		"DELETE FROM room_access WHERE room_id=?",
		"DELETE FROM room_blocks WHERE room_id=?",
		"DELETE FROM private_rooms WHERE room_id=?",
		"DELETE FROM removed_rooms WHERE room_id=?",
		"DELETE FROM rooms WHERE id=?",
	} {
		if _, err := tx.ExecContext(ctx, query, roomID); err != nil {
			return err
		}
	}
	return nil
}

// Due returns the rooms a recurring pass wipes: idle ones, private rooms that
// are not removed and have gone unused for the idle period; expired ones,
// removed rooms whose restore period has passed; and unfinished ones, whose
// wipe began but stopped part-way.
func (s *Service) Due(ctx context.Context) (idle, expired, unfinished []string, err error) {
	rows, err := s.db.Read().QueryContext(ctx, `SELECT r.id, p.room_id IS NOT NULL, coalesce(p.last_used_at, 0), d.room_id IS NOT NULL, coalesce(d.removed_at, 0),
			p.wiped_at IS NOT NULL OR d.wiped_at IS NOT NULL
		FROM rooms r LEFT JOIN private_rooms p ON p.room_id = r.id LEFT JOIN removed_rooms d ON d.room_id = r.id
		WHERE p.room_id IS NOT NULL OR d.room_id IS NOT NULL
		ORDER BY r.id`)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("list rooms to wipe: %w", err)
	}
	defer func() { _ = rows.Close() }()
	now := s.now()
	for rows.Next() {
		var id string
		var private, removed, wiping bool
		var lastUsed, removedAt int64
		if err := rows.Scan(&id, &private, &lastUsed, &removed, &removedAt, &wiping); err != nil {
			return nil, nil, nil, fmt.Errorf("list rooms to wipe: %w", err)
		}
		switch {
		case wiping:
			unfinished = append(unfinished, id)
		case removed:
			if s.expired(removedAt, now) {
				expired = append(expired, id)
			}
		case private && s.due(lastUsed, now):
			idle = append(idle, id)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, nil, fmt.Errorf("list rooms to wipe: %w", err)
	}
	return idle, expired, unfinished, nil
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
// begun, in which nothing may be posted any more, for a removed room, which
// was removed after the poster was authorized, and for a room that no longer
// exists, as one whose wipe finished after the poster was authorized.
func Use(ctx context.Context, tx *sql.Tx, roomID string, at time.Time) error {
	var private, gone, exists bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM private_rooms WHERE room_id=?1),
		EXISTS(SELECT 1 FROM private_rooms WHERE room_id=?1 AND wiped_at IS NOT NULL) OR EXISTS(SELECT 1 FROM removed_rooms WHERE room_id=?1),
		EXISTS(SELECT 1 FROM rooms WHERE id=?1)`, roomID).Scan(&private, &gone, &exists)
	switch {
	case err != nil:
		return err
	case !exists || gone:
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

// PrivateRooms returns every private room, in the order they were created,
// but removed ones whose wipe has not begun: ListRemoved lists those.
func (s *Service) PrivateRooms(ctx context.Context) ([]PrivateRoomInfo, error) {
	rows, err := s.db.Read().QueryContext(ctx, `SELECT room_id, name, creator_id, last_used_at, wiped_at IS NOT NULL FROM private_rooms
		WHERE wiped_at IS NOT NULL OR room_id NOT IN (SELECT room_id FROM removed_rooms)
		ORDER BY room_id`)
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

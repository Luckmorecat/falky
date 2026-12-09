package attachments

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"time"
)

// Queryer is shared by a read pool, a read transaction and chat's write transaction.
type Queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func (s *Store) ForMessages(ctx context.Context, q Queryer, ids []string) (map[string][]Metadata, error) {
	out := map[string][]Metadata{}
	if len(ids) == 0 {
		return out, nil
	}
	args := make([]any, len(ids))
	marks := make([]string, len(ids))
	for i, id := range ids {
		args[i] = id
		marks[i] = "?"
	}
	rows, err := q.QueryContext(ctx, `SELECT `+columns+` FROM attachments WHERE message_id IN (`+strings.Join(marks, ",")+`) ORDER BY message_id,position`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		r, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out[r.message.String] = append(out[r.message.String], r.Metadata)
	}
	return out, rows.Err()
}

// Consume runs only within the caller's write transaction, under LockPost.
// It validates every draft and quota feasibility before changing any victim.
func (s *Store) Consume(ctx context.Context, tx *sql.Tx, owner, room, message string, ids []string) ([]Metadata, []Expiry, error) {
	if len(ids) > MaxAttachments {
		return nil, nil, ErrInvalidAttachments
	}
	out := make([]Metadata, 0, len(ids))
	seen := map[string]bool{}
	var total int64
	for _, id := range ids {
		if seen[id] {
			return nil, nil, ErrInvalidAttachments
		}
		seen[id] = true
		r, err := scan(tx.QueryRowContext(ctx, `SELECT `+columns+` FROM attachments WHERE id=?`, id))
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, ErrInvalidAttachments
		}
		if err != nil {
			return nil, nil, err
		}
		if r.owner != owner || r.RoomID != room || r.state != "ready" || !r.ExpiresAt.After(s.now()) {
			return nil, nil, ErrInvalidAttachments
		}
		info, err := os.Stat(s.path(id, ".data"))
		if err != nil || !info.Mode().IsRegular() || info.Size() != r.Size {
			return nil, nil, ErrInvalidAttachments
		}
		total += r.Size
		r.Availability = "posted"
		r.ExpiresAt = time.Time{}
		out = append(out, r.Metadata)
	}
	if total > s.limits.PostedBytes {
		return nil, nil, ErrQuota
	}
	capped := false
	if s.roomQuota > 0 && len(ids) > 0 {
		var err error
		if capped, err = s.private(ctx, tx, room); err != nil {
			return nil, nil, err
		}
		if capped && total > s.roomQuota {
			return nil, nil, ErrQuota
		}
	}
	if len(ids) == 0 {
		return out, nil, nil
	}
	var debt bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM attachments WHERE (cleanup=1 AND allocation='posted') OR (state='posted' AND allocation='staging'))`).Scan(&debt); err != nil {
		return nil, nil, err
	}
	if debt {
		return nil, nil, ErrCleanupPending
	}
	var used int64
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(sum(reserved),0) FROM attachments WHERE allocation='posted'`).Scan(&used); err != nil {
		return nil, nil, err
	}
	var victims []record
	// A room with a quota of its own gives up its own oldest files first;
	// whatever they free also counts toward the server-wide quota.
	if capped {
		var roomUsed int64
		if err := tx.QueryRowContext(ctx, `SELECT coalesce(sum(reserved),0) FROM attachments WHERE room_id=? AND state='posted'`, room).Scan(&roomUsed); err != nil {
			return nil, nil, err
		}
		if roomUsed > s.roomQuota-total {
			var err error
			// Every posted file of the room together frees enough: no one
			// message may exceed the room's quota.
			if victims, _, err = oldestPosted(ctx, tx, `room_id=? AND state='posted'`, []any{room}, nil, roomUsed, s.roomQuota-total); err != nil {
				return nil, nil, err
			}
			for _, r := range victims {
				used -= r.reserved
			}
		}
	}
	if used > s.limits.PostedBytes-total {
		more, left, err := oldestPosted(ctx, tx, `state='posted'`, nil, victims, used, s.limits.PostedBytes-total)
		if err != nil {
			return nil, nil, err
		}
		if left > s.limits.PostedBytes-total {
			return nil, nil, ErrQuota
		}
		victims = append(victims, more...)
	}
	events := make([]Expiry, 0, len(victims))
	for _, r := range victims {
		if _, err := tx.ExecContext(ctx, `UPDATE attachments SET state='expired',cleanup=1 WHERE id=?`, r.ID); err != nil {
			return nil, nil, err
		}
		events = append(events, Expiry{RoomID: r.RoomID, IDs: []string{r.ID}})
	}
	for pos, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE attachments SET state='posted',expires_at=0,message_id=?,position=? WHERE id=?`, message, pos, id); err != nil {
			return nil, nil, err
		}
	}
	return out, events, nil
}

// oldestPosted picks, within tx, the posted files that where selects, oldest
// publication first and skipping those in chosen, until used, less what they
// free, is at most want. It returns them and what is left used.
func oldestPosted(ctx context.Context, tx *sql.Tx, where string, args []any, chosen []record, used, want int64) ([]record, int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT `+columns+` FROM attachments WHERE `+where+` ORDER BY message_id,position`, args...)
	if err != nil {
		return nil, 0, err
	}
	var victims []record
	for used > want && rows.Next() {
		r, err := scan(rows)
		if err != nil {
			_ = rows.Close()
			return nil, 0, err
		}
		if slices.ContainsFunc(chosen, func(c record) bool { return c.ID == r.ID }) {
			continue
		}
		victims = append(victims, r)
		used -= r.reserved
	}
	return victims, used, errors.Join(rows.Err(), rows.Close())
}

// OwnsOutside reports, within tx, whether owner owns an attachment in a room
// not among roomIDs that would outlast owner's identity: a posted file, or a
// draft being uploaded, ready to post or waiting for its files to go. A draft
// that expired or was cancelled and whose files are gone does not count. With
// no roomIDs, any such attachment counts.
func OwnsOutside(ctx context.Context, tx *sql.Tx, owner string, roomIDs []string) (bool, error) {
	excluded, err := json.Marshal(roomIDs)
	if err != nil {
		return false, err
	}
	var owns bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM attachments a WHERE a.owner_id=?
		AND NOT EXISTS(SELECT 1 FROM json_each(?) e WHERE e.value=a.room_id)
		AND (a.message_id IS NOT NULL OR a.state IN ('incoming','ready') OR a.cleanup=1))`, owner, string(excluded)).Scan(&owns)
	return owns, err
}

// OwnersIn returns, within tx, the identities that own an attachment in the
// room roomID, whatever its state.
func OwnersIn(ctx context.Context, tx *sql.Tx, roomID string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT owner_id FROM attachments WHERE room_id=? ORDER BY owner_id`, roomID)
	if err != nil {
		return nil, err
	}
	var owners []string
	for rows.Next() {
		var owner string
		if err := rows.Scan(&owner); err != nil {
			_ = rows.Close()
			return nil, err
		}
		owners = append(owners, owner)
	}
	return owners, errors.Join(rows.Err(), rows.Close())
}

package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// DeleteRoom removes, within tx, every message of the room roomID with its
// reactions, as wiping the room does. The attachments posted with them must
// be gone first. Replies only answer messages of their own room, so no other
// room's message refers to these. Message IDs still sort in commit order
// afterwards: a new ID only has to follow those of the messages that remain.
func DeleteRoom(ctx context.Context, tx *sql.Tx, roomID string) error {
	for _, query := range []string{
		"DELETE FROM message_reactions WHERE message_id IN (SELECT id FROM messages WHERE room_id = ?)",
		"DELETE FROM messages WHERE room_id = ?",
	} {
		if _, err := tx.ExecContext(ctx, query, roomID); err != nil {
			return err
		}
	}
	return nil
}

// AuthoredOutside reports, within tx, whether the identity identityID
// authored a message, deleted or not, in a room not among roomIDs. With no
// roomIDs, any message counts.
func AuthoredOutside(ctx context.Context, tx *sql.Tx, identityID string, roomIDs []string) (bool, error) {
	excluded, err := json.Marshal(roomIDs)
	if err != nil {
		return false, err
	}
	var authored bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM messages m WHERE m.author_id = ?
		AND NOT EXISTS(SELECT 1 FROM json_each(?) e WHERE e.value = m.room_id))`, identityID, string(excluded)).Scan(&authored)
	return authored, err
}

// AuthorsIn returns, within tx, the identities that authored a message,
// deleted or not, in the room roomID.
func AuthorsIn(ctx context.Context, tx *sql.Tx, roomID string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, "SELECT DISTINCT author_id FROM messages WHERE room_id = ? ORDER BY author_id", roomID)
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

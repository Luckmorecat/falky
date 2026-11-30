package identity

import (
	"context"
	"database/sql"
	"time"
)

const (
	// SignInHistoryWindow is how far back the history reaches.
	SignInHistoryWindow = 30 * 24 * time.Hour
	// SignInHistoryLimit is the most entries the history returns.
	SignInHistoryLimit = 20
)

// SignInHistoryEntry is one device sign-in request of an account, as its owner
// sees it. It carries no IP address, code, bearer or session evidence.
type SignInHistoryEntry struct {
	ID         string
	Type       string
	Outcome    string
	Device     Device
	CreatedAt  time.Time
	ApprovedAt *time.Time
	SignedInAt *time.Time
}

// SignInHistory lists the owner's recent link and QR sign-in requests, newest
// first. It reads only what retention keeps: consumed requests go with the
// sessions they created and ended ones are purged, so it never outlives them.
// A link request belongs to the link's account; a QR request to the account
// whose session approved it or that it signed in. Nothing ties a denied QR
// request to an account, so it is not listed.
func (s *Service) SignInHistory(ctx context.Context, token string) ([]SignInHistoryEntry, error) {
	var result []SignInHistoryEntry
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		owner, err := s.ownerSession(ctx, tx, token, false)
		if err != nil {
			return err
		}
		now := s.now().Unix()
		rows, err := tx.QueryContext(ctx, `SELECT r.id,r.type,r.state,r.requester_user_agent,r.created_at,r.expires_at,r.approved_at,r.consumed_at,r.ended_at
 FROM account_signin_requests r
 LEFT JOIN account_signin_links l ON l.id=r.link_id
 LEFT JOIN sessions approver ON approver.id=r.approved_by_session_id
 LEFT JOIN sessions created ON created.id=r.created_session_id
 WHERE r.created_at>? AND (l.identity_id=? OR approver.account_id=? OR created.account_id=?)
 ORDER BY r.created_at DESC,r.id DESC LIMIT ?`, now-int64(SignInHistoryWindow/time.Second), owner.Visitor.ID, owner.Visitor.ID, owner.Visitor.ID, SignInHistoryLimit)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		result = []SignInHistoryEntry{}
		for rows.Next() {
			var e SignInHistoryEntry
			var state, ua string
			var created, expires int64
			var approved, consumed, ended sql.NullInt64
			if err := rows.Scan(&e.ID, &e.Type, &state, &ua, &created, &expires, &approved, &consumed, &ended); err != nil {
				return err
			}
			e.Device = DescribeDevice(ua)
			e.CreatedAt = unixTime(created)
			if approved.Valid {
				e.ApprovedAt = ptr(unixTime(approved.Int64))
			}
			if consumed.Valid {
				e.SignedInAt = ptr(unixTime(consumed.Int64))
			}
			e.Outcome = signInOutcome(state, now, expires, approved.Valid, ended)
			result = append(result, e)
		}
		return rows.Err()
	})
	return result, err
}

// signInOutcome reduces a request's durable state to what its owner needs to
// know. Maintenance cancels requests that reach their deadline, so a request
// cancelled at or after it expired; one cancelled before it was withdrawn.
func signInOutcome(state string, now, expires int64, approved bool, ended sql.NullInt64) string {
	switch state {
	case "consumed":
		return "approved"
	case "denied":
		return "denied"
	case "cancelled":
		if ended.Valid && ended.Int64 >= expires {
			return "expired"
		}
		return "cancelled"
	}
	if now >= expires {
		return "expired"
	}
	if approved {
		return "approved"
	}
	return "pending"
}

package identity

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"
)

// ActivityResolution bounds how stale a session's last-active time may be. A
// session's activity is written at most once per resolution, so busy browsers
// do not turn every request into a database write.
const ActivityResolution = 5 * time.Minute

// ErrCurrentSession reports an attempt to end the asking session through the
// other-session operations; logout ends it.
var ErrCurrentSession = errors.New("the current session ends through logout")

// DeviceSession is one current session of an account, as its owner sees it.
type DeviceSession struct {
	ID           string
	Device       Device
	CreatedAt    time.Time
	LastActiveAt *time.Time
	ExpiresAt    time.Time
	Current      bool
}

// activity remembers when each session's activity was last written, so most
// requests skip the write entirely. Forgetting it only costs one write.
type activity struct {
	mu      sync.Mutex
	written map[string]time.Time
}

// TouchSession records that session made a request now. It writes at most once
// per ActivityResolution per session and is best effort: activity is display
// data, so a failed write never refuses the request.
func (s *Service) TouchSession(ctx context.Context, session Session) error {
	now := s.now()
	s.activity.mu.Lock()
	if s.activity.written == nil {
		s.activity.written = make(map[string]time.Time)
	}
	if last, ok := s.activity.written[session.ID]; ok && now.Sub(last) < ActivityResolution {
		s.activity.mu.Unlock()
		return nil
	}
	for id, at := range s.activity.written {
		if now.Sub(at) >= ActivityResolution {
			delete(s.activity.written, id)
		}
	}
	s.activity.written[session.ID] = now
	s.activity.mu.Unlock()
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE sessions SET last_active_at=? WHERE id=? AND (last_active_at IS NULL OR last_active_at<?)", now.Unix(), session.ID, now.Add(-ActivityResolution).Unix())
		return err
	})
}

// DeviceSessions lists the owner's current account sessions, newest first.
func (s *Service) DeviceSessions(ctx context.Context, token string) ([]DeviceSession, error) {
	var result []DeviceSession
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		owner, err := s.ownerSession(ctx, tx, token, false)
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, "SELECT t.id,t.user_agent,t.created_at,t.last_active_at,t.expires_at "+currentSessions+" AND t.account_id=? ORDER BY t.created_at DESC,t.id", s.now().Unix(), owner.Visitor.ID)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		result = []DeviceSession{}
		for rows.Next() {
			var d DeviceSession
			var ua string
			var created, expires int64
			var active sql.NullInt64
			if err := rows.Scan(&d.ID, &ua, &created, &active, &expires); err != nil {
				return err
			}
			d.Device = DescribeDevice(ua)
			d.CreatedAt, d.ExpiresAt = unixTime(created), unixTime(expires)
			if active.Valid {
				d.LastActiveAt = ptr(unixTime(active.Int64))
			}
			d.Current = d.ID == owner.ID
			result = append(result, d)
		}
		return rows.Err()
	})
	return result, err
}

// EndDeviceSession signs one other session of the owner's account out. It
// needs recent passkey proof; the caller enforces the returned effects.
func (s *Service) EndDeviceSession(ctx context.Context, token, sessionID string) (Effects, error) {
	var effects Effects
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		owner, err := s.ownerSession(ctx, tx, token, true)
		if err != nil {
			return err
		}
		if sessionID == owner.ID {
			return ErrCurrentSession
		}
		target, err := s.sessionByID(ctx, tx, sessionID)
		if errors.Is(err, ErrNoVisitor) {
			return ErrInvalidProof
		}
		if err != nil {
			return err
		}
		if target.Kind != Account || target.Visitor.ID != owner.Visitor.ID {
			return ErrInvalidProof
		}
		return s.revokeSession(ctx, tx, target, &effects)
	})
	if err != nil {
		return Effects{}, err
	}
	return effects, nil
}

// EndOtherDeviceSessions signs every session of the owner's account out except
// the asking one. It needs recent passkey proof; the caller enforces the
// returned effects.
func (s *Service) EndOtherDeviceSessions(ctx context.Context, token string) (Effects, error) {
	var effects Effects
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		owner, err := s.ownerSession(ctx, tx, token, true)
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, "SELECT t.id,t.generation,t.expires_at "+currentSessions+" AND t.account_id=? AND t.id<>?", s.now().Unix(), owner.Visitor.ID, owner.ID)
		if err != nil {
			return err
		}
		var others []Session
		for rows.Next() {
			target := Session{Visitor: owner.Visitor, Kind: Account}
			var expires int64
			if err := rows.Scan(&target.ID, &target.Generation, &expires); err != nil {
				_ = rows.Close()
				return err
			}
			target.ExpiresAt = unixTime(expires)
			others = append(others, target)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for _, target := range others {
			if err := s.revokeSession(ctx, tx, target, &effects); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return Effects{}, err
	}
	return effects, nil
}

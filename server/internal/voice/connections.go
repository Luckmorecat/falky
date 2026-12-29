package voice

import (
	"context"
	"errors"
	"sort"
	"time"
)

// ErrConnectionNotFound reports a connection that is not the identity's own or
// no longer admits anyone.
var ErrConnectionNotFound = errors.New("no such voice connection")

// Connection is one of an identity's voice connections, as its owner sees it.
type Connection struct {
	// ID is the grant and LiveKit transport identity.
	ID        string
	Room      string
	SessionID string
	UserAgent string
	// Since is when the connection was granted; zero for grants older than
	// that record.
	Since time.Time
	// Connected is false while the connection is absent but may still
	// reconnect within IdleGrace.
	Connected bool
}

// Connections lists the identity's grants that still admit a connection,
// oldest first.
func (s *Service) Connections(ctx context.Context, identityID string) ([]Connection, error) {
	grants, err := s.allGrants(ctx)
	if err != nil {
		return nil, err
	}
	now := s.now()
	result := []Connection{}
	s.mu.Lock()
	for _, g := range grants {
		if g.session.Visitor.ID != identityID || !g.admits(now) {
			continue
		}
		result = append(result, Connection{
			ID: g.transport, Room: g.room, SessionID: g.session.ID, UserAgent: g.userAgent,
			Since: g.createdAt, Connected: g.disconnectedSince.IsZero(),
		})
	}
	s.mu.Unlock()
	sort.SliceStable(result, func(i, j int) bool { return result[i].Since.Before(result[j].Since) })
	return result, nil
}

// admits reports whether the grant can still carry a connection. Callers hold mu.
func (g *voiceGrant) admits(now time.Time) bool {
	return !g.revoked && (g.disconnectedSince.IsZero() || now.Before(g.disconnectedSince.Add(IdleGrace)))
}

// FenceConnection revokes one of the identity's connections at once, as
// leaving and idle expiry would: it durably fences the grant and closes its
// signalling. Its caller holds the lifecycle gate, then runs CleanupGrants
// without it to remove the participant from LiveKit.
func (s *Service) FenceConnection(ctx context.Context, identityID, connectionID string) error {
	g, err := s.grant(ctx, connectionID)
	if err != nil {
		return err
	}
	if g == nil {
		return ErrConnectionNotFound
	}
	s.mu.Lock()
	mine := g.session.Visitor.ID == identityID && g.admits(s.now())
	s.mu.Unlock()
	if !mine {
		return ErrConnectionNotFound
	}
	if err := s.fence(ctx, g); err != nil {
		return err
	}
	s.closeGrant(ctx, g)
	return nil
}

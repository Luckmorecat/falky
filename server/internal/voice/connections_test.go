package voice_test

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/kisshot/falky/server/internal/identity"
	"github.com/kisshot/falky/server/internal/voice"
	"github.com/kisshot/falky/server/internal/voice/voicetest"
)

func TestConnectionsListOnlyTheIdentitysLiveGrantsWithTheirDevice(t *testing.T) {
	lk := voicetest.New()
	s, clock := idleService(t, lk)
	laptop := identity.Session{ID: "laptop", Visitor: bob, Kind: identity.Account}
	phone := identity.Session{ID: "phone", Visitor: bob, Kind: identity.Account}
	other := identity.Session{ID: "other", Visitor: identity.Visitor{ID: "01JBX6Y7P2L4V1J6Q8S3U0B9CD", Name: "Alice"}, Kind: identity.Guest}

	first, err := s.JoinSession(identity.WithUserAgent(t.Context(), "Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0"), laptop, roomA)
	if err != nil {
		t.Fatal(err)
	}
	started := clock.read()
	clock.advance(time.Minute)
	second, err := s.JoinSession(t.Context(), phone, roomB)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.JoinSession(t.Context(), other, roomA); err != nil {
		t.Fatal(err)
	}
	lk.AddParticipant(roomA, first.GrantID)
	if err := s.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}

	connections, err := s.Connections(t.Context(), bob.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(connections) != 2 {
		t.Fatalf("connections = %+v", connections)
	}
	got := connections[0]
	if got.ID != first.GrantID || got.Room != roomA || got.SessionID != "laptop" || !got.Since.Equal(started) || identity.DescribeDevice(got.UserAgent).Browser != "Firefox" {
		t.Fatalf("first = %+v", got)
	}
	if !got.Connected || connections[1].Connected {
		t.Fatalf("connected = %v / %v", got.Connected, connections[1].Connected)
	}
	if connections[1].ID != second.GrantID || connections[1].Room != roomB || connections[1].UserAgent != "" {
		t.Fatalf("second = %+v", connections[1])
	}

	// An unused grant stops counting once it can no longer admit anyone.
	clock.advance(voice.IdleGrace)
	if connections, err = s.Connections(t.Context(), bob.ID); err != nil || len(connections) != 1 || connections[0].ID != first.GrantID {
		t.Fatalf("after grace = %+v, %v", connections, err)
	}
}

func TestFenceConnectionRevokesOnlyTheOwnersChosenConnection(t *testing.T) {
	lk := voicetest.New()
	s, _ := idleService(t, lk)
	laptop := identity.Session{ID: "laptop", Visitor: bob, Kind: identity.Account}
	alice := identity.Session{ID: "alice", Visitor: identity.Visitor{ID: "01JBX6Y7P2L4V1J6Q8S3U0B9CD", Name: "Alice"}, Kind: identity.Guest}
	away, err := s.JoinSession(t.Context(), laptop, roomA)
	if err != nil {
		t.Fatal(err)
	}
	here, err := s.JoinSession(t.Context(), laptop, roomA)
	if err != nil {
		t.Fatal(err)
	}
	hers, err := s.JoinSession(t.Context(), alice, roomA)
	if err != nil {
		t.Fatal(err)
	}
	lk.AddParticipant(roomA, away.GrantID)
	lk.AddParticipant(roomA, here.GrantID)

	if err := s.FenceConnection(t.Context(), bob.ID, hers.GrantID); !errors.Is(err, voice.ErrConnectionNotFound) {
		t.Fatalf("fenced someone else's connection: %v", err)
	}
	if err := s.FenceConnection(t.Context(), bob.ID, "unknown"); !errors.Is(err, voice.ErrConnectionNotFound) {
		t.Fatalf("unknown connection = %v", err)
	}
	if err := s.FenceConnection(t.Context(), bob.ID, away.GrantID); err != nil {
		t.Fatal(err)
	}
	if status := leaseStatus(t, s, away.Token); status != http.StatusForbidden {
		t.Fatalf("fenced grant admission = %d", status)
	}
	if err := s.CleanupGrants(t.Context()); err != nil {
		t.Fatal(err)
	}
	removed := lk.Removed()
	if len(removed) != 1 || removed[0].Identity != away.GrantID {
		t.Fatalf("removed = %+v", removed)
	}
	connections, err := s.Connections(t.Context(), bob.ID)
	if err != nil || len(connections) != 1 || connections[0].ID != here.GrantID {
		t.Fatalf("remaining = %+v, %v", connections, err)
	}
	if err := s.FenceConnection(t.Context(), bob.ID, away.GrantID); !errors.Is(err, voice.ErrConnectionNotFound) {
		t.Fatalf("second disconnect = %v", err)
	}
	if status := leaseStatus(t, s, hers.Token); status == http.StatusForbidden {
		t.Fatal("another person's connection was refused")
	}
}

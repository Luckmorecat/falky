package rooms_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/kisshot/falky/server/internal/rooms"
)

// The zero Remover and the zero Wiper stand for no one, so they may do
// nothing: a caller that forgets to say who acts is refused.
func TestTheZeroRemoverAndWiperMayDoNothing(t *testing.T) {
	s := newService(t)
	lounge := create(t, s, "Lounge")
	if _, err := s.Remove(t.Context(), lounge.ID, rooms.Remover{}); !errors.Is(err, rooms.ErrNotFound) {
		t.Fatalf("Remove by the zero Remover = %v, want ErrNotFound", err)
	}
	if got := list(t, s); len(got) != 1 {
		t.Fatalf("rooms after a refused removal = %+v", got)
	}
	if _, err := s.Remove(t.Context(), lounge.ID, rooms.AdminRemover()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Restore(t.Context(), lounge.ID, "", rooms.Remover{}); !errors.Is(err, rooms.ErrNotFound) {
		t.Errorf("Restore by the zero Remover = %v, want ErrNotFound", err)
	}
	if got, err := s.ListRemoved(t.Context(), rooms.Remover{}); err != nil || len(got) != 0 {
		t.Errorf("ListRemoved by the zero Remover = %+v, %v; want nothing", got, err)
	}
	if got, err := s.ListRemoved(t.Context(), rooms.OverseerRemover()); err != nil || len(got) != 0 {
		t.Errorf("ListRemoved by an overseer = %+v, %v; want no ordinary room", got, err)
	}
	none := func(context.Context, *sql.Tx, []string) ([]string, error) { return nil, nil }
	if _, err := s.BeginWipe(t.Context(), lounge.ID, rooms.Wiper{}, none); !errors.Is(err, rooms.ErrNotFound) {
		t.Errorf("BeginWipe by the zero Wiper = %v, want ErrNotFound", err)
	}
	// An idle wipe never takes a removed room, and an expired wipe never one
	// still within its restore period or not removed at all.
	if _, err := s.BeginWipe(t.Context(), lounge.ID, rooms.WipeIdle(), none); !errors.Is(err, rooms.ErrNotDue) {
		t.Errorf("idle wipe of a removed room = %v, want ErrNotDue", err)
	}
	if _, err := s.BeginWipe(t.Context(), lounge.ID, rooms.WipeExpired(), none); !errors.Is(err, rooms.ErrNotDue) {
		t.Errorf("expired wipe of a removed room without a restore period = %v, want ErrNotDue", err)
	}
	kept := create(t, s, "Kept")
	if _, err := s.BeginWipe(t.Context(), kept.ID, rooms.WipeByOperator(), none); !errors.Is(err, rooms.ErrNotFound) {
		t.Errorf("wipe of an ordinary room that is not removed = %v, want ErrNotFound", err)
	}
	if got, err := s.ListRemoved(t.Context(), rooms.AdminRemover()); err != nil || len(got) != 1 || got[0].ID != lounge.ID || !got[0].WipesAt.IsZero() {
		t.Errorf("ListRemoved by an admin = %+v, %v; want the lounge, never wiped without a restore period", got, err)
	}
}

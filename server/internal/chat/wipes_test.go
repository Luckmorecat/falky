package chat_test

import (
	"database/sql"
	"testing"

	"github.com/kisshot/falky/server/internal/chat"
)

func TestOnlyAMessageInAnExcludedRoomDoesNotCount(t *testing.T) {
	f := newFixture(t)
	f.post(t, bob, f.lounge, "hello", "hello")
	for name, tc := range map[string]struct {
		author   string
		excluded []string
		want     bool
	}{
		"no list":                      {bob.ID, nil, true},
		"an empty list":                {bob.ID, []string{}, true},
		"another room excluded":        {bob.ID, []string{f.game.ID}, true},
		"the message's room":           {bob.ID, []string{f.lounge.ID}, false},
		"the message's room and more":  {bob.ID, []string{f.lounge.ID, f.game.ID}, false},
		"an identity with no messages": {ann.ID, nil, false},
	} {
		var got bool
		err := f.db.Write(t.Context(), func(tx *sql.Tx) error {
			var err error
			got, err = chat.AuthoredOutside(t.Context(), tx, tc.author, tc.excluded)
			return err
		})
		if err != nil || got != tc.want {
			t.Errorf("%s: AuthoredOutside = %v, %v; want %v", name, got, err, tc.want)
		}
	}
}

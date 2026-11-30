package identity

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"unicode/utf8"
)

// ErrInvalidPreferences reports a preference value outside its allowed set.
var ErrInvalidPreferences = errors.New("invalid preferences")

// Shortcut is one movable key: its KeyboardEvent.code and the label its cap shows.
type Shortcut struct {
	Code  string `json:"code"`
	Label string `json:"label"`
}

// PreferenceValues are the settings that follow a person to every device.
// Device-level settings, such as which microphone or camera to use, are not
// part of them. The JSON form is what the preferences table stores.
type PreferenceValues struct {
	Theme          string              `json:"theme"`
	Language       string              `json:"language"`
	OrbLight       string              `json:"orbLight"`
	LiveBackground bool                `json:"liveBackground"`
	FewerEffects   bool                `json:"fewerEffects"`
	Sounds         bool                `json:"sounds"`
	UISounds       bool                `json:"uiSounds"`
	KnockAlerts    bool                `json:"knockAlerts"`
	PushToTalk     bool                `json:"pushToTalk"`
	AwayMute       bool                `json:"awayMute"`
	AwayMinutes    string              `json:"awayMinutes"`
	Shortcuts      map[string]Shortcut `json:"shortcuts"`
}

// Preferences are an identity's stored values and their revision. Revision 0
// with nil Values means nothing has been saved.
type Preferences struct {
	Revision int64
	Values   *PreferenceValues
}

var (
	preferenceThemes    = []string{"dark", "light", "system"}
	preferenceLanguages = []string{"system", "uk", "en", "de", "es", "fr", "pl"}
	preferenceOrbLights = []string{"flat", "volume"}
	preferenceAwayTimes = []string{"5", "10", "30"}
	preferenceShortcuts = []string{"mute", "deafen", "camera", "pushToTalk", "leave"}
)

const shortcutTextLimit = 32

// Validate reports ErrInvalidPreferences unless every value is one the
// clients understand.
func (p PreferenceValues) Validate() error {
	if !slices.Contains(preferenceThemes, p.Theme) || !slices.Contains(preferenceLanguages, p.Language) ||
		!slices.Contains(preferenceOrbLights, p.OrbLight) || !slices.Contains(preferenceAwayTimes, p.AwayMinutes) {
		return ErrInvalidPreferences
	}
	if len(p.Shortcuts) != len(preferenceShortcuts) {
		return ErrInvalidPreferences
	}
	codes := make(map[string]bool, len(p.Shortcuts))
	for _, name := range preferenceShortcuts {
		k, ok := p.Shortcuts[name]
		if !ok || !shortcutText(k.Code) || !shortcutText(k.Label) || codes[k.Code] {
			return ErrInvalidPreferences
		}
		codes[k.Code] = true
	}
	return nil
}

func shortcutText(s string) bool {
	n := utf8.RuneCountInString(s)
	return utf8.ValidString(s) && n > 0 && n <= shortcutTextLimit
}

// Preferences returns the identity's stored preferences.
func (s *Service) Preferences(ctx context.Context, identityID string) (Preferences, error) {
	var body string
	var p Preferences
	err := s.db.Read().QueryRowContext(ctx, "SELECT body,revision FROM preferences WHERE identity_id=?", identityID).Scan(&body, &p.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return Preferences{}, nil
	}
	if err != nil {
		return Preferences{}, fmt.Errorf("read preferences: %w", err)
	}
	p.Values = &PreferenceValues{}
	if err := json.Unmarshal([]byte(body), p.Values); err != nil {
		return Preferences{}, fmt.Errorf("decode preferences: %w", err)
	}
	return p, nil
}

// SetPreferences replaces the identity's preferences. Every accepted save
// advances the revision, even when nothing changed. Publish only after it
// returns: hub callbacks must never run under a database transaction.
func (s *Service) SetPreferences(ctx context.Context, identityID string, values PreferenceValues) (Preferences, error) {
	if err := values.Validate(); err != nil {
		return Preferences{}, err
	}
	body, err := json.Marshal(values)
	if err != nil {
		return Preferences{}, err
	}
	p := Preferences{Values: &values}
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `INSERT INTO preferences(identity_id,body,revision) VALUES(?,?,1)
 ON CONFLICT(identity_id) DO UPDATE SET body=excluded.body,revision=preferences.revision+1
 RETURNING revision`, identityID, string(body)).Scan(&p.Revision)
	})
	if err != nil {
		return Preferences{}, fmt.Errorf("save preferences: %w", err)
	}
	return p, nil
}

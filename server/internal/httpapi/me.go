package httpapi

import (
	"context"
	"errors"

	"github.com/kisshot/falky/server/internal/api"
	"github.com/kisshot/falky/server/internal/identity"
	"github.com/kisshot/falky/server/internal/realtime"
)

func preferencesBody(p identity.Preferences) api.Preferences {
	body := api.Preferences{Revision: p.Revision}
	if p.Values == nil {
		return body
	}
	v := p.Values
	shortcut := func(name string) api.Shortcut {
		k := v.Shortcuts[name]
		return api.Shortcut{Code: k.Code, Label: k.Label}
	}
	body.Preferences = &api.PreferenceValues{
		Theme: api.PreferenceValuesTheme(v.Theme), Language: api.PreferenceValuesLanguage(v.Language),
		OrbLight: api.PreferenceValuesOrbLight(v.OrbLight), LiveBackground: v.LiveBackground,
		FewerEffects: v.FewerEffects, Sounds: v.Sounds, UiSounds: v.UISounds, KnockAlerts: v.KnockAlerts,
		PushToTalk: v.PushToTalk, AwayMute: v.AwayMute, AwayMinutes: api.PreferenceValuesAwayMinutes(v.AwayMinutes),
		Shortcuts: api.Shortcuts{
			Mute: shortcut("mute"), Deafen: shortcut("deafen"), Camera: shortcut("camera"),
			PushToTalk: shortcut("pushToTalk"), Leave: shortcut("leave"),
		},
	}
	return body
}

func preferenceValues(b api.PreferenceValues) identity.PreferenceValues {
	shortcut := func(k api.Shortcut) identity.Shortcut { return identity.Shortcut{Code: k.Code, Label: k.Label} }
	return identity.PreferenceValues{
		Theme: string(b.Theme), Language: string(b.Language), OrbLight: string(b.OrbLight),
		LiveBackground: b.LiveBackground, FewerEffects: b.FewerEffects, Sounds: b.Sounds, UISounds: b.UiSounds,
		KnockAlerts: b.KnockAlerts, PushToTalk: b.PushToTalk, AwayMute: b.AwayMute, AwayMinutes: string(b.AwayMinutes),
		Shortcuts: map[string]identity.Shortcut{
			"mute": shortcut(b.Shortcuts.Mute), "deafen": shortcut(b.Shortcuts.Deafen), "camera": shortcut(b.Shortcuts.Camera),
			"pushToTalk": shortcut(b.Shortcuts.PushToTalk), "leave": shortcut(b.Shortcuts.Leave),
		},
	}
}

func (s *server) GetMyPreferences(ctx context.Context, _ api.GetMyPreferencesRequestObject) (api.GetMyPreferencesResponseObject, error) {
	p, err := s.identity.Preferences(ctx, currentVisitor(ctx).ID)
	if err != nil {
		return nil, err
	}
	return api.GetMyPreferences200JSONResponse(preferencesBody(p)), nil
}

// SetMyPreferences persists first, then tells every connection of the identity.
func (s *server) SetMyPreferences(ctx context.Context, req api.SetMyPreferencesRequestObject) (api.SetMyPreferencesResponseObject, error) {
	visitor := currentVisitor(ctx)
	p, err := s.identity.SetPreferences(ctx, visitor.ID, preferenceValues(*req.Body))
	if errors.Is(err, identity.ErrInvalidPreferences) {
		return api.SetMyPreferences400JSONResponse{Code: "invalid_preferences", Message: "a preference has a value clients do not understand"}, nil
	}
	if err != nil {
		return nil, err
	}
	body := preferencesBody(p)
	s.events.PreferencesChanged(visitor.ID, body)
	return api.SetMyPreferences200JSONResponse(body), nil
}

// PreferencesChanged sends the saved preferences to every connection of the
// identity alone, on all of its sessions and devices.
func (e Events) PreferencesChanged(identityID string, p api.Preferences) {
	if e.Hub == nil {
		return
	}
	data, err := encodeEvent(api.EventTypePreferencesChanged, "", func(payload *api.Event_Payload) error {
		return payload.FromPreferences(p)
	})
	if err != nil {
		e.Logger.Error("preferences.changed not encoded", "error", err)
		return
	}
	e.Hub.Publish(realtime.Event{VisitorID: identityID, Data: data})
}

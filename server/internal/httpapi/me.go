package httpapi

import (
	"context"
	"errors"
	"time"

	"github.com/kisshot/falky/server/internal/api"
	"github.com/kisshot/falky/server/internal/identity"
	"github.com/kisshot/falky/server/internal/realtime"
	"github.com/kisshot/falky/server/internal/voice"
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

func (s *server) ListMyVoiceConnections(ctx context.Context, _ api.ListMyVoiceConnectionsRequestObject) (api.ListMyVoiceConnectionsResponseObject, error) {
	if s.voice == nil {
		return api.ListMyVoiceConnections200JSONResponse{Connections: []api.VoiceConnection{}}, nil
	}
	connections, err := s.voice.Connections(ctx, currentVisitor(ctx).ID)
	if err != nil {
		return nil, err
	}
	current := currentSession(ctx).ID
	result := make([]api.VoiceConnection, 0, len(connections))
	for _, c := range connections {
		result = append(result, api.VoiceConnection{
			ConnectionId: c.ID, RoomId: c.Room, Device: deviceBody(identity.DescribeDevice(c.UserAgent)),
			Since: c.Since, Connected: c.Connected, ThisSession: c.SessionID == current,
		})
	}
	return api.ListMyVoiceConnections200JSONResponse{Connections: result}, nil
}

// EndMyVoiceConnection fences under the lifecycle gate, like other revocations,
// then removes the participant from LiveKit without holding it.
func (s *server) EndMyVoiceConnection(ctx context.Context, req api.EndMyVoiceConnectionRequestObject) (api.EndMyVoiceConnectionResponseObject, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	r, _ := accountHTTP(ctx)
	if r.Header.Get("Origin") != s.publicOrigin {
		return api.EndMyVoiceConnection403JSONResponse{Code: "origin_forbidden", Message: "voice changes require this server's exact origin"}, nil
	}
	if s.voice == nil {
		return api.EndMyVoiceConnection404JSONResponse{Code: "voice_connection_not_found", Message: "no such active voice connection of yours"}, nil
	}
	err := func() error {
		s.lifecycle.Lock()
		defer s.lifecycle.Unlock()
		session, err := s.identity.ValidateSession(ctx, currentSession(ctx))
		if err != nil {
			return err
		}
		return s.voice.FenceConnection(ctx, session.Visitor.ID, req.ConnectionId)
	}()
	switch {
	case errors.Is(err, identity.ErrNoVisitor):
		return api.EndMyVoiceConnection401JSONResponse{VisitorRequiredJSONResponse: visitorRequired}, nil
	case errors.Is(err, voice.ErrConnectionNotFound):
		return api.EndMyVoiceConnection404JSONResponse{Code: "voice_connection_not_found", Message: "no such active voice connection of yours"}, nil
	case err != nil:
		return nil, err
	}
	// The grant is fenced and its signalling closed; removal is retried by
	// maintenance when LiveKit cannot be reached now.
	if err := s.voice.CleanupGrants(context.WithoutCancel(ctx)); err != nil {
		s.logger.WarnContext(ctx, "voice connection removal deferred to maintenance", "connection", req.ConnectionId, "error", err)
	}
	return api.EndMyVoiceConnection204Response{}, nil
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

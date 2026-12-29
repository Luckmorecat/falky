package identity

import "context"

// WithSignInCodeGenerator is available only in identity's test build.
func WithSignInCodeGenerator(generate func() (string, error)) Option {
	return func(s *Service) { s.signInCode = generate }
}

// PermittedSession exposes the session guard for permissions that have no
// exported guard.
func (s *Service) PermittedSession(ctx context.Context, token string, need ...Permission) (Session, error) {
	return s.permittedSession(ctx, token, need...)
}

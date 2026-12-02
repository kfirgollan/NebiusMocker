package auth

import "fmt"

// Authenticator resolves bearer tokens to principals: the static dev tokens
// from configuration, sandbox tokens and the tokens an Issuer minted. It is
// what every front (the gRPC edge, the registry's docker front) authenticates
// with.
type Authenticator struct {
	static    map[string]string
	issuer    *Issuer
	sandboxes Sandboxes
}

// AuthenticatorOption customizes an Authenticator.
type AuthenticatorOption func(*Authenticator)

// WithSandboxes resolves sandbox tokens ("nmock-sandbox:…") through s.
// Without it, sandbox tokens are rejected.
func WithSandboxes(s Sandboxes) AuthenticatorOption {
	return func(a *Authenticator) { a.sandboxes = s }
}

// NewAuthenticator accepts the static token → principal map and the tokens of
// issuer. Either may be nil.
func NewAuthenticator(static map[string]string, issuer *Issuer, opts ...AuthenticatorOption) *Authenticator {
	a := &Authenticator{static: static, issuer: issuer}
	for _, o := range opts {
		o(a)
	}
	return a
}

// Authenticate returns the principal of token. Issued tokens fail with an
// error wrapping ErrInvalidToken, ErrExpiredToken or ErrRevokedToken; sandbox
// tokens of a missing sandbox with ErrUnknownSandbox; unknown static tokens
// with ErrInvalidToken.
func (a *Authenticator) Authenticate(token string) (string, error) {
	if principal, ok := a.static[token]; ok {
		return principal, nil
	}
	if name, role, ok, err := ParseSandboxToken(token); ok {
		if err != nil {
			return "", err
		}
		if a.sandboxes == nil {
			return "", fmt.Errorf("%w: sandboxes are not enabled", ErrInvalidToken)
		}
		return a.sandboxes.SandboxPrincipal(name, role)
	}
	if a.issuer == nil || !IsIssued(token) {
		return "", ErrInvalidToken
	}
	c, err := a.issuer.Verify(token)
	if err != nil {
		return "", fmt.Errorf("verify issued token: %w", err)
	}
	return c.Principal, nil
}

// Principal is Authenticate as a lookup (for fronts that only need a yes/no).
func (a *Authenticator) Principal(token string) (string, bool) {
	p, err := a.Authenticate(token)
	return p, err == nil
}

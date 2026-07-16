package identity

import (
	"context"

	"github.com/Sen62455/relayctl/internal/domain"
)

type principalContextKey struct{}

func WithPrincipal(ctx context.Context, principal domain.Principal) context.Context {
	return context.WithValue(ctx, principalContextKey{}, principal)
}

func PrincipalFromContext(ctx context.Context) (domain.Principal, bool) {
	principal, ok := ctx.Value(principalContextKey{}).(domain.Principal)
	return principal, ok
}

func Actor(ctx context.Context) string {
	principal, ok := PrincipalFromContext(ctx)
	if !ok || principal.Name == "" {
		return "local-operator"
	}
	if principal.Type == "api_client" {
		return "api:" + principal.Name
	}
	return principal.Name
}

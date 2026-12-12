package kyc

import (
	"context"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// Router sends identity claims to the provider for the user's country:
// Nigeria (NG) to the configured provider, any other country is
// unsupported.
type Router struct {
	providers map[string]contracts.VerificationProvider
}

var _ contracts.IdentityVerifier = (*Router)(nil)

// NewRouter maps ISO country codes to providers. A supported country whose
// provider is nil (not configured) answers ErrVerificationUnavailable.
func NewRouter(providers map[string]contracts.VerificationProvider) *Router {
	return &Router{providers: providers}
}

func (r *Router) VerifyIdentity(ctx context.Context, country string, claim contracts.IdentityClaim) (contracts.IdentityMatch, error) {
	p, supported := r.providers[country]
	switch {
	case !supported:
		return contracts.IdentityMatch{}, contracts.ErrUnsupportedCountry
	case p == nil:
		return contracts.IdentityMatch{}, contracts.ErrVerificationUnavailable
	}
	return p.VerifyIdentity(ctx, claim)
}

package kyc

import (
	"context"
	"errors"
	"testing"

	"github.com/osugodbless/paysplit/internal/contracts"
)

type provider struct{ calls int }

func (p *provider) VerifyIdentity(context.Context, contracts.IdentityClaim) (contracts.IdentityMatch, error) {
	p.calls++
	return contracts.IdentityMatch{FirstName: true, LastName: true}, nil
}

func TestRouter(t *testing.T) {
	t.Parallel()
	ng := &provider{}
	tests := []struct {
		name    string
		r       *Router
		country string
		want    error
	}{
		{"nigeria goes to its provider", NewRouter(map[string]contracts.VerificationProvider{"NG": ng}), "NG", nil},
		{"other countries are unsupported", NewRouter(map[string]contracts.VerificationProvider{"NG": ng}), "GH", contracts.ErrUnsupportedCountry},
		{"no country is unsupported", NewRouter(map[string]contracts.VerificationProvider{"NG": ng}), "", contracts.ErrUnsupportedCountry},
		{"lowercase is not normalized here", NewRouter(map[string]contracts.VerificationProvider{"NG": ng}), "ng", contracts.ErrUnsupportedCountry},
		{"unconfigured provider", NewRouter(map[string]contracts.VerificationProvider{"NG": nil}), "NG", contracts.ErrVerificationUnavailable},
	}
	for _, tt := range tests {
		before := ng.calls
		m, err := tt.r.VerifyIdentity(t.Context(), tt.country, contracts.IdentityClaim{Method: "bvn"})
		if !errors.Is(err, tt.want) || (tt.want == nil) != m.Matched() {
			t.Errorf("%s: %+v, %v", tt.name, m, err)
		}
		if called := ng.calls > before; called != (tt.want == nil) {
			t.Errorf("%s: provider called = %v", tt.name, called)
		}
	}
}

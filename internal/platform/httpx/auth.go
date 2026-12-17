package httpx

import (
	"context"
	"net/http"
	"strings"

	"github.com/osugodbless/paysplit/internal/contracts"
)

type principalKey struct{}

// RequireAuth lets a request through only with a valid bearer access token,
// and stores its principal for PrincipalFrom. Failures answer 401 with
// WWW-Authenticate: Bearer.
func RequireAuth(verifier contracts.SessionVerifier, res *Responder) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token, ok := bearerToken(r)
			if !ok {
				w.Header().Set("WWW-Authenticate", "Bearer")
				res.Error(w, r, contracts.ErrUnauthenticated)
				return
			}
			p, err := verifier.VerifyAccessToken(r.Context(), token)
			if err != nil {
				if ErrorStatus(err) == http.StatusUnauthorized {
					w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
				}
				res.Error(w, r, err)
				return
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), principalKey{}, p)))
		})
	}
}

// PrincipalFrom returns false outside a RequireAuth handler.
func PrincipalFrom(ctx context.Context) (contracts.Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(contracts.Principal)
	return p, ok
}

// bearerToken reads "Authorization: Bearer <token>"; the scheme is
// case-insensitive.
func bearerToken(r *http.Request) (string, bool) {
	scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	token = strings.TrimSpace(token)
	if token == "" || strings.ContainsAny(token, " \t") {
		return "", false
	}
	return token, true
}

// RequireRole lets through only principals with the role; it runs inside
// RequireAuth. Anyone else gets the error, a 403.
func RequireRole(role contracts.Role, err error, res *Responder) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if p, ok := PrincipalFrom(r.Context()); !ok || p.Role != role {
				res.Error(w, r, err)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// RequireCustomer is RequireAuth for customer routes: an admin session gets
// 403 customer_required.
func RequireCustomer(verifier contracts.SessionVerifier, res *Responder) Middleware {
	auth, role := RequireAuth(verifier, res), RequireRole(contracts.RoleUser, contracts.ErrCustomerRequired, res)
	return func(next http.Handler) http.Handler { return auth(role(next)) }
}

package app

import (
	"time"

	"github.com/osugodbless/paysplit/internal/platform/ratelimit"
)

// rateLimits caps the public routes that send email, check passwords or
// check codes, and the routes that call the payment or identity provider
// on every request. Per IP stops one client hammering; per email stops many clients
// ganging up on one account. These sit in front of the per-account lockout
// and code limits in the auth module.
func rateLimits() []ratelimit.Route {
	perMinute := func(n int) ratelimit.Rule { return ratelimit.Rule{Burst: n, Every: time.Minute / time.Duration(n)} }
	return []ratelimit.Route{
		{Pattern: "POST /v1/auth/signup", PerIP: ratelimit.Rule{Burst: 5, Every: 12 * time.Minute},
			PerEmail: ratelimit.Rule{Burst: 3, Every: 20 * time.Minute}},
		{Pattern: "POST /v1/auth/login", PerIP: perMinute(20),
			PerEmail: ratelimit.Rule{Burst: 10, Every: 90 * time.Second}},
		{Pattern: "POST /v1/auth/verify-email", PerIP: perMinute(10),
			PerEmail: ratelimit.Rule{Burst: 5, Every: 3 * time.Minute}},
		{Pattern: "POST /v1/auth/resend-verification", PerIP: perMinute(10),
			PerEmail: ratelimit.Rule{Burst: 3, Every: 5 * time.Minute}},
		{Pattern: "POST /v1/auth/password/forgot", PerIP: perMinute(10),
			PerEmail: ratelimit.Rule{Burst: 3, Every: 5 * time.Minute}},
		{Pattern: "POST /v1/auth/password/reset", PerIP: perMinute(10),
			PerEmail: ratelimit.Rule{Burst: 5, Every: 3 * time.Minute}},
		{Pattern: "POST /v1/admin/auth/login", PerIP: perMinute(20),
			PerEmail: ratelimit.Rule{Burst: 10, Every: 90 * time.Second}},
		{Pattern: "POST /v1/admin/auth/password/forgot", PerIP: perMinute(10),
			PerEmail: ratelimit.Rule{Burst: 3, Every: 5 * time.Minute}},
		{Pattern: "POST /v1/admin/auth/password/reset", PerIP: perMinute(10),
			PerEmail: ratelimit.Rule{Burst: 5, Every: 3 * time.Minute}},
		{Pattern: "POST /v1/beneficiaries/resolve", PerIP: perMinute(20)},
		{Pattern: "POST /v1/beneficiaries", PerIP: perMinute(10)},
		{Pattern: "POST /v1/kyc/identity", PerIP: perMinute(10)},
		{Pattern: "POST /v1/salary-account", PerIP: perMinute(10)},
		{Pattern: "POST /v1/admin/payins", PerIP: perMinute(10)},
	}
}

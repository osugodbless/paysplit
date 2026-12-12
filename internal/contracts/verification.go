package contracts

import "context"

// IdentityClaim is a user's claim that an identity number is theirs.
type IdentityClaim struct {
	// Method is KYCMethodBVN or KYCMethodNIN.
	Method string
	// Identifier is the 11-digit BVN or NIN.
	Identifier string
	FirstName  string
	LastName   string
}

// IdentityMatch is the provider's answer. It carries no data from the
// provider's record, only whether the claimed names match it.
type IdentityMatch struct {
	FirstName bool
	LastName  bool
}

// Matched reports whether both names match the record.
func (m IdentityMatch) Matched() bool { return m.FirstName && m.LastName }

// VerificationProvider checks identity claims with one provider. No record
// for the number is ErrIdentityNotFound. An error of a contracts kind is
// permanent; anything else may pass on retry.
type VerificationProvider interface {
	VerifyIdentity(ctx context.Context, claim IdentityClaim) (IdentityMatch, error)
}

// IdentityVerifier sends a claim to the provider for the user's country.
type IdentityVerifier interface {
	VerifyIdentity(ctx context.Context, country string, claim IdentityClaim) (IdentityMatch, error)
}

var (
	ErrUnsupportedCountry = NewError(ErrBusinessRule, "unsupported_country",
		"identity verification isn't available for your country yet")
	ErrIdentityNotFound = NewError(ErrBusinessRule, "identity_not_found",
		"we couldn't find a record for that number; check it and try again")
	ErrVerificationUnavailable = NewError(ErrBusinessRule, "verification_unavailable",
		"identity verification isn't available right now; try again later")
)

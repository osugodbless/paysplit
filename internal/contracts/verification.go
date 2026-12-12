package contracts

import "context"

// IdentityRecord is what PaySplit keeps from an identity lookup: the names
// registered to the number. Every other field the provider returns is
// discarded.
type IdentityRecord struct {
	FirstName  string
	MiddleName string
	LastName   string
}

// VerificationProvider looks identities up with one provider. method is
// KYCMethodBVN or KYCMethodNIN, identifier is 11 digits. An error of a
// contracts kind is permanent; anything else may pass on retry.
type VerificationProvider interface {
	LookupIdentity(ctx context.Context, method, identifier string) (IdentityRecord, error)
}

// IdentityVerifier sends a lookup to the provider for the user's country.
type IdentityVerifier interface {
	LookupIdentity(ctx context.Context, country, method, identifier string) (IdentityRecord, error)
}

var (
	ErrUnsupportedCountry = NewError(ErrBusinessRule, "unsupported_country",
		"identity verification isn't available for your country yet")
	ErrIdentityNotFound = NewError(ErrBusinessRule, "identity_not_found",
		"we couldn't find a record for that number; check it and try again")
	ErrVerificationUnavailable = NewError(ErrBusinessRule, "verification_unavailable",
		"identity verification isn't available right now; try again later")
)

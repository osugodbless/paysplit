package crypto

import (
	"crypto/hmac"
	"crypto/sha512"
	"encoding/hex"
)

// SignHMACSHA512 returns the HMAC-SHA512 of msg under key.
func SignHMACSHA512(key, msg []byte) []byte {
	m := hmac.New(sha512.New, key)
	m.Write(msg) // hash.Hash.Write never returns an error
	return m.Sum(nil)
}

// VerifyHMACSHA512 reports whether mac is the HMAC-SHA512 of msg under key,
// comparing in constant time. Compute it over the raw request body, before
// any parsing.
func VerifyHMACSHA512(key, msg, mac []byte) bool {
	return hmac.Equal(SignHMACSHA512(key, msg), mac)
}

// VerifyHMACSHA512Hex is VerifyHMACSHA512 for a hex-encoded signature, as
// signature headers usually carry. Upper and lower case hex both work;
// anything that is not valid hex returns false.
func VerifyHMACSHA512Hex(key, msg []byte, sigHex string) bool {
	mac, err := hex.DecodeString(sigHex)
	if err != nil {
		return false
	}
	return VerifyHMACSHA512(key, msg, mac)
}

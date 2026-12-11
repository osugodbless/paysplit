// Package crypto holds the application's cryptographic building blocks, all
// built on the Go standard library and golang.org/x/crypto/bcrypt:
//
//   - PasswordHasher: bcrypt at cost 12, refuses passwords over 72 bytes,
//     and spends the same time on unknown users as on known ones.
//   - NewToken and HashToken: 256-bit random tokens, stored only as SHA-256.
//   - SignHMACSHA512 and VerifyHMACSHA512: webhook-style signatures,
//     compared in constant time.
//   - Cipher: AES-256-GCM for personal data at rest.
//
// Nothing here logs, and no error message contains a secret or plaintext.
package crypto

package crypto

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"
)

// RFC 4231 HMAC-SHA-512 vectors, confirmed with Python hmac and
// openssl dgst -sha512 -hmac.
var rfc4231 = []struct {
	name    string
	key     []byte
	msg     []byte
	wantHex string
}{
	{
		"case 1", bytes.Repeat([]byte{0x0b}, 20), []byte("Hi There"),
		"87aa7cdea5ef619d4ff0b4241a1d6cb02379f4e2ce4ec2787ad0b30545e17cdedaa833b7d6b8a702038b274eaea3f4e4be9d914eeb61f1702e696c203a126854",
	},
	{
		"case 2", []byte("Jefe"), []byte("what do ya want for nothing?"),
		"164b7a7bfcf819e2e395fbe73b56e0a387bd64222e831fd610270cd7ea2505549758bf75c05a994a6d034f65f8f0e6fdcaeab1a34d4a6b4b636e070a38bce737",
	},
	{
		"case 6 key longer than block", bytes.Repeat([]byte{0xaa}, 131), []byte("Test Using Larger Than Block-Size Key - Hash Key First"),
		"80b24263c7c1a3ebb71493c1dd7be8b49b46d1f41b4aeec1121b013783f8f3526b56d037e05f2598bd0fd2215d6a1e5295e64f73f63f0aec8b915a985d786598",
	},
}

func TestSignHMACSHA512KnownVectors(t *testing.T) {
	t.Parallel()
	for _, tc := range rfc4231 {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := hex.EncodeToString(SignHMACSHA512(tc.key, tc.msg)); got != tc.wantHex {
				t.Errorf("got %s\nwant %s", got, tc.wantHex)
			}
			if !VerifyHMACSHA512Hex(tc.key, tc.msg, tc.wantHex) {
				t.Error("VerifyHMACSHA512Hex rejected the RFC signature")
			}
			if !VerifyHMACSHA512Hex(tc.key, tc.msg, strings.ToUpper(tc.wantHex)) {
				t.Error("upper-case hex rejected")
			}
		})
	}
}

func TestVerifyHMACSHA512Rejects(t *testing.T) {
	t.Parallel()
	key := []byte("webhook-secret")
	body := []byte(`{"event":"transfer.success","data":{"amount":500000}}`)
	good := SignHMACSHA512(key, body)
	goodHex := hex.EncodeToString(good)

	flipped := bytes.Clone(good)
	flipped[len(flipped)-1] ^= 0x01

	tests := []struct {
		name string
		key  []byte
		body []byte
		sig  string
		want bool
	}{
		{"valid", key, body, goodHex, true},
		{"body changed by one byte", key, []byte(strings.Replace(string(body), "500000", "500001", 1)), goodHex, false},
		{"whitespace added to body", key, append(bytes.Clone(body), ' '), goodHex, false},
		{"wrong key", []byte("other-secret"), body, goodHex, false},
		{"empty key", nil, body, goodHex, false},
		{"last bit flipped", key, body, hex.EncodeToString(flipped), false},
		{"truncated", key, body, goodHex[:len(goodHex)-2], false},
		{"extended", key, body, goodHex + "00", false},
		{"empty signature", key, body, "", false},
		{"not hex", key, body, strings.Repeat("zz", 64), false},
		{"odd length hex", key, body, goodHex[:127], false},
		{"sha256-sized signature", key, body, goodHex[:64], false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := VerifyHMACSHA512Hex(tc.key, tc.body, tc.sig); got != tc.want {
				t.Errorf("VerifyHMACSHA512Hex() = %v, want %v", got, tc.want)
			}
		})
	}
	if VerifyHMACSHA512(key, body, nil) {
		t.Error("nil mac accepted")
	}
}

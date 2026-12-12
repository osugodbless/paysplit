//go:build integration

package dojah

import (
	"testing"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/config"
)

// TestSandboxLookup calls the Dojah sandbox with its documented test BVN and NIN.
// Run: go test -tags integration -run Sandbox ./internal/providers/dojah/
func TestSandboxLookup(t *testing.T) {
	t.Chdir("../../..")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Dojah.Enabled() {
		t.Skip("Dojah is not configured")
	}
	c, err := New(cfg.Dojah.AppID, cfg.Dojah.SecretKey.Reveal(), cfg.Dojah.BaseURL)
	if err != nil {
		t.Fatal(err)
	}
	for method, id := range map[string]string{contracts.KYCMethodBVN: "22222222222", contracts.KYCMethodNIN: "70123456789"} {
		m, err := c.VerifyIdentity(t.Context(), contracts.IdentityClaim{Method: method, Identifier: id,
			FirstName: "John", LastName: "Doe"})
		if err != nil {
			t.Errorf("%s: %v", method, err)
			continue
		}
		t.Logf("%s: sandbox answered; first name match %v, last name match %v", method, m.FirstName, m.LastName)
	}
}

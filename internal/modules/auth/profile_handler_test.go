package auth

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/osugodbless/paysplit/internal/contracts"
)

func TestHandleProfile(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.withVerifiedUser(t)
	bearer := "Bearer " + loginTokens(t, e).AccessToken

	rec := e.send(t, http.MethodGet, "/v1/me", "", bearer)
	var got contracts.ProfileResponse
	if err := json.Unmarshal(decode(t, rec.Body.Bytes()).Data, &got); rec.Code != 200 || err != nil ||
		got.Email != knownEmail || !got.EmailVerified || got.Country != "" || got.Phone != "" || got.Onboarding.NextStep != "profile" ||
		got.SalaryDay != nil || got.NextSalaryDate != nil || !strings.Contains(rec.Body.String(), `"next_salary_date":null`) {
		t.Fatalf("get: %d %s", rec.Code, rec.Body)
	}

	rec = e.send(t, http.MethodPatch, "/v1/me", `{"country":"NG","phone":"0803 123 4567"}`, bearer)
	if err := json.Unmarshal(decode(t, rec.Body.Bytes()).Data, &got); rec.Code != 200 || err != nil ||
		got.Country != "NG" || got.Phone != "+234******4567" || got.Onboarding.NextStep != "kyc" {
		t.Fatalf("patch: %d %s", rec.Code, rec.Body)
	}
	if b := rec.Body.String(); strings.Contains(b, "8031234567") || strings.Contains(b, "password") {
		t.Errorf("response leaks the phone or a password field: %s", b)
	}

	rec = e.send(t, http.MethodPatch, "/v1/me", `{"salary_day":25}`, bearer)
	var raw map[string]any
	if err := json.Unmarshal(decode(t, rec.Body.Bytes()).Data, &raw); rec.Code != 200 || err != nil ||
		raw["salary_day"] != float64(25) || raw["next_salary_date"] == nil {
		t.Errorf("salary day: %d %s", rec.Code, rec.Body)
	}
	rec = e.send(t, http.MethodPatch, "/v1/me", `{"salary_day":"25"}`, bearer)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("string salary day: %d", rec.Code)
	}

	for _, tt := range []struct {
		body, code string
	}{
		{`{"phone":"123"}`, "invalid_input"},
		{`{"email":"new@example.com"}`, "malformed_body"},
		{`{"role":"admin"}`, "malformed_body"},
		{`{}`, "invalid_input"},
		{`{"country":`, "malformed_body"},
	} {
		rec := e.send(t, http.MethodPatch, "/v1/me", tt.body, bearer)
		if rec.Code != http.StatusBadRequest || decode(t, rec.Body.Bytes()).Error.Code != tt.code {
			t.Errorf("patch %s: %d %s", tt.body, rec.Code, rec.Body)
		}
	}
}

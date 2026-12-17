package auth

import (
	"net/http"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

// handleGetProfile godoc
//
//	@Summary		Get the caller's profile
//	@ID				getProfile
//	@Description	Returns the signed-in user's profile with the phone number masked, the expected salary day with the next expected date (Lagos time, an estimate only), and onboarding progress: the steps email, profile, kyc and salary_account in order, the first step not done, and whether all are done.
//	@Description	Clients resume onboarding at next_step; completed steps are never repeated.
//	@Tags			profile
//	@Produce		json
//	@Security		BearerAuth
//	@Success		200	{object}	httpx.Envelope[contracts.ProfileResponse]
//	@Failure		401	{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403	{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		500	{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503	{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/me [get]
func (h *Handler) handleGetProfile(w http.ResponseWriter, r *http.Request) {
	p, _ := httpx.PrincipalFrom(r.Context())
	profile, err := h.service.Profile(r.Context(), p)
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, profileResponse(profile))
}

// handleUpdateProfile godoc
//
//	@Summary		Update the caller's profile
//	@ID				updateProfile
//	@Description	Changes only the fields sent; at least one is required. Country and phone are set together the first time: a phone needs a country, and a new country needs a phone valid there.
//	@Description	Only Nigeria (NG) is supported for now. Phones are Nigerian mobile numbers in national (0803 123 4567) or international (+234 803 123 4567) form, stored as E.164 and returned masked.
//	@Description	salary_day (1 to 31) sets the day salary is expected each month; a day a month doesn't have falls on its last day. next_salary_date in the response is an estimate in Lagos time and never triggers a split.
//	@Description	Every change is recorded in the audit log with the names of the fields changed, never their values.
//	@Description	Changing a phone or country already set needs current_password; setting them the first time and every other change don't. A wrong password counts toward the sign-in lockout: 5 in a row lock sign-in and sensitive changes for 15 minutes, answered with 429 too_many_password_attempts.
//	@Tags			profile
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			body	body		contracts.UpdateProfileRequest	true	"Fields to change"
//	@Success		200		{object}	httpx.Envelope[contracts.ProfileResponse]
//	@Failure		400		{object}	httpx.ErrorEnvelope	"invalid_input (see fields) or malformed_body"
//	@Failure		401		{object}	httpx.ErrorEnvelope	"unauthenticated (no bearer token) or invalid_session"
//	@Failure		403		{object}	httpx.ErrorEnvelope	"customer_required (an admin session)"
//	@Failure		415		{object}	httpx.ErrorEnvelope	"unsupported_media_type"
//	@Failure		429		{object}	httpx.ErrorEnvelope	"too_many_password_attempts"
//	@Failure		500		{object}	httpx.ErrorEnvelope	"internal_error"
//	@Failure		503		{object}	httpx.ErrorEnvelope	"timeout"
//	@Router			/v1/me [patch]
func (h *Handler) handleUpdateProfile(w http.ResponseWriter, r *http.Request) {
	var req contracts.UpdateProfileRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		h.res.Error(w, r, err)
		return
	}
	p, _ := httpx.PrincipalFrom(r.Context())
	profile, err := h.service.UpdateProfile(r.Context(), p, contracts.UpdateProfileInput(req))
	if err != nil {
		h.res.Error(w, r, err)
		return
	}
	h.res.Data(w, r, http.StatusOK, profileResponse(profile))
}

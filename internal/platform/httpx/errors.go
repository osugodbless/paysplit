package httpx

import (
	"net/http"
)

func (res *Responder) logError(r *http.Request, err error) {
	res.Logger.Error("http request failed", "error", err.Error(), "method", r.Method, "url", r.URL.RequestURI())
}

func (res *Responder) ErrorResponse(w http.ResponseWriter, r *http.Request, status int, message any) {
	err := res.WriteJSON(w, status, EnvelopeJSON{"error": message}, nil)
	if err != nil {
		res.logError(r, err)
		http.Error(w, "The server encountered a problem and could not process your request", http.StatusInternalServerError)
	}
}

// 5xx responses

func (res *Responder) ServerErrorResponse(w http.ResponseWriter, r *http.Request, err error) {
	res.logError(r, err)
	res.ErrorResponse(w, r, http.StatusInternalServerError, "the server encountered a problem and could not process your request")
}

func (res *Responder) GatewayTimeoutResponse(w http.ResponseWriter, r *http.Request, err error) {
	res.logError(r, err)
	res.ErrorResponse(w, r, http.StatusGatewayTimeout, "the server took too long to respond")
}

// 4xx responses

func (res *Responder) BadRequestResponse(w http.ResponseWriter, r *http.Request, err error) {
	res.ErrorResponse(w, r, http.StatusBadRequest, err.Error())
}

func (res *Responder) UnauthorizedResponse(w http.ResponseWriter, r *http.Request, err error) {
	res.ErrorResponse(w, r, http.StatusUnauthorized, err.Error())
}

func (res *Responder) NotFoundResponse(w http.ResponseWriter, r *http.Request, err error) {
	res.ErrorResponse(w, r, http.StatusNotFound, err.Error())
}

// func (res *Responder) MethodNotAllowedResponse(w http.ResponseWriter, r *http.Request) {
// 	res.ErrorResponse(w, r, http.StatusMethodNotAllowed, fmt.Sprintf("the %s method is not allowed for the requested resource", r.Method))
// }

func (res *Responder) RequestConflictResponse(w http.ResponseWriter, r *http.Request, err error) {
	res.ErrorResponse(w, r, http.StatusConflict, err.Error())
}

func (res *Responder) FailedValidationResponse(w http.ResponseWriter, r *http.Request, errors map[string]string) {
	res.ErrorResponse(w, r, http.StatusUnprocessableEntity, errors)
}

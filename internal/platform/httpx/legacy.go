package httpx

// This file holds the response helpers from before the envelope. They are
// removed once no handler uses them.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// WriteJSON writes data as a JSON response with the given status and extra
// headers. An error before anything is written (encoding) leaves w untouched.
// An error from writing the body means the status and headers were already
// sent, usually because the client went away.
func (res *Responder) WriteJSON(w http.ResponseWriter, status int, data any, headers http.Header) error {
	payload, err := json.Marshal(data)
	if err != nil {
		return err
	}

	payload = append(payload, '\n')

	for key, value := range headers {
		w.Header()[key] = value
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if _, err := w.Write(payload); err != nil {
		return fmt.Errorf("write response body: %w", err)
	}

	return nil
}

func (res *Responder) ReadJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	// maxBytes is the max payload size allowed
	maxBytes := 1_048_576
	r.Body = http.MaxBytesReader(w, r.Body, int64(maxBytes))

	// Initialize a new json.Decoder for decoding JSON values
	// json.Decoder is only allowed to read up to a maximum of 1MB
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	// Decode request body to dst(destination)
	err := dec.Decode(dst)
	if err != nil {
		var (
			syntaxError           *json.SyntaxError
			unmarshalTypeError    *json.UnmarshalTypeError
			invalidUnmarshalError *json.InvalidUnmarshalError
			maxBytesError         *http.MaxBytesError
		)

		switch {

		case errors.As(err, &syntaxError):
			return fmt.Errorf("body contains badly-formed JSON (at character %d)", syntaxError.Offset)

		case errors.Is(err, io.ErrUnexpectedEOF):
			return errors.New("body contains badly-formed JSON")

		case errors.As(err, &unmarshalTypeError):
			if unmarshalTypeError.Field != "" {
				return fmt.Errorf("body contains incorrect JSON type for field '%s'", unmarshalTypeError.Field)
			}
			return fmt.Errorf("body contains incorrect JSON type (at character %d)", unmarshalTypeError.Offset)

		case errors.Is(err, io.EOF):
			return errors.New("body must not be empty")

		case strings.HasPrefix(err.Error(), "json: unknown field "):
			fieldName := strings.TrimPrefix(err.Error(), "json: unknown field ")
			return fmt.Errorf("body contains unknown key %s", fieldName)

		case errors.As(err, &maxBytesError):
			return fmt.Errorf("body must not be larger than %d bytes", maxBytesError.Limit)

		case errors.As(err, &invalidUnmarshalError):
			panic(err)

		default:
			return err
		}
	}

	err = dec.Decode(&struct{}{})
	if err != io.EOF {
		return errors.New("body must only contain a single JSON value")
	}

	return nil
}

func (res *Responder) logError(r *http.Request, err error) {
	res.log.Error("http request failed", "error", err.Error(), "method", r.Method, "url", r.URL.RequestURI())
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

// EnvelopeJSON envelopes response JSON data in a parent string.
type EnvelopeJSON map[string]any

func SetSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; form-action 'self'; base-uri 'self'; object-src 'none'; frame-ancestors 'none'; upgrade-insecure-requests")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "deny")
		w.Header().Set("X-XSS-Protection", "0")

		next.ServeHTTP(w, r)
	})
}

func LogRequest(responder *Responder) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var (
				ip     = r.RemoteAddr
				proto  = r.Proto
				method = r.Method
				uri    = r.URL.RequestURI()
			)

			responder.log.Info("received request", "ip", ip, "proto", proto, "method", method, "uri", uri)

			next.ServeHTTP(w, r)
		})
	}
}

func RecoverPanic(responder *Responder) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if err := recover(); err != nil {
					// Close the connection and send a 500 Internal Server Error response
					w.Header().Set("Connection", "close")
					responder.ServerErrorResponse(w, r, fmt.Errorf("%s", err))
				}
			}()

			next.ServeHTTP(w, r)
		})
	}
}

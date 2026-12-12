package httpx

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// MaxBodyBytes is the largest request body DecodeJSON accepts (1 MiB).
const MaxBodyBytes = 1 << 20

// bodyError is a problem with the request body. Its message is written for
// the client; it matches contracts.ErrInvalidInput.
type bodyError struct {
	status  int
	code    string
	message string
}

func (e *bodyError) Error() string { return e.message }
func (e *bodyError) Unwrap() error { return contracts.ErrInvalidInput }

func malformed(format string, args ...any) *bodyError {
	return &bodyError{http.StatusBadRequest, "malformed_body", fmt.Sprintf(format, args...)}
}

// DecodeJSON decodes the request body into dst, strictly:
//
//   - Content-Type must be application/json (415 otherwise). Browsers cannot
//     send that type cross-site without a CORS preflight, so this also blocks
//     simple cross-site form posts.
//   - The body must be at most MaxBodyBytes (413 otherwise).
//   - It must be exactly one JSON value with no unknown fields and the right
//     types (400 malformed_body otherwise, with a message saying what is
//     wrong).
//
// Every client problem is a *bodyError, which Responder.Error answers with
// its own status, code and message. A non-pointer dst is a programming
// error and comes back as a plain error (500).
func DecodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return &bodyError{http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json"}
	}

	r.Body = http.MaxBytesReader(w, r.Body, MaxBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	if err := dec.Decode(dst); err != nil {
		return decodeError(err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		var maxBytes *http.MaxBytesError
		if errors.As(err, &maxBytes) {
			return decodeError(err)
		}
		return malformed("body must contain a single JSON value")
	}
	return nil
}

// decodeError turns a json.Decoder error into a client-safe *bodyError.
func decodeError(err error) error {
	var (
		syntaxErr    *json.SyntaxError
		typeErr      *json.UnmarshalTypeError
		invalidErr   *json.InvalidUnmarshalError
		maxBytesErr  *http.MaxBytesError
		unknownField = "json: unknown field "
	)
	switch {
	case errors.As(err, &maxBytesErr):
		return &bodyError{http.StatusRequestEntityTooLarge, "body_too_large",
			fmt.Sprintf("body must not be larger than %d bytes", maxBytesErr.Limit)}
	case errors.As(err, &syntaxErr):
		return malformed("body contains badly-formed JSON (at character %d)", syntaxErr.Offset)
	case errors.Is(err, io.ErrUnexpectedEOF):
		return malformed("body contains badly-formed JSON")
	case errors.As(err, &typeErr):
		if typeErr.Field != "" {
			return malformed("body contains the wrong JSON type for field %q", typeErr.Field)
		}
		return malformed("body contains the wrong JSON type (at character %d)", typeErr.Offset)
	case errors.Is(err, io.EOF):
		return malformed("body must not be empty")
	case strings.HasPrefix(err.Error(), unknownField):
		// encoding/json has no typed error for this; the field name is
		// quoted by the decoder.
		return malformed("body contains unknown field %s", strings.TrimPrefix(err.Error(), unknownField))
	case errors.As(err, &invalidErr):
		return fmt.Errorf("decode json: %w", err)
	default:
		return malformed("body could not be decoded")
	}
}

// ReadBody returns the raw request body, for handlers that must see the
// exact bytes, such as webhook signature checks. It has DecodeJSON's size
// limit (413 body_too_large) and requires no Content-Type.
func ReadBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBodyBytes))
	var maxBytes *http.MaxBytesError
	switch {
	case errors.As(err, &maxBytes):
		return nil, decodeError(err)
	case err != nil:
		return nil, fmt.Errorf("read body: %w", err)
	}
	return body, nil
}

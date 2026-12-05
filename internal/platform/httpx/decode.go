package httpx

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"unicode/utf8"

	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
)

// DefaultMaxBody is the request body cap for JSON routes: 1 MB.
const DefaultMaxBody = 1 << 20

// DecodeJSON reads one JSON value from r's body into dst, reading at most maxBytes.
// Malformed JSON, wrong types, unknown fields, trailing data, an empty body and strings
// containing NUL all give 400 validation_error; a body over maxBytes gives 413
// payload_too_large. It never returns anything that would become a 500.
// Call it only after the caller has passed authentication and authorisation (the
// pipeline guarantees this for handlers it wraps).
func DecodeJSON(w http.ResponseWriter, r *http.Request, dst any, maxBytes int64) error {
	body := http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return decodeErr(err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return tooLarge()
		}
		return apperr.Invalid("request body must be a single JSON value")
	}
	if bad := findBadString(reflect.ValueOf(dst)); bad != "" {
		return apperr.Invalid("%s contains a NUL character or invalid UTF-8", bad)
	}
	return nil
}

func tooLarge() error { return apperr.New(apperr.PayloadTooLarge, "request body too large") }

func decodeErr(err error) error {
	var mbe *http.MaxBytesError
	var syn *json.SyntaxError
	var typ *json.UnmarshalTypeError
	switch {
	case errors.As(err, &mbe):
		return tooLarge()
	case errors.Is(err, io.EOF):
		return apperr.Invalid("request body is required")
	case errors.As(err, &syn), errors.Is(err, io.ErrUnexpectedEOF):
		return apperr.Invalid("request body is not valid JSON")
	case errors.As(err, &typ):
		if typ.Field != "" {
			return apperr.Invalid("field %q has the wrong type", typ.Field)
		}
		return apperr.Invalid("request body has the wrong type")
	case strings.HasPrefix(err.Error(), "json: unknown field "):
		return apperr.Invalid("unknown field %s", strings.TrimPrefix(err.Error(), "json: unknown field "))
	default:
		return apperr.Invalid("request body is invalid")
	}
}

// findBadString walks v and returns a short description of the first string holding
// a NUL byte (Postgres text rejects it) or invalid UTF-8, or "" if there is none.
func findBadString(v reflect.Value) string {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			return ""
		}
		return findBadString(v.Elem())
	case reflect.String:
		if s := v.String(); strings.IndexByte(s, 0) >= 0 || !utf8.ValidString(s) {
			return "a string"
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if v.Type().Field(i).IsExported() {
				if bad := findBadString(v.Field(i)); bad != "" {
					return bad
				}
			}
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			if bad := findBadString(v.Index(i)); bad != "" {
				return bad
			}
		}
	case reflect.Map:
		it := v.MapRange()
		for it.Next() {
			if bad := findBadString(it.Key()); bad != "" {
				return bad
			}
			if bad := findBadString(it.Value()); bad != "" {
				return bad
			}
		}
	}
	return ""
}

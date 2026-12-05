// Package media is event cover images (piece 11). The bytes live in Postgres (the cover
// columns of the event row), so they survive a restart and `down -v` wipes them.
package media

import (
	"bytes"

	"github.com/snowtheghost/gatehouse/internal/events"
	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
)

// MaxBytes is the largest cover accepted: 5 MB (5,242,880 bytes) of file content.
const MaxBytes = 5_242_880

// Cover is a stored cover image.
type Cover struct {
	MIME string
	Data []byte
}

var (
	pngMagic  = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}
	jpegMagic = []byte{0xFF, 0xD8, 0xFF}
)

// Detect returns the content type of a cover from its bytes alone (never the filename or
// the client's Content-Type): 413 payload_too_large over MaxBytes, 400
// unsupported_media_type unless it starts with the PNG or JPEG signature (T9, T13).
func Detect(data []byte) (string, error) {
	switch {
	case len(data) > MaxBytes:
		return "", apperr.New(apperr.PayloadTooLarge, "cover image is over 5 MB (5,242,880 bytes)")
	case bytes.HasPrefix(data, pngMagic):
		return "image/png", nil
	case bytes.HasPrefix(data, jpegMagic):
		return "image/jpeg", nil
	}
	return "", apperr.New(apperr.UnsupportedMediaType, "cover image must be a PNG or JPEG file")
}

// CheckUploadable refuses a cover for a cancelled event (409 event_cancelled).
func CheckUploadable(eventStatus string) error {
	if eventStatus == events.Cancelled {
		return apperr.New(apperr.EventCancelled, "event is cancelled")
	}
	return nil
}

// URL is an event's cover_url: the public GET route, relative to the API host. The events
// store renders the same path for event objects whenever a cover is stored.
func URL(eventID string) string { return "/api/events/" + eventID + "/cover" }

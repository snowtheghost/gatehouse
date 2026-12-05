package media

import (
	"bytes"
	"errors"
	"testing"

	"github.com/snowtheghost/gatehouse/internal/events"
	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
)

func code(err error) string {
	var ae *apperr.Error
	if errors.As(err, &ae) {
		return ae.Code
	}
	return ""
}

func TestDetect(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\n")
	jpeg := []byte{0xFF, 0xD8, 0xFF}
	pad := func(b []byte, n int) []byte { return append(bytes.Clone(b), make([]byte, n-len(b))...) }
	cases := []struct {
		name string
		data []byte
		mime string
		code string
	}{
		{"png magic alone", png, "image/png", ""},
		{"jpeg magic alone", jpeg, "image/jpeg", ""},
		{"png at exactly 5 MB", pad(png, MaxBytes), "image/png", ""},
		{"jpeg at exactly 5 MB", pad(jpeg, MaxBytes), "image/jpeg", ""},
		{"one byte over 5 MB", pad(png, MaxBytes+1), "", apperr.PayloadTooLarge},
		{"over 5 MB and not an image", make([]byte, MaxBytes+1), "", apperr.PayloadTooLarge},
		{"empty", nil, "", apperr.UnsupportedMediaType},
		{"png magic cut short", png[:7], "", apperr.UnsupportedMediaType},
		{"jpeg magic cut short", jpeg[:2], "", apperr.UnsupportedMediaType},
		{"gif", []byte("GIF89a\x01\x00\x01\x00"), "", apperr.UnsupportedMediaType},
		{"svg", []byte("<svg xmlns='http://www.w3.org/2000/svg'/>"), "", apperr.UnsupportedMediaType},
		{"html", []byte("<html><script>alert(1)</script>"), "", apperr.UnsupportedMediaType},
		{"png magic not at the start", append([]byte(" "), png...), "", apperr.UnsupportedMediaType},
		{"webp", []byte("RIFF\x00\x00\x00\x00WEBPVP8 "), "", apperr.UnsupportedMediaType},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mime, err := Detect(tc.data)
			if mime != tc.mime || code(err) != tc.code {
				t.Fatalf("Detect = %q, %v; want %q, %q", mime, err, tc.mime, tc.code)
			}
		})
	}
}

func TestCheckUploadable(t *testing.T) {
	for _, s := range []string{events.Draft, events.Published} {
		if err := CheckUploadable(s); err != nil {
			t.Errorf("%s: %v", s, err)
		}
	}
	if c := code(CheckUploadable(events.Cancelled)); c != apperr.EventCancelled {
		t.Errorf("cancelled: code %q, want event_cancelled", c)
	}
}

func TestURL(t *testing.T) {
	if got := URL("evt_abc"); got != "/api/events/evt_abc/cover" {
		t.Fatalf("URL = %q", got)
	}
}

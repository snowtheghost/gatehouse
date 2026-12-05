# Piece 11: cover images. Domain folder: internal/media. Branch p11-covers. Compose project jr-p11, port 18111.
Read common.md first.
Spec: "Cover images". Routes: PUT /api/orgs/{orgId}/events/{eventId}/cover (owner, staff; multipart, field `file`)
-> 200 {cover_url}; GET /api/events/{eventId}/cover (anyone, published events only; 404 otherwise or when no cover)
-> 200 image bytes.
Must get right: PNG and JPEG only, detected from the file CONTENTS (magic bytes: PNG 89 50 4E 47 0D 0A 1A 0A, JPEG
FF D8 FF), never the filename or Content-Type; anything else 400 unsupported_media_type. Over 5,242,880 bytes 413
payload_too_large (cap the reader; raise the body cap for this route only, to a little over 5 MB for multipart
overhead, and count the FILE bytes exactly). Served with the correct Content-Type and X-Content-Type-Options:
nosniff, plus Cache-Control: no-cache is fine. A new upload replaces the old one. cover_url is a relative or absolute
URL to GET /api/events/{eventId}/cover (decide; document). Event objects include cover_url (null when none): the
events domain renders it, so expose a small read in media's service or store the flag on the event row (coordinate
by reading internal/events on main). Store the bytes in Postgres (bytea) so they survive restart and `down -v` wipes
them. Cancelled event uploads: 409 event_cancelled.

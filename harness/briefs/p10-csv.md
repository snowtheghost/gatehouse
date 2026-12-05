# Piece 10: CSV import and export. Domain folder: internal/attendees ONLY (piece 9 owns internal/checkin, including the attendee list route). Branch p10-csv.
Compose project jr-p10, port 18110. Read common.md first.
Spec: "CSV import" and "CSV export". Owner and staff only.
Routes: POST /api/orgs/{orgId}/events/{eventId}/attendees/import (multipart/form-data, field `file`) ->
200 {imported, errors}; GET /api/orgs/{orgId}/events/{eventId}/attendees.csv -> 200 text/csv.
Import: header row email,name,ticket_type (ticket type NAME of this event); UTF-8; each valid row issues one
complimentary ticket (price 0, no order, no ledger entry, status valid, random 128-bit code, holder email + name);
invalid rows skipped and reported as {row, reason} with row counting data rows from 1; if the valid rows need more
tickets than `remaining` for any ticket type, reject the WHOLE import with 409 sold_out and create nothing (lock the
ticket types in ascending order, count, then insert and bump `sold`). Over 1,048,576 bytes or over 1,000 data rows ->
413 payload_too_large (cap the reader before parsing; raise the platform body cap for this route only). Malformed
multipart or missing file -> 400. Decide and document: a cancelled event (409 event_cancelled), BOM handling, extra
columns, invalid email.
Export: columns ticket_id,email,name,ticket_type,status,checked_in_at, every ticket of the event in every status.
FORMULA INJECTION: any cell starting with = + - @ tab or carriage return gets a leading single quote; use
encoding/csv for quoting. Set Content-Type text/csv; charset=utf-8 and a Content-Disposition attachment filename.

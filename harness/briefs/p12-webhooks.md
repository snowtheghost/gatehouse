# Piece 12: webhooks. Domain folder: internal/webhooks. Branch p12-webhooks. Compose project jr-p12, port 18112.
Read common.md first. This is a SECURITY-CRITICAL piece (SSRF).
Spec: "Webhooks" in full. Owner only for all four routes.
Routes: POST /api/orgs/{orgId}/webhooks {url, events} -> 201 {webhook, secret} (secret shown only here);
GET .../webhooks (paginated, no secrets); DELETE .../webhooks/{webhookId} -> 204;
GET .../webhooks/{webhookId}/deliveries (paginated attempts: status_code or null, created_at).
Event types exactly: order.paid, order.refunded, ticket.checked_in, waitlist.promoted, event.cancelled (others 400).
URL rules: only http and https; reject at REGISTRATION and again at DELIVERY when the host resolves to ANY loopback,
private (RFC1918, CGNAT 100.64/10, IPv6 ULA fc00::/7), link-local (169.254/16, fe80::/10), unspecified, multicast or
cloud metadata address (169.254.169.254, fd00:ec2::254, metadata.google.internal). Check EVERY resolved address.
At delivery, dial ONLY the address you checked (custom DialContext that resolves, checks, and connects to that IP),
so DNS rebinding cannot slip through. Hostnames in WEBHOOK_ALLOWED_HOSTS (comma-separated, exact match, case
insensitive) are exempt. Reject URLs with userinfo? Decide and document.
Delivery: piece 1's emit writes outbox rows inside the triggering transaction; YOU write the worker that delivers
them. POST JSON {"id","type","created_at","data"}, id stable across retries; headers X-Gatehouse-Timestamp (unix
seconds) and X-Gatehouse-Signature: sha256=<hex HMAC-SHA256 of timestamp + "." + raw_body, keyed with the secret>.
Async, never in the request path. Failure = non-2xx, any redirect (never follow: CheckRedirect returns
http.ErrUseLastResponse), or no response within 5 s. Up to 5 attempts total, waiting WEBHOOK_RETRY_BASE_SECONDS *
2^(attempt-1) after each failure. Record every attempt in deliveries. Exactly one logical delivery per subscribed
webhook per triggering action, even with several workers and across a restart: claim rows with
SELECT ... FOR UPDATE SKIP LOCKED, store next_attempt_at, mark done in the same transaction. Ticket codes never sent
(emit strips them; verify in a test). The secret must be stored to sign; never log it. Deleting a webhook stops
further deliveries. Tests: run a tiny receiver on the Docker host inside the jr-p12 compose project (a second service only in
a test override file, not in docker-compose.yml) and set WEBHOOK_ALLOWED_HOSTS to its name; check signature, retries
with WEBHOOK_RETRY_BASE_SECONDS=1, redirect = failure, private address rejected at registration.

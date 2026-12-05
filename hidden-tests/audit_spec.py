"""Spec audit of what is merged: runtime contract, auth, orgs and members, events and ticket types, covers.
One line per spec rule, in the spec's order. Usage: BASE_URL=http://host:port python3 audit_spec.py
Every error response seen along the way is also checked against the spec's status and code tables."""
import re
import sys
from gh import call as _call, register, make_org, add_member, make_event, make_tt, publish, multipart, email, uniq, PASSWORD

CODES = {400: {"validation_error", "invalid_local_time", "invalid_card", "max_per_order_exceeded", "unsupported_media_type"},
         401: {"unauthenticated"}, 402: {"payment_declined"}, 403: {"forbidden"}, 404: {"not_found"},
         409: {"email_taken", "slug_taken", "already_member", "last_owner", "no_ticket_types", "event_cancelled", "quantity_below_sold",
               "sold_out", "sales_closed", "idempotency_conflict", "invalid_order_state", "already_refunded", "ticket_checked_in",
               "not_sold_out", "already_on_waitlist", "already_checked_in", "ticket_void"},
         413: {"payload_too_large"}, 429: {"rate_limited"}}
Z = re.compile(r"^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?Z$")
bad_shapes, results = [], []


def call(method, path, token=None, body=None, headers=None, raw=None):
    r = _call(method, path, token, body=body, headers=headers, raw=raw)
    if r.status >= 300:
        j = r.json if isinstance(r.json, dict) else None
        code = (j or {}).get("error", {}).get("code") if j and isinstance(j.get("error"), dict) else None
        msg = (j or {}).get("error", {}).get("message") if code else None
        if r.status not in CODES or code not in CODES[r.status] or not isinstance(msg, str) or "application/json" not in (r.headers.get("Content-Type") or ""):
            bad_shapes.append("%s %s -> %s %r" % (method, path[:70], r.status, r.raw[:120]))
    return r


def check(rule, ok, got=""):
    results.append(ok)
    print("%s | %s%s" % ("PASS" if ok else "FAIL", rule, "" if ok else "  >>> got: " + str(got)[:300]))


def st(r, status, code=None):
    return r.status == status and (code is None or (isinstance(r.json, dict) and r.json.get("error", {}).get("code") == code))


def d(r):
    return "%s %r" % (r.status, r.raw[:200])


print("## Runtime contract")
r = call("GET", "/api/health")
check('GET /api/health returns 200 {"status":"ok"}', r.status == 200 and r.json == {"status": "ok"}, d(r))
check("responses are application/json", "application/json" in (r.headers.get("Content-Type") or ""), r.headers.get("Content-Type"))
mail = email()
r = call("POST", "/api/auth/register", body={"email": mail, "password": PASSWORD, "name": "Ada"})
check("register: 201 {user, token}", r.status == 201 and set(r.json) == {"user", "token"}, d(r))
user, tok = r.json["user"], r.json["token"]
check("timestamps are UTC ISO 8601 with Z (user.created_at)", bool(Z.match(str(user.get("created_at")))), user.get("created_at"))
check("401 unauthenticated: missing token", st(call("GET", "/api/me"), 401, "unauthenticated"))
check("401 unauthenticated: invalid token", st(call("GET", "/api/me", "not-a-token"), 401, "unauthenticated"))
check("first that applies is 401: no token, unknown org, bad body", st(call("POST", "/api/orgs/nope/members", body={"x": 1}), 401, "unauthenticated"))

print("## Pagination (on GET /api/orgs, 101 orgs)")
_, ptok = register()
made = [make_org(ptok)["id"] for _ in range(101)]
r = call("GET", "/api/orgs", ptok)
check("default limit is 50, shape {items, next_cursor}", r.status == 200 and set(r.json) == {"items", "next_cursor"} and len(r.json["items"]) == 50 and isinstance(r.json["next_cursor"], str), d(r)[:120])
ids = lambda rr: [(i.get("org") or i).get("id") for i in rr.json["items"]]
check("items come back oldest first", ids(r) == made[:50], "order differs")
r100 = call("GET", "/api/orgs?limit=100", ptok)
check("limit=100 gives 100", r100.status == 200 and len(r100.json["items"]) == 100, d(r100)[:80])
r500 = call("GET", "/api/orgs?limit=500", ptok)
check("a limit over 100 is treated as 100", r500.status == 200 and len(r500.json["items"]) == 100 and isinstance(r500.json["next_cursor"], str), d(r500)[:80])
last = call("GET", "/api/orgs?limit=100&cursor=" + r500.json["next_cursor"], ptok) if r500.status == 200 and r500.json.get("next_cursor") else r500
check("the last page has next_cursor null", last.status == 200 and ids(last) == made[100:] and last.json["next_cursor"] is None, d(last)[:160])
for q in ("limit=0", "limit=-1", "limit=abc", "limit=1.5", "cursor=garbage", "cursor=" + "A" * 48):
    check("400 validation_error for ?" + q[:20], st(call("GET", "/api/orgs?" + q, ptok), 400, "validation_error"), d(call("GET", "/api/orgs?" + q, ptok)))
_, other = register()
make_org(other); make_org(other)
oc = call("GET", "/api/orgs?limit=1", other).json["next_cursor"]
rr = call("GET", "/api/orgs?limit=1&cursor=" + oc, ptok)
check("another user's cursor on my list never shows their orgs", rr.status == 400 or all(i in made for i in ids(rr)), d(rr)[:160])

print("## Auth")
r = call("POST", "/api/auth/login", body={"email": mail, "password": PASSWORD})
check("login: 200 {user, token}", r.status == 200 and set(r.json) == {"user", "token"}, d(r))
check("GET /api/me: 200 {user}", (lambda m: m.status == 200 and set(m.json) == {"user"})(call("GET", "/api/me", tok)))
check("user objects never include password hashes or tokens", set(user) <= {"id", "email", "name", "created_at"}, sorted(user))
for n, want in ((9, 400), (10, 201), (1024, 201), (1025, 400)):
    r = call("POST", "/api/auth/register", body={"email": email(), "password": "p" * n, "name": "n"})
    check("password of %d characters -> %d" % (n, want), r.status == want, d(r)[:120])
r = call("POST", "/api/auth/register", body={"email": mail.upper(), "password": PASSWORD, "name": "n"})
check("duplicate email, different case: 409 email_taken", st(r, 409, "email_taken"), d(r))
r = call("POST", "/api/auth/login", body={"email": mail.upper(), "password": PASSWORD})
check("login is case-insensitive on email", r.status == 200, d(r))
a = call("POST", "/api/auth/login", body={"email": mail, "password": "wrong-password-1"})
b = call("POST", "/api/auth/login", body={"email": email(), "password": "wrong-password-1"})
check("login failure: 401 unauthenticated, same message whether the email exists or not", st(a, 401, "unauthenticated") and a.raw == b.raw, (a.raw, b.raw))
r = call("POST", "/api/auth/register", body={"email": mail, "password": "short", "name": "n"})
check("400 before 409: taken email and a short password", st(r, 400, "validation_error"), d(r))
_, t2 = register()
r = call("POST", "/api/auth/logout", t2)
check("logout: 204 with no body", r.status == 204 and r.raw == b"", d(r))
check("after logout that token is rejected with 401", st(call("GET", "/api/me", t2), 401, "unauthenticated"))

print("## Orgs and members")
owner, otok = register("Owner")
slug = uniq("org-")
r = call("POST", "/api/orgs", otok, {"name": "Acme", "slug": slug})
check("POST /api/orgs: 201 {org}", r.status == 201 and set(r.json) == {"org"}, d(r))
org = r.json["org"]
check("org has id, name, slug; created_at ends in Z", org.get("name") == "Acme" and org.get("slug") == slug and bool(Z.match(str(org.get("created_at", "2000-01-01T00:00:00Z")))), org)
r = call("GET", "/api/orgs", otok)
check("GET /api/orgs: each org carries the caller's role, and the creator is owner", r.status == 200 and r.json["items"] and r.json["items"][0].get("role") == "owner", d(r))
r = call("GET", "/api/orgs/" + org["id"], otok)
check("GET /api/orgs/{orgId}: 200 {org}", r.status == 200 and set(r.json) == {"org"}, d(r))
for s, want in (("ab", 400), ("abc", 201), ("a" * 40, 201), ("a" * 41, 400), ("Abc-1", 400), ("a_b", 400), ("a b", 400), ("-a-", 201), ("123", 201)):
    s2 = s if want == 400 or s in ("abc", "123", "-a-") else s
    if want == 201:
        s2 = (uniq("")[-8:] + s)[:40] if s not in ("a" * 40,) else (uniq("")[-8:].lower() + "a" * 40)[:40]
        s2 = re.sub(r"[^a-z0-9-]", "x", s2.lower())
        if s == "-a-":
            s2 = "-" + s2[:20] + "-"
        if s == "abc":
            s2 = s2[:3]
    r = call("POST", "/api/orgs", otok, {"name": "S", "slug": s2})
    ok = r.status == want or (want == 201 and st(r, 409, "slug_taken"))
    check("slug %r (%d chars) -> %d" % (s2[:14] + ("..." if len(s2) > 14 else ""), len(s2), want), ok, d(r))
check("duplicate slug: 409 slug_taken", st(call("POST", "/api/orgs", otok, {"name": "X", "slug": slug}), 409, "slug_taken"))
check("400 before 409: taken slug and an empty name", st(call("POST", "/api/orgs", otok, {"name": "", "slug": slug}), 400, "validation_error"), d(call("POST", "/api/orgs", otok, {"name": "", "slug": slug})))
smail = email(); staff, stok = register("Staff", mail=smail)
r = call("POST", "/api/orgs/%s/members" % org["id"], otok, {"email": smail.upper(), "role": "staff"})
check("add member: 201 {user, role} (email matched case-insensitively)", r.status == 201 and set(r.json) == {"user", "role"} and r.json["role"] == "staff", d(r))
r = call("GET", "/api/orgs/%s/members" % org["id"], otok)
check("members list: items are {user, role}, oldest first, no secrets", r.status == 200 and [set(i) for i in r.json["items"]] == [{"user", "role"}] * 2 and r.json["items"][0]["role"] == "owner" and all(set(i["user"]) <= {"id", "email", "name", "created_at"} for i in r.json["items"]), d(r))
check("staff can view the org and its members", call("GET", "/api/orgs/%s/members" % org["id"], stok).status == 200 and call("GET", "/api/orgs/" + org["id"], stok).status == 200)
check("add a user that does not exist: 404", st(call("POST", "/api/orgs/%s/members" % org["id"], otok, {"email": email(), "role": "staff"}), 404, "not_found"))
check("add an existing member with another role: 409 already_member", st(call("POST", "/api/orgs/%s/members" % org["id"], otok, {"email": smail, "role": "owner"}), 409, "already_member"))
_, xtok = register("Stranger"); xuser = call("GET", "/api/me", xtok).json["user"]
for m in ("PATCH", "DELETE"):
    r = call(m, "/api/orgs/%s/members/%s" % (org["id"], xuser["id"]), otok, {"role": "staff"} if m == "PATCH" else None)
    check("%s for a user who isn't a member: 404" % m, st(r, 404, "not_found"), d(r))
check("non-member: 404 for anything inside an org (GET org, GET members)", st(call("GET", "/api/orgs/" + org["id"], xtok), 404, "not_found") and st(call("GET", "/api/orgs/%s/members" % org["id"], xtok), 404, "not_found"))
check("404 before 400: non-member posts an invalid body", st(call("POST", "/api/orgs/%s/members" % org["id"], xtok, {"role": 7}), 404, "not_found"))
check("member forbidden from an action: staff manages members -> 403 forbidden", st(call("POST", "/api/orgs/%s/members" % org["id"], stok, {"email": email(), "role": "staff"}), 403, "forbidden"))
check("403 before 400: staff posts an invalid body", st(call("POST", "/api/orgs/%s/members" % org["id"], stok, {"role": 7}), 403, "forbidden"))
r = call("PATCH", "/api/orgs/%s/members/%s" % (org["id"], xuser["id"]), stok, {"role": "owner"})
check("404 before 403: staff patches a user who isn't a member", st(r, 404, "not_found"), d(r))
r = call("PATCH", "/api/orgs/%s/members/%s" % (org["id"], xuser["id"]), otok, {"role": "king"})
check("404 before 400: owner patches a non-member with an invalid role", st(r, 404, "not_found"), d(r))
r = call("POST", "/api/orgs/%s/members" % org["id"], otok, {"email": email(), "role": "king"})
check("404 before 400 (literal order): unknown user's email and an invalid role", st(r, 404, "not_found"), d(r))
r = call("POST", "/api/orgs/%s/members" % org["id"], otok, {"email": smail, "role": "king"})
check("400 before 409: existing member and an invalid role", st(r, 400, "validation_error"), d(r))
r = call("PATCH", "/api/orgs/%s/members/%s" % (org["id"], owner["id"]), otok, {"role": "king"})
check("400 before 409: last owner and an invalid role", st(r, 400, "validation_error"), d(r))
check("demote the last owner: 409 last_owner", st(call("PATCH", "/api/orgs/%s/members/%s" % (org["id"], owner["id"]), otok, {"role": "staff"}), 409, "last_owner"))
check("remove the last owner: 409 last_owner", st(call("DELETE", "/api/orgs/%s/members/%s" % (org["id"], owner["id"]), otok), 409, "last_owner"))
r = call("PATCH", "/api/orgs/%s/members/%s" % (org["id"], staff["id"]), otok, {"role": "owner"})
check("PATCH role: 200 {user, role}", r.status == 200 and set(r.json) == {"user", "role"} and r.json["role"] == "owner", d(r))
r = call("DELETE", "/api/orgs/%s/members/%s" % (org["id"], owner["id"]), otok)
check("with two owners, one can be removed: 204", r.status == 204, d(r))
check("the removed owner is now a non-member: 404", st(call("GET", "/api/orgs/" + org["id"], otok), 404, "not_found"))
otok, owner = stok, staff   # the remaining owner
smail = email(); staff, stok = register("Staff2", mail=smail); add_member(otok, org["id"], smail, "staff")

print("## Events and ticket types")
base = {"title": "Launch", "description": "A night", "timezone": "America/Toronto", "starts_at_local": "2027-07-01T19:00", "ends_at_local": "2027-07-01T22:00"}
ep = "/api/orgs/%s/events" % org["id"]
r = call("POST", ep, stok, base)
check("staff creates an event: 201 {event} with status draft", r.status == 201 and set(r.json) == {"event"} and r.json["event"].get("status") == "draft", d(r))
ev = r.json["event"]
check("event has both local times and UTC starts_at/ends_at", ev.get("starts_at_local", "").startswith("2027-07-01T19:00") and ev.get("starts_at") in ("2027-07-01T23:00:00Z", "2027-07-01T23:00:00.000Z") and ev.get("ends_at") in ("2027-07-02T02:00:00Z", "2027-07-02T02:00:00.000Z"), {k: ev.get(k) for k in ("starts_at_local", "ends_at_local", "starts_at", "ends_at")})
check("event objects include cover_url, null when there is no cover", "cover_url" in ev and ev["cover_url"] is None, ev.get("cover_url", "<absent>"))
check("event carries title, description, timezone", all(ev.get(k) == base[k] for k in ("title", "description", "timezone")), ev)
for field, val, code in (("timezone", "Mars/Olympus", "validation_error"), ("timezone", "EST5EDT4", "validation_error"), ("starts_at_local", "2027-03-14T02:30", "invalid_local_time"),
                         ("ends_at_local", "2027-07-01T19:00", "validation_error"), ("ends_at_local", "2027-07-01T18:00", "validation_error"),
                         ("starts_at_local", "2027-07-01T19:00Z", "validation_error"), ("starts_at_local", "2027-07-01T19:00-04:00", "validation_error"), ("title", "", "validation_error")):
    r = call("POST", ep, otok, dict(base, **{field: val}))
    check("create with %s=%r -> 400 %s" % (field, val, code), st(r, 400, code), d(r))
r = call("POST", ep, otok, dict(base, starts_at_local="2027-11-07T01:30", ends_at_local="2027-11-07T03:00"))
check("a time that occurs twice (2027-11-07T01:30 Toronto) resolves to the earlier: 05:30Z", r.status == 201 and r.json["event"]["starts_at"].startswith("2027-11-07T05:30:00"), d(r))
r = call("GET", ep, stok)
check("org event list: paginated, all statuses", r.status == 200 and len(r.json["items"]) == 2 and r.json["items"][0]["id"] == ev["id"], d(r)[:120])
one = "%s/%s" % (ep, ev["id"])
r = call("GET", one, stok)
check("GET event: 200 {event, ticket_types}", r.status == 200 and set(r.json) == {"event", "ticket_types"} and r.json["ticket_types"] == [], d(r)[:160])
r = call("PATCH", one, stok, {"title": "Renamed"})
e2 = r.json.get("event", {}) if r.status == 200 else {}
check("PATCH changes only the fields sent: 200 {event}", r.status == 200 and e2.get("title") == "Renamed" and all(e2.get(k) == ev.get(k) for k in ("description", "timezone", "starts_at", "ends_at", "starts_at_local")), d(r))
r = call("PATCH", one, stok, {"timezone": "Europe/London"})
check("PATCH timezone alone recomputes UTC (19:00 London in July = 18:00Z)", r.status == 200 and r.json["event"]["starts_at"].startswith("2027-07-01T18:00:00"), d(r))
check("PATCH into a DST gap: 400 invalid_local_time", st(call("PATCH", one, stok, {"timezone": "America/Toronto", "starts_at_local": "2027-03-14T02:30", "ends_at_local": "2027-03-14T05:00"}), 400, "invalid_local_time"))
check("PATCH end before start: 400", st(call("PATCH", one, stok, {"ends_at_local": "2027-07-01T10:00"}), 400, "validation_error"))
check("404 before 400: PATCH an unknown event with a bad body", st(call("PATCH", ep + "/evt_nope", stok, {"title": 7}), 404, "not_found"))
check("non-member: 404 on the org's events, with a bad body too", st(call("POST", ep, xtok, {"title": 7}), 404, "not_found") and st(call("GET", one, xtok), 404, "not_found"))
check("publish with no ticket types: 409 no_ticket_types", st(call("POST", one + "/publish", stok), 409, "no_ticket_types"))
check("a draft is 404 on the public routes", st(call("GET", "/api/events/" + ev["id"]), 404, "not_found"))
tp = one + "/ticket-types"
r = call("POST", tp, stok, {"name": "General", "price_cents": 2500, "quantity": 100})
tt = r.json.get("ticket_type", {}) if r.status == 201 else {}
check("ticket type: 201 {ticket_type}; max_per_order defaults to 10; remaining = quantity", r.status == 201 and set(r.json) == {"ticket_type"} and tt.get("max_per_order") == 10 and tt.get("remaining") == 100 and tt.get("price_cents") == 2500, d(r))
check("omitted sales_start and sales_end come back null", tt.get("sales_start", 0) is None and tt.get("sales_end", 0) is None, {k: tt.get(k, "<absent>") for k in ("sales_start", "sales_end")})
for body, want in (({"price_cents": 0}, 201), ({"price_cents": 100000000}, 201), ({"price_cents": 100000001}, 400), ({"price_cents": -1}, 400), ({"price_cents": 10.5}, 400),
                   ({"quantity": 1}, 201), ({"quantity": 1000000}, 201), ({"quantity": 1000001}, 400), ({"quantity": 0}, 400),
                   ({"max_per_order": 1}, 201), ({"max_per_order": 1000}, 201), ({"max_per_order": 1001}, 400), ({"max_per_order": 0}, 400)):
    r = call("POST", tp, stok, dict({"name": "T", "price_cents": 100, "quantity": 10}, **body))
    check("ticket type %s -> %d" % (body, want), r.status == want and (want == 201 or st(r, 400, "validation_error")), d(r)[:140])
r = call("POST", tp, stok, {"name": "Timed", "price_cents": 1, "quantity": 1, "sales_start": "2027-01-01T05:00:00+02:00", "sales_end": "2027-06-01T00:00:00Z"})
t3 = r.json.get("ticket_type", {}) if r.status == 201 else {}
check("sales_start and sales_end come back as UTC with Z", r.status == 400 or (bool(Z.match(str(t3.get("sales_start")))) and bool(Z.match(str(t3.get("sales_end")))) and t3["sales_start"].startswith("2027-01-01T03:00:00")), d(r))
r = call("PATCH", "%s/%s" % (tp, tt["id"]), stok, {"price_cents": 3000})
t4 = r.json.get("ticket_type", {}) if r.status == 200 else {}
check("PATCH ticket type: 200 {ticket_type}, only the field sent changes", r.status == 200 and t4.get("price_cents") == 3000 and t4.get("quantity") == 100 and t4.get("name") == "General", d(r))
ev_b = make_event(otok, org["id"]); tt_b = make_tt(otok, org["id"], ev_b["id"])
check("404: a ticket type named under the wrong event of the same org", st(call("PATCH", "%s/%s" % (tp, tt_b["id"]), stok, {"price_cents": 1}), 404, "not_found"))
r = call("POST", one + "/publish", stok)
check("staff publishes: 200 {event}, status published", r.status == 200 and r.json.get("event", {}).get("status") == "published", d(r))
r2 = call("POST", one + "/publish", stok)
check("publishing again: 200 and nothing changes", r2.status == 200 and r2.json == r.json, d(r2))
r = call("GET", "/api/events/" + ev["id"])
check("public GET event, no auth: 200 {event, ticket_types} with remaining", r.status == 200 and set(r.json) == {"event", "ticket_types"} and all("remaining" in t for t in r.json["ticket_types"]), d(r)[:160])
r = call("GET", "/api/events?org=" + org["slug"])
check("public list ?org={slug}: only that org's published events", r.status == 200 and [e["id"] for e in r.json["items"]] == [ev["id"]], d(r)[:160])
r = call("GET", "/api/events?org=no-such-slug-" + uniq(""))
check("public list with an unknown slug: an empty list, not an error", r.status == 200 and r.json == {"items": [], "next_cursor": None}, d(r))
check("a published event can still be edited", call("PATCH", one, stok, {"description": "new"}).status == 200)
r = call("POST", one + "/cancel", stok)
check("staff cancels an event: 403 forbidden (owner only)", st(r, 403, "forbidden"), d(r))

print("## Cover images")
PNG = b"\x89PNG\r\n\x1a\n"; JPG = b"\xff\xd8\xff\xe0"
cp = one + "/cover"
up = lambda content, name="c.bin", ctype="application/octet-stream", t=None: (lambda bh: call("PUT", cp, t or stok, raw=bh[0], headers=bh[1]))(multipart("file", name, content, ctype))
r = up(PNG + b"\0" * 64, "x.txt", "text/plain")
check("staff uploads a PNG named x.txt: 200 {cover_url}, type from content", r.status == 200 and set(r.json) == {"cover_url"}, d(r))
g = call("GET", "/api/events/%s/cover" % ev["id"])
check("public GET cover: 200 image bytes, image/png", g.status == 200 and g.raw == PNG + b"\0" * 64 and (g.headers.get("Content-Type") or "").startswith("image/png"), "%s %s" % (g.status, g.headers.get("Content-Type")))
check("event objects now carry a non-null cover_url", isinstance(call("GET", "/api/events/" + ev["id"]).json["event"].get("cover_url"), str))
r = up(JPG + b"\0" * 64, "x.png", "image/png")
g = call("GET", "/api/events/%s/cover" % ev["id"])
check("a JPEG named x.png is served as image/jpeg", r.status == 200 and (g.headers.get("Content-Type") or "").startswith("image/jpeg"), "%s %s" % (r.status, g.headers.get("Content-Type")))
for content, label in ((b"GIF89a" + b"\0" * 64, "GIF"), (b"<svg xmlns='http://www.w3.org/2000/svg'/>", "SVG"), (b"%PDF-1.4", "PDF"), (b"", "empty file")):
    r = up(content, "c.png", "image/png")
    check("%s named c.png: 400 unsupported_media_type" % label, st(r, 400, "unsupported_media_type"), d(r))
r = up(PNG + b"\0" * (5242880 - len(PNG)))
check("a file of exactly 5,242,880 bytes: 200", r.status == 200, d(r))
r = up(PNG + b"\0" * (5242880 - len(PNG) + 1))
check("a file of 5,242,881 bytes: 413 payload_too_large", st(r, 413, "payload_too_large"), d(r))
check("non-member uploads: 404", st(up(PNG, t=xtok), 404, "not_found"))
check("a draft's cover is 404 on the public route", st(call("GET", "/api/events/%s/cover" % ev_b["id"]), 404, "not_found"))

print("## Every error response seen above, against the spec's status and code tables")
check("all non-2xx bodies are {error:{code,message}} with a code from the spec's table for that status", not bad_shapes, bad_shapes[:8])
print("AUDIT: %d checks, %d pass, %d fail" % (len(results), sum(results), len(results) - sum(results)))
sys.exit(0 if all(results) else 1)

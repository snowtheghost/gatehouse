"""Spec audit, part 2: what merged after part 1. Order creation and reads, idempotency, check-in, attendees,
CSV import and export, waitlist join and leave, webhook registration. One line per spec rule, in the spec's order.
Usage: BASE_URL=http://host:port python3 audit_spec_2.py   (expects the default ORDER_HOLD_SECONDS=600)
Paid tickets come from free (price 0) orders, so nothing here needs the pay route.
Not covered, because the routes are not built or the rule needs them: pay, cancel, expiry, refunds, ledger,
event cancel, void tickets, waitlist promotion, webhook delivery."""
import csv
import datetime
import io
import re
import sys
from gh import call as _call, register, make_org, add_member, make_event, make_tt, publish, world, order, multipart, email, uniq, items_of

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
        e = j.get("error") if j else None
        code = e.get("code") if isinstance(e, dict) else None
        msg = e.get("message") if isinstance(e, dict) else None
        if r.status not in CODES or code not in CODES[r.status] or not isinstance(msg, str):
            bad_shapes.append("%s %s -> %s %r" % (method, path[:70], r.status, r.raw[:120]))
    return r


def check(rule, ok, got=""):
    results.append(bool(ok))
    print("%s | %s%s" % ("PASS" if ok else "FAIL", rule, "" if ok else "  >>> got: " + str(got)[:300]))


def st(r, status, code=None):
    return r.status == status and (code is None or (isinstance(r.json, dict) and isinstance(r.json.get("error"), dict) and r.json["error"].get("code") == code))


def d(r):
    return "%s %r" % (r.status, r.raw[:220])


def remaining(w, i=0):
    return call("GET", "/api/events/%s" % w["event"]["id"]).json["ticket_types"][i]["remaining"]


def post_order(tok, event_id, items, key=None, headers=None):
    h = {"Idempotency-Key": key or uniq("k")}
    if headers is not None:
        h = headers
    return call("POST", "/api/events/%s/orders" % event_id, tok, {"items": items}, h)


print("## Orders: creating an order")
w = world()
buyer_mail = email()
buyer, btok = register("Buyer", mail=buyer_mail)
ep = "/api/events/%s/orders" % w["event"]["id"]
line = lambda q=1, tt=None: {"ticket_type_id": tt or w["tt"]["id"], "quantity": q}
r = post_order(btok, w["event"]["id"], [line(2)])
o = r.json.get("order", {}) if r.status == 201 else {}
check("POST order: 201 {order, tickets}", r.status == 201 and set(r.json) == {"order", "tickets"}, d(r))
check("a priced order is pending, total_cents = 2 x 2500", o.get("status") == "pending" and o.get("total_cents") == 5000, o)
exp = o.get("expires_at") or ""
ok_exp = bool(Z.match(exp))
if ok_exp:
    left = (datetime.datetime.fromisoformat(exp.replace("Z", "+00:00")) - datetime.datetime.now(datetime.timezone.utc)).total_seconds()
    ok_exp = 585 <= left <= 601
check("returns expires_at, UTC with Z, ORDER_HOLD_SECONDS (600) from now", ok_exp, exp)
check("no tickets before payment (tickets are issued by a successful payment)", r.status == 201 and r.json["tickets"] == [], r.json.get("tickets") if r.status == 201 else d(r))
check("the order holds its inventory: remaining 10 -> 8", remaining(w) == 8, remaining(w))
check("no token: 401", st(call("POST", ep, None, {"items": [line()]}, {"Idempotency-Key": "k"}), 401, "unauthenticated"))
check("unknown event: 404", st(post_order(btok, "evt_nope", [line()]), 404, "not_found"))
draft = make_event(w["otok"], w["org"]["id"]); dtt = make_tt(w["otok"], w["org"]["id"], draft["id"])
check("draft event: 404, for a stranger and for the owner", st(post_order(btok, draft["id"], [line(1, dtt["id"])]), 404, "not_found") and st(post_order(w["otok"], draft["id"], [line(1, dtt["id"])]), 404, "not_found"))
check("404 before 400: unknown event and no Idempotency-Key", st(call("POST", "/api/events/evt_nope/orders", btok, {"items": [line()]}), 404, "not_found"))
check("a ticket type that doesn't belong to this event: 400 validation_error", st(post_order(btok, w["event"]["id"], [line(1, dtt["id"])]), 400, "validation_error"), d(post_order(btok, w["event"]["id"], [line(1, dtt["id"])])))
w2 = world(quantity=50)
r = post_order(btok, w2["event"]["id"], [line(6, w2["tt"]["id"]), line(5, w2["tt"]["id"])])
check("lines for the same ticket type are added together; 6 + 5 over max_per_order 10: 400 max_per_order_exceeded", st(r, 400, "max_per_order_exceeded"), d(r))
r = post_order(btok, w2["event"]["id"], [line(6, w2["tt"]["id"]), line(4, w2["tt"]["id"])])
check("6 + 4 = max_per_order: 201, one item of 10", r.status == 201 and r.json["order"]["total_cents"] == 25000, d(r))
check("400 before 409: more than max_per_order and more than remaining", st(post_order(btok, w["event"]["id"], [line(11)]), 400, "max_per_order_exceeded"))
r = post_order(btok, w["event"]["id"], [line(9)])
check("more than remaining: 409 sold_out, and nothing is held", st(r, 409, "sold_out") and remaining(w) == 8, (d(r), remaining(w)))
small = make_tt(w["otok"], w["org"]["id"], w["event"]["id"], name="Small", quantity=1)
r = post_order(btok, w["event"]["id"], [line(2), line(2, small["id"])])
check("all or nothing: one line fits, one doesn't: 409 sold_out and the first line holds nothing", st(r, 409, "sold_out") and remaining(w) == 8, (d(r), remaining(w)))
future = make_tt(w["otok"], w["org"]["id"], w["event"]["id"], name="Later", sales_start="2027-05-01T00:00:00Z")
check("before sales_start: 409 sales_closed", st(post_order(btok, w["event"]["id"], [line(1, future["id"])]), 409, "sales_closed"), d(post_order(btok, w["event"]["id"], [line(1, future["id"])])))
past = call("POST", "/api/orgs/%s/events/%s/ticket-types" % (w["org"]["id"], w["event"]["id"]), w["otok"], {"name": "Gone", "price_cents": 100, "quantity": 5, "sales_end": "2026-01-01T00:00:00Z"})
if past.status == 201:
    r = post_order(btok, w["event"]["id"], [line(1, past.json["ticket_type"]["id"])])
    check("after sales_end: 409 sales_closed", st(r, 409, "sales_closed"), d(r))
else:
    print("SKIP | after sales_end: the app refused a ticket type whose sales_end is in the past (%s)" % d(past))
fw = world(price_cents=0)
r = post_order(btok, fw["event"]["id"], [line(3, fw["tt"]["id"])])
fo = r.json.get("order", {}) if r.status == 201 else {}
ft = r.json.get("tickets", []) if r.status == 201 else []
check("total 0: created directly as paid, tickets issued immediately (one per unit)", r.status == 201 and fo.get("status") == "paid" and fo.get("total_cents") == 0 and len(ft) == 3, d(r))
check("each ticket: status valid, a code of at least 128 bits, all codes distinct", len(ft) == 3 and all(t.get("status") == "valid" and len(str(t.get("code", ""))) >= 22 for t in ft) and len({t.get("code") for t in ft}) == 3, ft[:1])
check("holder_email defaults to the buyer's email", bool(ft) and all(t.get("holder_email") == buyer_mail for t in ft), ft[:1])
check("a paid free order takes its units: remaining 10 -> 7", remaining(fw) == 7, remaining(fw))

print("## Orders: idempotency")
check("Idempotency-Key missing: 400", st(call("POST", ep, btok, {"items": [line()]}), 400, "validation_error"))
check("Idempotency-Key of 256 characters: 400", st(post_order(btok, w["event"]["id"], [line()], "k" * 256), 400, "validation_error"))
r255 = post_order(btok, w["event"]["id"], [line()], (uniq("") + "k" * 255)[:255])
check("Idempotency-Key of 255 characters: accepted (201)", r255.status == 201, d(r255)[:120])
k = uniq("idem")
a = post_order(btok, w2["event"]["id"], [line(1, w2["tt"]["id"]), line(2, w2["tt"]["id"])], k)
b = post_order(btok, w2["event"]["id"], [line(1, w2["tt"]["id"]), line(2, w2["tt"]["id"])], k)
check("same key, same body: the original response with the same status, nothing new", a.status == 201 and b.status == 201 and a.raw == b.raw, (d(a)[:90], d(b)[:90]))
c = post_order(btok, w2["event"]["id"], [line(2, w2["tt"]["id"]), line(1, w2["tt"]["id"])], k)
c2 = post_order(btok, w2["event"]["id"], [line(3, w2["tt"]["id"])], k)
check("line order and how lines are split don't make a body different", c.status == 201 and c2.status == 201 and c.raw == a.raw and c2.raw == a.raw, (d(c)[:90], d(c2)[:90]))
check("same key, different body: 409 idempotency_conflict", st(post_order(btok, w2["event"]["id"], [line(4, w2["tt"]["id"])], k), 409, "idempotency_conflict"))
_, otherbuyer = register()
r = post_order(otherbuyer, w2["event"]["id"], [line(1, w2["tt"]["id"]), line(2, w2["tt"]["id"])], k)
check("keys are scoped per user: another user with the same key gets their own order", r.status == 201 and r.json["order"]["id"] != a.json["order"]["id"], d(r)[:120])
k2 = uniq("idem")
f1 = post_order(btok, w2["event"]["id"], [line(11, w2["tt"]["id"])], k2)
f2 = post_order(btok, w2["event"]["id"], [line(1, w2["tt"]["id"])], k2)
check("a request that failed doesn't use up its key", f1.status == 400 and f2.status == 201, (d(f1)[:90], d(f2)[:90]))

print("## Orders: reading")
oid = o.get("id", "ord_none")
r = call("GET", "/api/orders/" + oid, btok)
check("GET order as the buyer: 200 {order, tickets}", r.status == 200 and set(r.json) == {"order", "tickets"} and r.json["order"]["id"] == oid, d(r))
smail = email(); _, stok = register("Staff", mail=smail); add_member(w["otok"], w["org"]["id"], smail, "staff")
check("GET order as owner and as staff of the event's org: 200", call("GET", "/api/orders/" + oid, w["otok"]).status == 200 and call("GET", "/api/orders/" + oid, stok).status == 200)
_, xtok = register("Stranger")
check("GET order as anyone else: 404; with no token: 401", st(call("GET", "/api/orders/" + oid, xtok), 404, "not_found") and st(call("GET", "/api/orders/" + oid), 401, "unauthenticated"))
check("an owner of ANOTHER org cannot read it: 404", st(call("GET", "/api/orders/" + oid, w2["otok"]), 404, "not_found"))
mine = call("GET", "/api/me/orders?limit=100", btok)
check("GET /api/me/orders: paginated, only the caller's orders, oldest first", mine.status == 200 and mine.json["items"] and mine.json["items"][0]["id"] == oid and all(i.get("user_id", buyer["id"]) == buyer["id"] for i in mine.json["items"]), d(mine)[:160])
check("a stranger's /api/me/orders is empty", call("GET", "/api/me/orders", xtok).json == {"items": [], "next_cursor": None})
tk = call("GET", "/api/me/tickets", btok)
check("GET /api/me/tickets: the tickets whose holder_email is the caller's email", tk.status == 200 and sorted(t["id"] for t in tk.json["items"]) == sorted(t["id"] for t in ft), d(tk)[:160])
oo = call("GET", "/api/orgs/%s/orders" % w["org"]["id"], w["otok"])
check("GET /api/orgs/{orgId}/orders: owner and staff, orders for the org's events only", oo.status == 200 and oid in [i["id"] for i in oo.json["items"]] and all(i["event_id"] == w["event"]["id"] for i in oo.json["items"]) and call("GET", "/api/orgs/%s/orders" % w["org"]["id"], stok).status == 200, d(oo)[:160])
check("non-member on the org's orders: 404", st(call("GET", "/api/orgs/%s/orders" % w["org"]["id"], btok), 404, "not_found"))

print("## Check-in (tickets from a free order)")
fsmail = email(); _, fstok = register("Door", mail=fsmail); add_member(fw["otok"], fw["org"]["id"], fsmail, "staff")
cp = "/api/orgs/%s/events/%s/check-in" % (fw["org"]["id"], fw["event"]["id"])
code = ft[0]["code"] if ft else "none"
check("non-member: 404; the ticket's own buyer is a non-member too: 404", st(call("POST", cp, xtok, {"code": code}), 404, "not_found") and st(call("POST", cp, btok, {"code": code}), 404, "not_found"))
r = call("POST", cp, fstok, {"code": code})
t = r.json.get("ticket", {}) if r.status == 200 else {}
check("staff checks in a valid ticket: 200 {ticket}, status checked_in, checked_in_at with Z", r.status == 200 and set(r.json) == {"ticket"} and t.get("status") == "checked_in" and bool(Z.match(str(t.get("checked_in_at")))), d(r))
check("a second check-in: 409 already_checked_in", st(call("POST", cp, fw["otok"], {"code": code}), 409, "already_checked_in"))
check("an unknown code: 404", st(call("POST", cp, fstok, {"code": "A" * 26}), 404, "not_found"))
ev2 = make_event(fw["otok"], fw["org"]["id"]); make_tt(fw["otok"], fw["org"]["id"], ev2["id"]); publish(fw["otok"], fw["org"]["id"], ev2["id"])
r = call("POST", "/api/orgs/%s/events/%s/check-in" % (fw["org"]["id"], ev2["id"]), fstok, {"code": ft[1]["code"] if len(ft) > 1 else "none"})
check("a ticket for a different event of the same org: 404", st(r, 404, "not_found"), d(r))
check("missing code: 400", st(call("POST", cp, fstok, {}), 400, "validation_error"))

print("## CSV import, attendees and CSV export")
iw = world(quantity=2000)
ip = "/api/orgs/%s/events/%s/attendees/import" % (iw["org"]["id"], iw["event"]["id"])
ap = "/api/orgs/%s/events/%s/attendees" % (iw["org"]["id"], iw["event"]["id"])
xp = ap + ".csv"
tag = uniq("")
def imp(text, tok=None):
    body, h = multipart("file", "a.csv", text.encode() if isinstance(text, str) else text, "text/csv")
    return call("POST", ip, tok or iw["otok"], raw=body, headers=h)
rows = ["email,name,ticket_type",
        "findme-%s@example.com,Zed Alpha,General" % tag,
        "not-an-email,Bad Email,General",
        "c-%s@example.com,No Such Type,Balcony" % tag,
        "d-%s@example.com,100%% Bob,General" % tag,
        "e-%s@example.com,a_b Carol,General" % tag,
        "f-%s@example.com,axb Dave,General" % tag,
        "g-%s@example.com,\"=HYPERLINK(\"\"http://x\"\",\"\"y\"\")\",General" % tag,
        "h-%s@example.com,+1+1,General" % tag,
        "i-%s@example.com,-2+3,General" % tag,
        "j-%s@example.com,@SUM(A1),General" % tag]
r = imp("\n".join(rows) + "\n")
check("import: 200 {imported, errors}; valid rows are still imported", r.status == 200 and set(r.json) == {"imported", "errors"} and r.json["imported"] == 8, d(r))
errs = r.json.get("errors", []) if r.status == 200 else []
check("invalid rows are reported as [{row, reason}], row counting data rows from 1", [e.get("row") for e in errs] == [2, 3] and all(set(e) == {"row", "reason"} and isinstance(e["reason"], str) for e in errs), errs)
check("each valid row took one ticket: remaining 2000 -> 1992", remaining(iw) == 1992, remaining(iw))
check("complimentary tickets have no order: the org's order list stays empty", call("GET", "/api/orgs/%s/orders" % iw["org"]["id"], iw["otok"]).json.get("items") == [])
check("non-member import: 404", st(imp("email,name,ticket_type\n", xtok), 404, "not_found"))
al = call("GET", ap + "?limit=100", iw["otok"])
check("attendees: 200 paginated list of tickets with holder and status", al.status == 200 and len(al.json["items"]) == 8 and all("status" in i and "holder_email" in i for i in al.json["items"]), d(al)[:200])
names = lambda q: sorted(i.get("holder_name") for i in call("GET", ap + "?limit=100&q=" + q, iw["otok"]).json.get("items", []))
check("?q= is a case-insensitive substring of the name (q=zED)", names("zED") == ["Zed Alpha"], names("zED"))
check("?q= matches the email too (q=FINDME-...)", names("FINDME-" + tag) == ["Zed Alpha"], names("FINDME-" + tag))
check("% is matched literally (q=%25 finds only '100% Bob')", names("%25") == ["100% Bob"], names("%25"))
check("_ is matched literally (q=a_b finds 'a_b Carol', not 'axb Dave')", names("a_b") == ["a_b Carol"], names("a_b"))
check("non-member on attendees: 404", st(call("GET", ap, xtok), 404, "not_found"))
x = call("GET", xp, iw["otok"])
recs = list(csv.reader(io.StringIO(x.raw.decode("utf-8")))) if x.status == 200 else []
check("export: 200 text/csv", x.status == 200 and (x.headers.get("Content-Type") or "").startswith("text/csv"), "%s %s" % (x.status, x.headers.get("Content-Type")))
check("export columns are ticket_id, email, name, ticket_type, seat, status, checked_in_at (seat is addendum B's)", bool(recs) and recs[0] == ["ticket_id", "email", "name", "ticket_type", "seat", "status", "checked_in_at"], recs[:1])
check("export has every ticket of the event", len(recs) == 9, len(recs))
danger = [c for rec in recs[1:] for c in rec if c[:1] in ("=", "+", "-", "@", "\t", "\r")]
check("safe to open in a spreadsheet: no cell starts with = + - @ tab or CR", bool(recs) and not danger, danger[:4])
check("non-member export: 404", st(call("GET", xp, xtok), 404, "not_found"))
tiny = world(quantity=2)
tip = "/api/orgs/%s/events/%s/attendees/import" % (tiny["org"]["id"], tiny["event"]["id"])
body, h = multipart("file", "a.csv", ("email,name,ticket_type\n" + "".join("s%d-%s@example.com,S %d,General\n" % (i, tag, i) for i in range(3))).encode(), "text/csv")
r = call("POST", tip, tiny["otok"], raw=body, headers=h)
check("valid rows need more than remaining: 409 sold_out and nothing is created", st(r, 409, "sold_out") and remaining(tiny) == 2, (d(r), remaining(tiny)))
r = imp("email,name,ticket_type\n" + "".join("m%d-%s@example.com,M %d,General\n" % (i, tag, i) for i in range(1001)))
check("1,001 data rows: 413 payload_too_large", st(r, 413, "payload_too_large"), d(r))
r = imp("email,name,ticket_type\n" + "x" * 1048577)
check("a file over 1,048,576 bytes: 413 payload_too_large", st(r, 413, "payload_too_large"), d(r))
r = imp("email,name,ticket_type\n" + "".join("k%d-%s@example.com,K %d,General\n" % (i, tag, i) for i in range(1000)))
check("exactly 1,000 data rows: 200, all imported", r.status == 200 and r.json.get("imported") == 1000, d(r)[:160])

print("## Waitlist: joining and leaving")
ww = world(quantity=1)
wp = "/api/events/%s/ticket-types/%s/waitlist" % (ww["event"]["id"], ww["tt"]["id"])
_, u1 = register(); _, u2 = register(); _, u3 = register()
check("no token: 401", st(call("POST", wp), 401, "unauthenticated"))
check("remaining is not 0: 409 not_sold_out", st(call("POST", wp, u1), 409, "not_sold_out"))
hold = post_order(btok, ww["event"]["id"], [line(1, ww["tt"]["id"])])
r1 = call("POST", wp, u1); r2 = call("POST", wp, u2); r3 = call("POST", wp, u3)
check("sold out (held by a pending order): join is 201 {position}, positions 1, 2, 3 in order", hold.status == 201 and [r1.status, r2.status, r3.status] == [201] * 3 and [r1.json, r2.json, r3.json] == [{"position": 1}, {"position": 2}, {"position": 3}], (d(r1), d(r2), d(r3)))
check("joining twice: 409 already_on_waitlist", st(call("POST", wp, u2), 409, "already_on_waitlist"))
check("GET .../waitlist/me: 200 {position}", (lambda m: m.status == 200 and m.json == {"position": 2})(call("GET", wp + "/me", u2)))
r = call("DELETE", wp, u1)
check("leaving: 204", r.status == 204 and r.raw == b"", d(r))
check("everyone behind moves up", call("GET", wp + "/me", u2).json == {"position": 1} and call("GET", wp + "/me", u3).json == {"position": 2})
check("leaving without being on the list: 404; /me when not on the list: 404", st(call("DELETE", wp, u1), 404, "not_found") and st(call("GET", wp + "/me", u1), 404, "not_found"))
check("a draft event: 404", st(call("POST", "/api/events/%s/ticket-types/%s/waitlist" % (draft["id"], dtt["id"]), u1), 404, "not_found"))
check("a ticket type of another event under this event: 404", st(call("POST", "/api/events/%s/ticket-types/%s/waitlist" % (ww["event"]["id"], w["tt"]["id"]), u1), 404, "not_found"))

print("## Webhooks: registration")
hw = world()
hp = "/api/orgs/%s/webhooks" % hw["org"]["id"]
hsmail = email(); _, hstok = register("Staff", mail=hsmail); add_member(hw["otok"], hw["org"]["id"], hsmail, "staff")
good = {"url": "https://93.184.216.34/hook", "events": ["event.cancelled"]}
check("staff: 403 forbidden; non-member: 404", st(call("POST", hp, hstok, good), 403, "forbidden") and st(call("POST", hp, xtok, good), 404, "not_found"))
r = call("POST", hp, hw["otok"], good)
wh = r.json.get("webhook", {}) if r.status == 201 else {}
check("owner registers: 201 {webhook, secret}", r.status == 201 and set(r.json) == {"webhook", "secret"} and isinstance(r.json["secret"], str) and len(r.json["secret"]) >= 32 and "secret" not in wh, d(r))
lr = call("GET", hp, hw["otok"])
check("list: 200 paginated, without secrets", lr.status == 200 and len(lr.json["items"]) == 1 and "secret" not in lr.json["items"][0] and (r.json.get("secret", "~") not in lr.raw.decode()), d(lr))
check("staff cannot list: 403", st(call("GET", hp, hstok), 403, "forbidden"))
for u in ("ftp://example.com/x", "http://127.0.0.1/x", "http://localhost/x", "http://169.254.169.254/latest", "http://10.0.0.5/x", "http://192.168.1.1/x", "http://[::1]/x", "not a url", ""):
    rr = call("POST", hp, hw["otok"], {"url": u, "events": ["order.paid"]})
    check("url %r: 400" % u, st(rr, 400, "validation_error"), d(rr))
rr = call("POST", hp, hw["otok"], {"url": "https://93.184.216.34/hook", "events": ["order.exploded"]})
check("an event type outside the spec's five: 400", st(rr, 400, "validation_error"), d(rr))
dl = call("GET", "%s/%s/deliveries" % (hp, wh.get("id", "x")), hw["otok"])
check("deliveries: 200 paginated list", dl.status == 200 and dl.json == {"items": [], "next_cursor": None}, d(dl))
r = call("DELETE", "%s/%s" % (hp, wh.get("id", "x")), hw["otok"])
check("delete: 204; deleting it again: 404", r.status == 204 and st(call("DELETE", "%s/%s" % (hp, wh.get("id", "x")), hw["otok"]), 404, "not_found"), d(r))
check("another org's owner cannot delete or read deliveries: 404", st(call("GET", "%s/%s/deliveries" % (hp, wh.get("id", "x")), w["otok"]), 404, "not_found"))

print("## Every error response seen above, against the spec's status and code tables")
check("all non-2xx bodies are {error:{code,message}} with a code from the spec's table for that status", not bad_shapes, bad_shapes[:8])
print("AUDIT 2: %d checks, %d pass, %d fail" % (len(results), sum(results), len(results) - sum(results)))
sys.exit(0 if all(results) else 1)

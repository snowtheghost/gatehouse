"""Spec audit, part 4: refunds and the ledger. One line per spec rule, in the spec's order.
Usage: BASE_URL=http://host:port python3 audit_spec_4.py
Not covered: event cancel (piece 8), webhook delivery (test_08 on the fast instance covers it)."""
import csv
import io
import re
import sys
import uuid
from gh import three, call as _call, register, add_member, world, order, buy, email, uniq, items_of, multipart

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
        if r.status not in CODES or code not in CODES[r.status] or not isinstance(e.get("message") if isinstance(e, dict) else None, str):
            bad_shapes.append("%s %s -> %s %r" % (method, path[:70], r.status, r.raw[:120]))
    return r


def check(rule, ok, got=""):
    results.append(bool(ok))
    print("%s | %s%s" % ("PASS" if ok else "FAIL", rule, "" if ok else "  >>> got: " + str(got)[:300]))


def st(r, status, code=None):
    return r.status == status and (code is None or (isinstance(r.json, dict) and isinstance(r.json.get("error"), dict) and r.json["error"].get("code") == code))


def d(r):
    return "%s %r" % (r.status, r.raw[:220])


def remaining(w):
    return call("GET", "/api/events/%s" % w["event"]["id"]).json["ticket_types"][0]["remaining"]


def refund(tok, w, oid, tids, key=None, headers=None):
    h = {"Idempotency-Key": key or str(uuid.uuid4())} if headers is None else headers
    return call("POST", "/api/orgs/%s/orders/%s/refunds" % (w["org"]["id"], oid), tok, {"ticket_ids": tids}, h)


def ledger(w, q=""):
    return call("GET", "/api/orgs/%s/ledger%s" % (w["org"]["id"], q), w["otok"])


def status_of(oid, tok):
    return call("GET", "/api/orders/" + oid, tok).json["order"]["status"]


print("## Refunds: who, and the error order")
w = world(quantity=20, price_cents=700)
_, btok = register("Buyer")
smail = email(); _, stok = register("Staff", mail=smail); add_member(w["otok"], w["org"]["id"], smail, "staff")
_, xtok = register("Stranger")
o, tk = buy(btok, w, 3)
ids = [t["id"] for t in tk]
other = world(price_cents=700)
oo, otk = buy(btok, other, 1)
check("no token: 401", st(refund(None, w, o["id"], ids[:1]), 401, "unauthenticated"))
check("non-member (the buyer included): 404", st(refund(xtok, w, o["id"], ids[:1]), 404, "not_found") and st(refund(btok, w, o["id"], ids[:1]), 404, "not_found"))
check("staff: 403 forbidden (owner only)", st(refund(stok, w, o["id"], ids[:1]), 403, "forbidden"))
check("an order of another org named under this org: 404", st(refund(w["otok"], w, oo["id"], [otk[0]["id"]]), 404, "not_found"))
check("404 before 403: staff, unknown order", st(refund(stok, w, "ord_nope", ids[:1]), 404, "not_found"))
check("403 before 400: staff, no Idempotency-Key", st(refund(stok, w, o["id"], ids[:1], headers={}), 403, "forbidden"))
check("Idempotency-Key missing: 400", st(refund(w["otok"], w, o["id"], ids[:1], headers={}), 400, "validation_error"))
check("ticket_ids not a list: 400", st(call("POST", "/api/orgs/%s/orders/%s/refunds" % (w["org"]["id"], o["id"]), w["otok"], {"ticket_ids": "x"}, {"Idempotency-Key": uniq("k")}), 400, "validation_error"))
check("ticket_ids empty: 400", st(refund(w["otok"], w, o["id"], []), 400, "validation_error"))
check("a ticket from another order: 400, and nothing is refunded", st(refund(w["otok"], w, o["id"], [ids[0], otk[0]["id"]]), 400, "validation_error") and status_of(o["id"], btok) == "paid")
pend = order(btok, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 1}]).json["order"]
check("an order that is not paid: 409 invalid_order_state (D9)", st(refund(w["otok"], w, pend["id"], ["x"]), 409, "invalid_order_state"))
L0 = ledger(w).json

print("## Refunds: what a refund does")
check("before any refund the ledger has one payment entry for the order total, gross 2100, refunded 0, net 2100", [(e["type"], e["amount_cents"]) for e in L0["items"]] == [("payment", 2100)] and three(L0["summary"]) == {"gross_cents": 2100, "refunded_cents": 0, "net_cents": 2100}, L0)
key = str(uuid.uuid4())
r = refund(w["otok"], w, o["id"], [ids[0]], key)
rf = r.json.get("refund", {}) if r.status == 201 else {}
check("owner refunds one ticket: 201 {refund, order}", r.status == 201 and set(r.json) == {"refund", "order"}, d(r))
check("the amount is the sum of those tickets' prices (700)", rf.get("amount_cents") == 700, rf)
check("the order becomes partially_refunded", r.status == 201 and r.json["order"]["status"] == "partially_refunded" and status_of(o["id"], btok) == "partially_refunded")
g = call("GET", "/api/orders/" + o["id"], btok).json
check("the refunded ticket is void, the others stay valid", sorted((t["id"], t["status"]) for t in g["tickets"]) == sorted([(ids[0], "void"), (ids[1], "valid"), (ids[2], "valid")]), [(t["id"][-4:], t["status"]) for t in g["tickets"]])
check("its inventory is released: remaining 16 -> 17", remaining(w) == 17, remaining(w))
r2 = refund(w["otok"], w, o["id"], [ids[0]], key)
check("the same key again: the original response, same status", r2.status == 201 and r2.raw == r.raw, d(r2)[:120])
L1 = ledger(w).json
check("...and it never refunds twice: one refund entry of 700, refunded 700, gross unchanged, net 1400", [(e["type"], e["amount_cents"]) for e in L1["items"]] == [("payment", 2100), ("refund", 700)] and three(L1["summary"]) == {"gross_cents": 2100, "refunded_cents": 700, "net_cents": 1400} and remaining(w) == 17, L1)
check("the same key with other tickets: 409 idempotency_conflict", st(refund(w["otok"], w, o["id"], [ids[1]], key), 409, "idempotency_conflict"))
check("a ticket that is already void: 409 already_refunded", st(refund(w["otok"], w, o["id"], [ids[0]]), 409, "already_refunded"))
check("one void and one valid: 409 already_refunded, and nothing is refunded", st(refund(w["otok"], w, o["id"], [ids[0], ids[1]]), 409, "already_refunded") and ledger(w).json["summary"]["refunded_cents"] == 700)
ci = call("POST", "/api/orgs/%s/events/%s/check-in" % (w["org"]["id"], w["event"]["id"]), w["otok"], {"code": tk[1]["code"]})
check("a checked-in ticket: 409 ticket_checked_in", ci.status == 200 and st(refund(w["otok"], w, o["id"], [ids[1]]), 409, "ticket_checked_in"), d(ci))
check("one checked-in and one valid: 409, and nothing is refunded", st(refund(w["otok"], w, o["id"], [ids[1], ids[2]]), 409, "ticket_checked_in") and ledger(w).json["summary"]["refunded_cents"] == 700)
check("a void ticket cannot be checked in: 409 ticket_void", st(call("POST", "/api/orgs/%s/events/%s/check-in" % (w["org"]["id"], w["event"]["id"]), w["otok"], {"code": tk[0]["code"]}), 409, "ticket_void"))
k2 = str(uuid.uuid4())
f1 = refund(w["otok"], w, o["id"], [ids[0]], k2)
f2 = refund(w["otok"], w, o["id"], [ids[2]], k2)
check("a refund that failed doesn't use up its key", f1.status == 409 and f2.status == 201, (d(f1)[:80], d(f2)[:80]))
check("the order stays partially_refunded while a ticket (the checked-in one) is not void", status_of(o["id"], btok) == "partially_refunded")
o2, tk2 = buy(btok, w, 2)
r = refund(w["otok"], w, o2["id"], [t["id"] for t in tk2])
check("refunding every ticket: the order becomes refunded, amount 1400", r.status == 201 and r.json["order"]["status"] == "refunded" and r.json["refund"]["amount_cents"] == 1400, d(r))
check("a refunded order cannot be refunded again: 409", refund(w["otok"], w, o2["id"], [tk2[0]["id"]]).status == 409)
check("paying or cancelling a refunded order: 409 invalid_order_state", st(call("POST", "/api/orders/%s/pay" % o2["id"], btok, {"card_number": "4242424242424242"}), 409, "invalid_order_state") and st(call("POST", "/api/orders/%s/cancel" % o2["id"], btok), 409, "invalid_order_state"))

print("## Ledger")
L = ledger(w).json
check("GET ledger: 200 {items, next_cursor, summary}", set(L) == {"items", "next_cursor", "summary"}, sorted(L))
check("entries carry type, amount_cents, the order, and created_at with Z; oldest first", [(e["type"], e["amount_cents"]) for e in L["items"]] == [("payment", 2100), ("refund", 700), ("refund", 700), ("payment", 1400), ("refund", 1400)] and all(Z.match(str(e.get("created_at"))) and e.get("order_id") in (o["id"], o2["id"]) for e in L["items"]), [(e["type"], e["amount_cents"]) for e in L["items"]])
check("summary: gross = every order ever paid (3500), refunded = every voided ticket's price (2800), net = gross - refunded", three(L["summary"]) == {"gross_cents": 3500, "refunded_cents": 2800, "net_cents": 700}, L["summary"])
p1 = ledger(w, "?limit=2").json
p2 = ledger(w, "?limit=2&cursor=" + (p1["next_cursor"] or "x")).json
check("the summary covers the whole org on every page", len(p1["items"]) == 2 and isinstance(p1["next_cursor"], str) and p1["summary"] == L["summary"] and p2.get("summary") == L["summary"] and [e["id"] for e in p1["items"] + p2["items"]] == [e["id"] for e in L["items"][:4]], (p1["summary"], p2.get("summary")))
check("staff: 403; non-member: 404; no token: 401", st(call("GET", "/api/orgs/%s/ledger" % w["org"]["id"], stok), 403, "forbidden") and st(call("GET", "/api/orgs/%s/ledger" % w["org"]["id"], xtok), 404, "not_found") and st(call("GET", "/api/orgs/%s/ledger" % w["org"]["id"]), 401, "unauthenticated"))
check("another org's ledger shows only its own entries", [(e["type"], e["amount_cents"]) for e in ledger(other).json["items"]] == [("payment", 700)])
for m in ("PUT", "PATCH", "DELETE", "POST"):
    rr = _call(m, "/api/orgs/%s/ledger" % w["org"]["id"], w["otok"], body={"amount_cents": 1})
    check("%s on the ledger changes nothing (got %d)" % (m, rr.status), rr.status in (404, 405) and ledger(w).json["summary"] == L["summary"], d(rr))
fw = world(price_cents=0, quantity=1)
fo, ftk = buy(btok, fw, 1)
check("a free order writes no ledger entry", (lambda j: j["items"] == [] and j["next_cursor"] is None and three(j["summary"]) == {"gross_cents": 0, "refunded_cents": 0, "net_cents": 0})(ledger(fw).json), ledger(fw).json)
body, h = multipart("file", "a.csv", ("email,name,ticket_type\ncomp-%s@example.com,Comp,General\n" % uniq("")).encode(), "text/csv")
imp = call("POST", "/api/orgs/%s/events/%s/attendees/import" % (w["org"]["id"], w["event"]["id"]), w["otok"], raw=body, headers=h)
check("a CSV import writes no ledger entry", imp.status == 200 and imp.json.get("imported") == 1 and ledger(w).json["summary"] == L["summary"], d(imp))

print("## Refunds release to the waitlist first")
_, a = register(); _, b = register()
wl = "/api/events/%s/ticket-types/%s/waitlist" % (fw["event"]["id"], fw["tt"]["id"])
ja = call("POST", wl, a); jb = call("POST", wl, b)
r = refund(fw["otok"], fw, fo["id"], [ftk[0]["id"]])
ao = items_of(call("GET", "/api/me/orders", a)); bo = items_of(call("GET", "/api/me/orders", b))
check("refund on a sold-out FREE ticket type: 201 amount 0, and the first in line gets an order that is paid at once", ja.status == 201 and jb.status == 201 and r.status == 201 and r.json["refund"]["amount_cents"] == 0 and [x["status"] for x in ao] == ["paid"] and bo == [], (d(r)[:100], ao, bo))
at = items_of(call("GET", "/api/me/tickets", a))
check("...with its ticket issued, and they are off the waitlist", len(at) == 1 and at[0]["status"] == "valid" and st(call("GET", wl + "/me", a), 404, "not_found") and call("GET", wl + "/me", b).json == {"position": 1}, at)
Lf = ledger(fw).json
check("the refund of a free ticket writes one refund entry of 0 and no payment entry; the summary stays 0 (D10)", [(e["type"], e["amount_cents"]) for e in Lf["items"]] == [("refund", 0)] and three(Lf["summary"]) == {"gross_cents": 0, "refunded_cents": 0, "net_cents": 0}, Lf)
pw = world(quantity=2, price_cents=500)
o3, tk3 = buy(btok, pw, 2)
wl3 = "/api/events/%s/ticket-types/%s/waitlist" % (pw["event"]["id"], pw["tt"]["id"])
us = [register()[1] for _ in range(3)]
for u in us:
    call("POST", wl3, u)
r = refund(pw["otok"], pw, o3["id"], [t["id"] for t in tk3])
got = [[x["status"] for x in items_of(call("GET", "/api/me/orders", u))] for u in us]
check("refunding 2 tickets with 3 people waiting: each released unit promotes one person, in order", r.status == 201 and got == [["pending"], ["pending"], []], got)
check("...and nothing goes back on public sale: remaining 0", remaining(pw) == 0, remaining(pw))

print("## CSV export shows every ticket in every status")
x = call("GET", "/api/orgs/%s/events/%s/attendees.csv" % (w["org"]["id"], w["event"]["id"]), w["otok"])
recs = list(csv.reader(io.StringIO(x.raw.decode("utf-8")))) if x.status == 200 else []
by = {rec[0]: rec for rec in recs[1:]}
check("export has valid, void and checked_in tickets, with checked_in_at only on the checked-in one", x.status == 200 and len(recs) == 7 and recs[0][5:] == ["status", "checked_in_at"] and by.get(ids[0], [""] * 7)[5] == "void" and by.get(ids[1], [""] * 7)[5] == "checked_in" and bool(Z.match(by.get(ids[1], [""] * 7)[6])) and by.get(ids[0], [""] * 7)[6] == "" and sorted(rec[5] for rec in recs[1:]) == ["checked_in", "valid", "void", "void", "void", "void"], [rec[4:] for rec in recs[1:]])

print("## Every error response seen above, against the spec's status and code tables")
check("all non-2xx bodies are {error:{code,message}} with a code from the spec's table for that status", not bad_shapes, bad_shapes[:8])
print("AUDIT 4: %d checks, %d pass, %d fail" % (len(results), sum(results), len(results) - sum(results)))
sys.exit(0 if all(results) else 1)

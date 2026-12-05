"""Spec audit, part 3: paying and cancelling orders. One line per spec rule, in the spec's order.
Usage: BASE_URL=http://host:port python3 audit_spec_3.py
With ORDER_HOLD_SECONDS <= 5 (the fast instance) it also checks the rules about an order past expires_at.
Not covered: the payment ledger entry (the ledger route is piece 6), refunds, event cancel, webhook delivery."""
import os
import re
import sys
import time
from gh import call as _call, register, add_member, world, order, email, uniq, items_of, GOOD_CARD, DECLINE_CARD

HOLD = int(os.environ.get("ORDER_HOLD_SECONDS", "600"))
CODES = {400: {"validation_error", "invalid_local_time", "invalid_card", "max_per_order_exceeded", "unsupported_media_type"},
         401: {"unauthenticated"}, 402: {"payment_declined"}, 403: {"forbidden"}, 404: {"not_found"},
         409: {"email_taken", "slug_taken", "already_member", "last_owner", "no_ticket_types", "event_cancelled", "quantity_below_sold",
               "sold_out", "sales_closed", "idempotency_conflict", "invalid_order_state", "already_refunded", "ticket_checked_in",
               "not_sold_out", "already_on_waitlist", "already_checked_in", "ticket_void"},
         413: {"payload_too_large"}, 429: {"rate_limited"}}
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


def new_order(tok, w, q=1):
    r = order(tok, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": q}])
    assert r.status == 201, r
    return r.json["order"]


pay = lambda oid, tok, card=GOOD_CARD: call("POST", "/api/orders/%s/pay" % oid, tok, {"card_number": card})
cancel = lambda oid, tok: call("POST", "/api/orders/%s/cancel" % oid, tok)

print("## Who can pay or cancel (domain model: 'Their own only')")
w = world()
bmail = email(); buyer, btok = register("Buyer", mail=bmail)
smail = email(); _, stok = register("Staff", mail=smail); add_member(w["otok"], w["org"]["id"], smail, "staff")
_, xtok = register("Stranger")
o = new_order(btok, w, 2)
check("no token: 401 on pay and on cancel", st(pay(o["id"], None), 401, "unauthenticated") and st(cancel(o["id"], None), 401, "unauthenticated"))
check("unknown order: 404 on pay and on cancel", st(pay("ord_nope", btok), 404, "not_found") and st(cancel("ord_nope", btok), 404, "not_found"))
check("someone who can't see the order: 404 on pay and on cancel", st(pay(o["id"], xtok), 404, "not_found") and st(cancel(o["id"], xtok), 404, "not_found"))
check("owner and staff of the event's org can see it, so paying one that isn't theirs is 403", st(pay(o["id"], w["otok"]), 403, "forbidden") and st(pay(o["id"], stok), 403, "forbidden"), (d(pay(o["id"], w["otok"])), d(pay(o["id"], stok))))
check("...and cancelling one that isn't theirs is 403", st(cancel(o["id"], w["otok"]), 403, "forbidden") and st(cancel(o["id"], stok), 403, "forbidden"))
check("404 before 400: a stranger pays with an invalid card", st(pay(o["id"], xtok, "1234"), 404, "not_found"))
check("403 before 400: the org owner pays someone else's order with an invalid card", st(pay(o["id"], w["otok"], "1234"), 403, "forbidden"))
check("after all of that the order is still pending and still holds 2", call("GET", "/api/orders/" + o["id"], btok).json["order"]["status"] == "pending" and remaining(w) == 8, remaining(w))

print("## Mock payments")
for bad in ("1234", "", "4242 4242 4242 4242", "42424242424242420", 4242424242424242, None, ["4242424242424242"]):
    r = pay(o["id"], btok, bad)
    check("card_number %r: 400 invalid_card" % (bad,), st(r, 400, "invalid_card"), d(r))
r = call("POST", "/api/orders/%s/pay" % o["id"], btok, {})
check("card_number missing: 400 (invalid_card or validation_error)", r.status == 400, d(r))
r = pay(o["id"], btok, DECLINE_CARD)
check("card 4000000000000002: 402 payment_declined", st(r, 402, "payment_declined"), d(r))
g = call("GET", "/api/orders/" + o["id"], btok).json
check("...and the order stays pending, no tickets, nothing of the card kept, still holding 2", g["order"]["status"] == "pending" and g["tickets"] == [] and g["order"].get("card_last4") is None and remaining(w) == 8, g["order"])
r = pay(o["id"], btok)
po = r.json.get("order", {}) if r.status == 200 else {}
pt = r.json.get("tickets", []) if r.status == 200 else []
check("card 4242424242424242: 200 {order, tickets}, status paid", r.status == 200 and set(r.json) == {"order", "tickets"} and po.get("status") == "paid", d(r))
check("one ticket per unit bought, status valid, distinct codes of at least 128 bits", len(pt) == 2 and all(t.get("status") == "valid" and len(str(t.get("code", ""))) >= 22 for t in pt) and len({t.get("code") for t in pt}) == 2, pt[:1])
check("holder_email defaults to the buyer's email", bool(pt) and all(t.get("holder_email") == bmail for t in pt), pt[:1])
check("the full card number is nowhere in the response; card_last4 is 4242", GOOD_CARD not in r.raw.decode() and po.get("card_last4") == "4242", po.get("card_last4"))
check("paid units stay taken: remaining is still 8", remaining(w) == 8, remaining(w))
check("the full card number is not in GET order, /me/orders or the org's order list", all(GOOD_CARD not in call("GET", p, t).raw.decode() for p, t in (("/api/orders/" + o["id"], btok), ("/api/me/orders", btok), ("/api/orgs/%s/orders" % w["org"]["id"], w["otok"]))))
check("paying a paid order: 409 invalid_order_state, also with the declining card", st(pay(o["id"], btok), 409, "invalid_order_state") and st(pay(o["id"], btok, DECLINE_CARD), 409, "invalid_order_state"), d(pay(o["id"], btok, DECLINE_CARD)))
check("400 before 409: a paid order and an invalid card", st(pay(o["id"], btok, "1234"), 400, "invalid_card"))
check("paying twice issued nothing more: the order still has 2 tickets, /me/tickets has 2", len(call("GET", "/api/orders/" + o["id"], btok).json["tickets"]) == 2 and len(items_of(call("GET", "/api/me/tickets", btok))) == 2)
check("the tickets can be seen by the buyer, the owner and staff through GET order", all(len(call("GET", "/api/orders/" + o["id"], t).json["tickets"]) == 2 for t in (btok, w["otok"], stok)))

print("## Cancellation")
check("cancelling a paid order: 409 invalid_order_state", st(cancel(o["id"], btok), 409, "invalid_order_state"))
o2 = new_order(btok, w, 3)
check("a new pending order holds 3: remaining 8 -> 5", remaining(w) == 5, remaining(w))
r = cancel(o2["id"], btok)
check("cancel a pending order: 200 {order}, status cancelled", r.status == 200 and set(r.json) == {"order"} and r.json["order"]["status"] == "cancelled", d(r))
check("its inventory is released immediately: remaining 5 -> 8", remaining(w) == 8, remaining(w))
check("cancelling again: 409 invalid_order_state", st(cancel(o2["id"], btok), 409, "invalid_order_state"))
check("paying a cancelled order: 409 invalid_order_state", st(pay(o2["id"], btok), 409, "invalid_order_state"))
fw = world(price_cents=0)
fo = new_order(btok, fw, 1)
check("a free order is already paid: pay and cancel are 409 invalid_order_state", fo["status"] == "paid" and st(pay(fo["id"], btok), 409, "invalid_order_state") and st(cancel(fo["id"], btok), 409, "invalid_order_state"))

print("## Released inventory goes to the waitlist first")
ww = world(quantity=1)
wl = "/api/events/%s/ticket-types/%s/waitlist" % (ww["event"]["id"], ww["tt"]["id"])
_, a = register(); _, b = register(); _, pub = register()
h = new_order(btok, ww, 1)
call("POST", wl, a); call("POST", wl, b)
cancel(h["id"], btok)
ao = items_of(call("GET", "/api/me/orders", a)); bo = items_of(call("GET", "/api/me/orders", b))
check("cancel with a waitlist: the first in line gets a pending order for 1 ticket; the second gets nothing", [(x["status"], [i["quantity"] for i in x["items"]]) for x in ao] == [("pending", [1])] and bo == [], (ao, bo))
check("they are removed from the waitlist and the next person moves up", st(call("GET", wl + "/me", a), 404, "not_found") and call("GET", wl + "/me", b).json == {"position": 1})
check("the seat is not on public sale while it is held for them: remaining 0, a public order is 409 sold_out", remaining(ww) == 0 and st(order(pub, ww["event"]["id"], [{"ticket_type_id": ww["tt"]["id"], "quantity": 1}]), 409, "sold_out"))
check("the promoted person can pay their order: 200, one ticket", (lambda r: r.status == 200 and len(r.json["tickets"]) == 1)(pay(ao[0]["id"], a)) if ao else False)
w3 = world(quantity=1)
wl3 = "/api/events/%s/ticket-types/%s/waitlist" % (w3["event"]["id"], w3["tt"]["id"])
_, a3 = register(); _, b3 = register()
h3 = new_order(btok, w3, 1)
call("POST", wl3, a3); call("POST", wl3, b3)
cancel(h3["id"], btok)
a3o = items_of(call("GET", "/api/me/orders", a3))
if a3o:
    cancel(a3o[0]["id"], a3)
b3o = items_of(call("GET", "/api/me/orders", b3))
check("if a promoted order is cancelled, the next person in line is promoted", [x["status"] for x in b3o] == ["pending"] and st(call("GET", wl3 + "/me", b3), 404, "not_found"), b3o)
if b3o:
    cancel(b3o[0]["id"], b3)
check("released inventory goes back on public sale only when the waitlist is empty: now remaining is 1", remaining(w3) == 1, remaining(w3))
# Not checked here: promotion on a free ticket type (the order is created paid). A free ticket type can only be
# sold out by paid orders, so releasing a seat on it needs a refund, which is piece 6.

if HOLD <= 5:
    print("## Past expires_at (ORDER_HOLD_SECONDS=%d)" % HOLD)
    we = world(quantity=2)
    e1 = new_order(btok, we, 1); e2 = new_order(btok, we, 1)
    time.sleep(HOLD + 0.3)
    r1 = pay(e1["id"], btok); r2 = cancel(e2["id"], btok)
    check("paying just after expires_at: 409 invalid_order_state", st(r1, 409, "invalid_order_state"), d(r1))
    check("cancelling just after expires_at: 409 invalid_order_state", st(r2, 409, "invalid_order_state"), d(r2))
    time.sleep(2.5)
    check("unpaid orders past expires_at become expired", [call("GET", "/api/orders/" + x["id"], btok).json["order"]["status"] for x in (e1, e2)] == ["expired", "expired"])
    check("and their inventory is released: remaining 2", remaining(we) == 2, remaining(we))
else:
    print("SKIP | the rules about an order past expires_at need ORDER_HOLD_SECONDS <= 5 (run against the fast instance)")

print("## Every error response seen above, against the spec's status and code tables")
check("all non-2xx bodies are {error:{code,message}} with a code from the spec's table for that status", not bad_shapes, bad_shapes[:8])
print("AUDIT 3: %d checks, %d pass, %d fail" % (len(results), sum(results), len(results) - sum(results)))
sys.exit(0 if all(results) else 1)

"""Spec audit, part 5: cancelling an event. One line per spec rule.
Usage: BASE_URL=http://host:port python3 audit_spec_5.py
Not covered: delivery of event.cancelled and order.refunded (test_08 on the fast instance)."""
import csv
import io
import sys
import uuid
from gh import three, call as _call, register, add_member, make_event, make_tt, publish, world, order, buy, email, uniq, items_of, multipart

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


def ev_path(w, tail=""):
    return "/api/orgs/%s/events/%s%s" % (w["org"]["id"], w["event"]["id"], tail)


def ledger(w):
    return call("GET", "/api/orgs/%s/ledger?limit=100" % w["org"]["id"], w["otok"]).json


def get_order(oid, tok):
    return call("GET", "/api/orders/" + oid, tok).json


print("## Who can cancel, and the error order")
w = world(quantity=10, price_cents=700)
smail = email(); _, stok = register("Staff", mail=smail); add_member(w["otok"], w["org"]["id"], smail, "staff")
_, xtok = register("Stranger")
bmail = email(); _, btok = register("Buyer", mail=bmail)
check("no token: 401", st(call("POST", ev_path(w, "/cancel")), 401, "unauthenticated"))
check("non-member: 404", st(call("POST", ev_path(w, "/cancel"), xtok), 404, "not_found"))
check("staff: 403 forbidden (owner only)", st(call("POST", ev_path(w, "/cancel"), stok), 403, "forbidden"))
other = world()
check("an event of another org named under this org: 404", st(call("POST", "/api/orgs/%s/events/%s/cancel" % (w["org"]["id"], other["event"]["id"]), w["otok"]), 404, "not_found"))
check("unknown event: 404, for the owner and for staff (404 before 403)", st(call("POST", "/api/orgs/%s/events/evt_nope/cancel" % w["org"]["id"], w["otok"]), 404, "not_found") and st(call("POST", "/api/orgs/%s/events/evt_nope/cancel" % w["org"]["id"], stok), 404, "not_found"))
check("there is no way to delete an event", _call("DELETE", ev_path(w), w["otok"]).status in (404, 405) and call("GET", ev_path(w), w["otok"]).status == 200)

print("## The cascade")
# a second, cheaper ticket type; orders in every state; a comp ticket; a waitlist
tt2 = make_tt(w["otok"], w["org"]["id"], w["event"]["id"], name="Cheap", price_cents=300, quantity=1)
o_paid, t_paid = buy(btok, w, 2)                                    # paid, both valid: 1400
o_part, t_part = buy(btok, w, 3)                                    # one refunded before, one checked in, one valid: 2100
rf = call("POST", "/api/orgs/%s/orders/%s/refunds" % (w["org"]["id"], o_part["id"]), w["otok"], {"ticket_ids": [t_part[0]["id"]]}, {"Idempotency-Key": str(uuid.uuid4())})
ci = call("POST", ev_path(w, "/check-in"), w["otok"], {"code": t_part[1]["code"]})
o_ref, t_ref = buy(btok, w, 1)                                      # fully refunded before: 700
rf2 = call("POST", "/api/orgs/%s/orders/%s/refunds" % (w["org"]["id"], o_ref["id"]), w["otok"], {"ticket_ids": [t_ref[0]["id"]]}, {"Idempotency-Key": str(uuid.uuid4())})
o_pend = order(btok, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 1}]).json["order"]
o_canc = order(btok, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 1}]).json["order"]
call("POST", "/api/orders/%s/cancel" % o_canc["id"], btok)
r2 = order(btok, w["event"]["id"], [{"ticket_type_id": tt2["id"], "quantity": 1}])   # holds the only Cheap seat
o_cheap = r2.json["order"]
_, wa = register(); _, wb = register()
wl = "/api/events/%s/ticket-types/%s/waitlist" % (w["event"]["id"], tt2["id"])
ja = call("POST", wl, wa); jb = call("POST", wl, wb)
body, h = multipart("file", "a.csv", ("email,name,ticket_type\ncomp-%s@example.com,Comp Guest,General\n" % uniq("")).encode(), "text/csv")
imp = call("POST", ev_path(w, "/attendees/import"), w["otok"], raw=body, headers=h)
L0 = ledger(w)
check("setup: refund, check-in, waitlist joins and import all worked; ledger gross 4200, refunded 1400", rf.status == 201 and ci.status == 200 and rf2.status == 201 and ja.status == 201 and jb.status == 201 and imp.status == 200 and three(L0["summary"]) == {"gross_cents": 4200, "refunded_cents": 1400, "net_cents": 2800}, (rf.status, ci.status, rf2.status, ja.status, jb.status, imp.status, L0["summary"]))
r = call("POST", ev_path(w, "/cancel"), w["otok"])
check("owner cancels: 200 {event}, status cancelled", r.status == 200 and set(r.json) == {"event"} and r.json["event"]["status"] == "cancelled", d(r))
att = items_of(call("GET", ev_path(w, "/attendees?limit=100"), w["otok"]))
check("every ticket that wasn't already void is void now, the checked-in one and the complimentary one included (7 tickets)", len(att) == 7 and all(t["status"] == "void" for t in att), [(t.get("holder_name"), t["status"]) for t in att])
gp = get_order(o_paid["id"], btok); gpart = get_order(o_part["id"], btok); gref = get_order(o_ref["id"], btok)
check("a paid order becomes refunded, its tickets void", gp["order"]["status"] == "refunded" and all(t["status"] == "void" for t in gp["tickets"]), gp["order"]["status"])
check("a partially refunded order becomes refunded, its checked-in ticket void too", gpart["order"]["status"] == "refunded" and all(t["status"] == "void" for t in gpart["tickets"]), (gpart["order"]["status"], [t["status"] for t in gpart["tickets"]]))
check("an order that was already refunded stays refunded", gref["order"]["status"] == "refunded")
check("pending orders are cancelled", get_order(o_pend["id"], btok)["order"]["status"] == "cancelled" and get_order(o_cheap["id"], btok)["order"]["status"] == "cancelled", (get_order(o_pend["id"], btok)["order"]["status"], get_order(o_cheap["id"], btok)["order"]["status"]))
check("an order cancelled before stays cancelled", get_order(o_canc["id"], btok)["order"]["status"] == "cancelled")
L1 = ledger(w)
new = L1["items"][len(L0["items"]):]
check("refunds every ticket that was paid for, with ledger entries: one refund entry per order, 1400 and 1400 (the complimentary ticket adds none)", sorted((e["type"], e["amount_cents"], e["order_id"]) for e in new) == sorted([("refund", 1400, o_paid["id"]), ("refund", 1400, o_part["id"])]), [(e["type"], e["amount_cents"]) for e in new])
check("ledger: gross unchanged at 4200 (every order ever paid), refunded 4200 (every ticket voided by refund or cancellation), net 0", three(L1["summary"]) == {"gross_cents": 4200, "refunded_cents": 4200, "net_cents": 0}, L1["summary"])
check("the entries that existed before the cancel are untouched", L1["items"][:len(L0["items"])] == L0["items"])
check("the waitlist is cleared, and nobody on it was promoted by the released seats", st(call("GET", wl + "/me", wa), 404, "not_found") and st(call("GET", wl + "/me", wb), 404, "not_found") and items_of(call("GET", "/api/me/orders", wa)) == [] and items_of(call("GET", "/api/me/orders", wb)) == [])
x = call("GET", ev_path(w, "/attendees.csv"), w["otok"])
recs = list(csv.reader(io.StringIO(x.raw.decode("utf-8")))) if x.status == 200 else []
check("the CSV export of a cancelled event still lists every ticket, all void", x.status == 200 and len(recs) == 8 and recs[0][5] == "status" and all(rec[5] == "void" for rec in recs[1:]), [rec[5] for rec in recs[1:]])

print("## Cancelling is permanent")
check("cancelling again: 409 event_cancelled", st(call("POST", ev_path(w, "/cancel"), w["otok"]), 409, "event_cancelled"))
check("403 before 409: staff cancels a cancelled event", st(call("POST", ev_path(w, "/cancel"), stok), 403, "forbidden"))
check("editing: 409 event_cancelled", st(call("PATCH", ev_path(w), w["otok"], {"title": "Back"}), 409, "event_cancelled"))
check("publishing: 409 event_cancelled", st(call("POST", ev_path(w, "/publish"), w["otok"]), 409, "event_cancelled"))
check("adding a ticket type: 409 event_cancelled", st(call("POST", ev_path(w, "/ticket-types"), w["otok"], {"name": "New", "price_cents": 100, "quantity": 5}), 409, "event_cancelled"))
check("editing a ticket type: 409 event_cancelled", st(call("PATCH", ev_path(w, "/ticket-types/" + w["tt"]["id"]), w["otok"], {"name": "Renamed"}), 409, "event_cancelled"))
check("400 before 409: an invalid edit of a cancelled event", st(call("PATCH", ev_path(w), w["otok"], {"title": ""}), 400, "validation_error"))
check("a cancelled event returns 404 on the public routes: detail, cover, and absent from the list", st(call("GET", "/api/events/" + w["event"]["id"]), 404, "not_found") and st(call("GET", "/api/events/%s/cover" % w["event"]["id"]), 404, "not_found") and w["event"]["id"] not in [e["id"] for e in items_of(call("GET", "/api/events?org=%s&limit=100" % w["org"]["slug"]))])
check("members still see it, with status cancelled", call("GET", ev_path(w), w["otok"]).json["event"]["status"] == "cancelled" and call("GET", ev_path(w), stok).status == 200)
check("ordering on a cancelled event: 404", st(order(btok, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 1}]), 404, "not_found"))
check("joining its waitlist: 404", st(call("POST", "/api/events/%s/ticket-types/%s/waitlist" % (w["event"]["id"], w["tt"]["id"]), wa), 404, "not_found"))
check("paying an order the cancel cancelled: 409 invalid_order_state", st(call("POST", "/api/orders/%s/pay" % o_pend["id"], btok, {"card_number": "4242424242424242"}), 409, "invalid_order_state"))
check("checking in a ticket the cancel voided: 409 ticket_void", st(call("POST", ev_path(w, "/check-in"), w["otok"], {"code": t_paid[0]["code"]}), 409, "ticket_void"))
check("refunding an order the cancel refunded: 409", call("POST", "/api/orgs/%s/orders/%s/refunds" % (w["org"]["id"], o_paid["id"]), w["otok"], {"ticket_ids": [t_paid[0]["id"]]}, {"Idempotency-Key": str(uuid.uuid4())}).status == 409)
body, h = multipart("file", "a.csv", b"email,name,ticket_type\nlate@example.com,Late,General\n", "text/csv")
check("importing attendees into a cancelled event: 409 event_cancelled", st(call("POST", ev_path(w, "/attendees/import"), w["otok"], raw=body, headers=h), 409, "event_cancelled"))
check("the ledger did not move after any of that", ledger(w)["summary"] == L1["summary"])

print("## Drafts, and other events")
dw = {"org": w["org"], "otok": w["otok"], "event": make_event(w["otok"], w["org"]["id"])}
r = call("POST", ev_path(dw, "/cancel"), w["otok"])
check("a draft can be cancelled: 200, status cancelled", r.status == 200 and r.json["event"]["status"] == "cancelled", d(r))
check("a cancelled draft cannot be published: 409 event_cancelled", st(call("POST", ev_path(dw, "/publish"), w["otok"]), 409, "event_cancelled"))
ow = {"org": w["org"], "otok": w["otok"], "event": make_event(w["otok"], w["org"]["id"])}
ott = make_tt(w["otok"], w["org"]["id"], ow["event"]["id"], price_cents=500)
publish(w["otok"], w["org"]["id"], ow["event"]["id"])
ro = order(btok, ow["event"]["id"], [{"ticket_type_id": ott["id"], "quantity": 1}])
po = call("POST", "/api/orders/%s/pay" % ro.json["order"]["id"], btok, {"card_number": "4242424242424242"})
c2 = call("POST", ev_path(dw, "/cancel"), w["otok"])
g = get_order(ro.json["order"]["id"], btok)
check("another event of the same org is untouched by a cancel: its order stays paid, its ticket valid", po.status == 200 and g["order"]["status"] == "paid" and [t["status"] for t in g["tickets"]] == ["valid"], (po.status, g["order"]["status"]))
fw = world(price_cents=0, quantity=3)
fo, ft = buy(btok, fw, 2)
r = call("POST", ev_path(fw, "/cancel"), fw["otok"])
gf = get_order(fo["id"], btok)
Lf = ledger(fw)
check("cancelling an event with a free paid order: its tickets are void and the ledger summary stays 0", r.status == 200 and all(t["status"] == "void" for t in gf["tickets"]) and three(Lf["summary"]) == {"gross_cents": 0, "refunded_cents": 0, "net_cents": 0}, (d(r)[:60], gf["order"]["status"], Lf))
print("INFO | a free paid order after its event is cancelled has status %r, and the ledger entries are %r" % (gf["order"]["status"], [(e["type"], e["amount_cents"]) for e in Lf["items"]]))

print("## Every error response seen above, against the spec's status and code tables")
check("all non-2xx bodies are {error:{code,message}} with a code from the spec's table for that status", not bad_shapes, bad_shapes[:8])
print("AUDIT 5: %d checks, %d pass, %d fail" % (len(results), sum(results), len(results) - sum(results)))
sys.exit(0 if all(results) else 1)

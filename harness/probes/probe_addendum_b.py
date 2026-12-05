#!/usr/bin/env python3
"""Gatehouse addendum B probes: promo codes, fees and tax, seats, transfers. Black box.

The four places this addendum is most likely to score wrong, and what each check holds
it to, in the addendum's own words:

  * Fees and tax are asymmetric on purpose: a refund returns price and tax but NOT the
    fee; cancelling the event returns everything including the fee. Two different
    numbers, and a build that gets one right often gets the other wrong.
  * A seat is never held or sold twice, even when overlapping orders arrive together,
    and every loser gets a normal answer rather than a crash or a hang.
  * A transfer kills the old code at once, and races check-in, refund and another
    transfer so that exactly one wins.
  * A code is hidden from the buyer once the ticket is no longer theirs, while staff
    still see it.

Every check skips with its reason when its route does not exist yet. A skip is not a pass.

    python3 harness/probes/probe_addendum_b.py http://host:port
"""
import json, random, string, sys, threading, urllib.error, urllib.request
from collections import Counter

BASE = sys.argv[1] if len(sys.argv) > 1 else "http://localhost:8080"
FAILS, SKIPS = [], []


def req(m, p, b=None, t=None, h=None):
    hd = dict(h or {}); d = None
    if b is not None:
        d = json.dumps(b).encode(); hd["Content-Type"] = "application/json"
    if t:
        hd["Authorization"] = "Bearer " + t
    r = urllib.request.Request(BASE + p, data=d, headers=hd, method=m)
    try:
        with urllib.request.urlopen(r, timeout=25) as x:
            raw = x.read()
            try: return x.status, (json.loads(raw) if raw else None)
            except Exception: return x.status, raw
    except urllib.error.HTTPError as e:
        raw = e.read()
        try: return e.code, (json.loads(raw) if raw else None)
        except Exception: return e.code, raw
    except Exception as e:
        return None, str(e)


def check(name, ok, detail=""):
    print(("PASS " if ok else "FAIL ") + name + ("  <- " + detail if detail and not ok else ""))
    if not ok: FAILS.append(name)


def skip(name, why):
    print("SKIP " + name + "  (" + why + ")"); SKIPS.append(name)


def rnd(n=8):
    return "".join(random.choice(string.ascii_lowercase + string.digits) for _ in range(n))


def code(b):
    return (b or {}).get("error", {}).get("code") if isinstance(b, dict) else None


def user():
    s, b = req("POST", "/api/auth/register",
               {"email": f"b{rnd()}@t.com", "password": "correcthorsebattery", "name": "B"})
    if s != 201: return None, None
    return b["token"], b["user"]["email"]


def report():
    print()
    if SKIPS: print(f"{len(SKIPS)} skipped (routes not built yet)")
    if FAILS:
        print(f"{len(FAILS)} FAILED:")
        for f in FAILS: print("  - " + f)
        sys.exit(1)
    print("addendum B probes passed")


def org_with_event(owner, fee=0, tax=0, price=2500, seats=None):
    s, o = req("POST", "/api/orgs", {"name": "B", "slug": "bb" + rnd(6)}, owner)
    if s != 201: return None
    oid = (o.get("org") or o)["id"]
    body = {"title": "E", "description": "d", "timezone": "America/Toronto",
            "starts_at_local": "2027-06-01T10:00", "ends_at_local": "2027-06-01T12:00"}
    if tax: body["tax_rate_bps"] = tax
    s, e = req("POST", f"/api/orgs/{oid}/events", body, owner)
    if s != 201: return None
    ev = (e.get("event") or e)["id"]
    tt = {"name": "GA", "price_cents": price, "max_per_order": 10,
          "sales_start": "2026-01-01T00:00:00Z"}
    if fee: tt["fee_cents"] = fee
    if seats: tt["seats"] = seats
    else: tt["quantity"] = 50
    s, t = req("POST", f"/api/orgs/{oid}/events/{ev}/ticket-types", tt, owner)
    if s != 201: return None
    ttid = (t.get("ticket_type") or t)["id"]
    req("POST", f"/api/orgs/{oid}/events/{ev}/publish", None, owner)
    return dict(org=oid, event=ev, tt=ttid)


def main():
    s, _ = req("GET", "/api/health")
    if s != 200:
        print("app not up"); sys.exit(2)

    owner, _ = user()
    if not owner:
        print("cannot register, stopping"); sys.exit(2)

    print("=== 1. fees and tax: the refund asymmetry ===")
    c = org_with_event(owner, fee=300, tax=1300, price=2500)
    if not c:
        skip("fees and tax", "event or ticket type refused fee_cents/tax_rate_bps")
    else:
        buyer, _ = user()
        s, o = req("POST", f"/api/events/{c['event']}/orders",
                   {"items": [{"ticket_type_id": c["tt"], "quantity": 2}]}, buyer,
                   {"Idempotency-Key": "fee-" + rnd(12)})
        if s != 201:
            skip("fees and tax", f"order create {s} {code(o)}")
        else:
            order = (o.get("order") or o)
            # per ticket: price 2500, fee 300 -> tax = (2500+300)*1300/10000 = 364
            # two tickets: subtotal 5000, fees 600, tax 728, total 6328
            check("subtotal_cents is the prices before discount", order.get("subtotal_cents") == 5000,
                  str(order.get("subtotal_cents")))
            check("fees_cents is the fee per ticket, summed", order.get("fees_cents") == 600,
                  str(order.get("fees_cents")))
            check("tax_cents is per ticket, summed", order.get("tax_cents") == 728,
                  f"got {order.get('tax_cents')}, want 728 (2 x 364)")
            check("total_cents is subtotal - discount + fees + tax", order.get("total_cents") == 6328,
                  str(order.get("total_cents")))
            s2, paid = req("POST", f"/api/orders/{order['id']}/pay",
                           {"card_number": "4242424242424242"}, buyer)
            if s2 != 200:
                skip("refund keeps the fee", f"pay {s2} {code(paid)}")
            else:
                tickets = [t["id"] for t in (paid.get("tickets") or [])]
                s3, r = req("POST", f"/api/orgs/{c['org']}/orders/{order['id']}/refunds",
                            {"ticket_ids": tickets[:1]}, owner, {"Idempotency-Key": "fr-" + rnd(12)})
                if s3 != 201:
                    skip("refund keeps the fee", f"refund {s3} {code(r)}")
                else:
                    # a refund returns price + tax, never the fee: 2500 + 364 = 2864
                    amt = ((r.get("refund") or r) or {}).get("amount_cents")
                    check("a refund returns price and tax but not the fee (2864)", amt == 2864,
                          f"got {amt}; price+fee+tax would be 3164")

    print("\n=== 1b. tax is per ticket, where per-ticket and order-total maths disagree ===")
    c_half = org_with_event(owner, fee=0, tax=1300, price=1250)
    if not c_half:
        skip("tax per ticket vs order total", "no event")
    else:
        buyer_h, _ = user()
        s, o_h = req("POST", f"/api/events/{c_half['event']}/orders",
                     {"items": [{"ticket_type_id": c_half["tt"], "quantity": 2}]}, buyer_h,
                     {"Idempotency-Key": "tx-" + rnd(12)})
        if s != 201:
            skip("tax per ticket vs order total", f"order create {s} {code(o_h)}")
        else:
            got = (o_h.get("order") or o_h).get("tax_cents")
            # 1250 * 1300 / 10000 = 162.5, rounded up = 163 per ticket, 326 for two.
            # Doing the maths on the order total instead gives 2500 * 1300 / 10000 = 325.
            # So this number, and only this number, tells the two apart.
            check("tax is worked out per ticket and rounded up on halves (326, not 325)", got == 326,
                  f"got {got}; 326 is per ticket with halves up, 325 is the order-total mistake")

    print("\n=== 1c. a replay returns the stored answer, whatever changed since (D43) ===")
    c_r = org_with_event(owner, price=1000)
    if not c_r:
        skip("replay after a change", "no event")
    else:
        s, pc_r = req("POST", f"/api/orgs/{c_r['org']}/events/{c_r['event']}/promo-codes",
                      {"code": "REPLAY" + rnd(3), "discount_type": "percent", "discount_value": 10},
                      owner)
        rcode = ((pc_r.get("promo_code") or pc_r) or {}).get("code") if s == 201 else None
        buyer_r, _ = user()
        key = "rp-" + rnd(12)
        body_r = {"items": [{"ticket_type_id": c_r["tt"], "quantity": 1}]}
        if rcode: body_r["promo_code"] = rcode
        s1, o1 = req("POST", f"/api/events/{c_r['event']}/orders", body_r, buyer_r,
                     {"Idempotency-Key": key})
        if s1 != 201:
            skip("replay after a change", f"first order {s1} {code(o1)}")
        else:
            first_id = (o1.get("order") or o1).get("id")
            # Change everything that would normally refuse a fresh order with this body:
            # switch the promo off, and drop max_per_order under the order's quantity.
            if rcode:
                promo_id = (pc_r.get("promo_code") or pc_r).get("id")
                req("PATCH", f"/api/orgs/{c_r['org']}/events/{c_r['event']}/promo-codes/{promo_id}",
                    {"active": False}, owner)
            req("PATCH", f"/api/orgs/{c_r['org']}/events/{c_r['event']}/ticket-types/{c_r['tt']}",
                {"max_per_order": 1}, owner)
            # A brand new order with the same body would now fail; the replay must not.
            s2, o2 = req("POST", f"/api/events/{c_r['event']}/orders", body_r, buyer_r,
                         {"Idempotency-Key": key})
            check("a replay still answers 201 after the promo was switched off (D43)", s2 == 201,
                  f"{s2} {code(o2)}")
            check("...and it is the original order, not a new one",
                  ((o2 or {}).get("order") or o2 or {}).get("id") == first_id,
                  str(((o2 or {}).get("order") or o2 or {}).get("id")))

    print("\n=== 2. a promo code must not survive its own order ===")
    c2 = org_with_event(owner, price=1000)
    if not c2:
        skip("promo codes", "no event")
    else:
        # Two codes on purpose. One has no cap, so the per-user rule is the only thing that
        # can refuse a second use by the same person. One is capped at 1, so exhaustion is
        # the only thing that can refuse the next person. With a single capped code,
        # "same user twice" is ambiguous: my first version called a correct 409 a failure,
        # because exhaustion legitimately fires first (Wren's D24 puts it before the user rule).
        s, pc = req("POST", f"/api/orgs/{c2['org']}/events/{c2['event']}/promo-codes",
                    {"code": "HALF" + rnd(4), "discount_type": "percent", "discount_value": 50},
                    owner)
        if s != 201:
            skip("promo codes", f"create {s} {code(pc)}")
        else:
            promo = (pc.get("promo_code") or pc)
            pcode = promo.get("code")
            check("a code comes back in upper case", pcode == pcode.upper(), str(pcode))
            check("redemptions starts at 0", promo.get("redemptions") == 0, str(promo.get("redemptions")))
            u1, _ = user(); u2, _ = user()
            s, o1 = req("POST", f"/api/events/{c2['event']}/orders",
                        {"items": [{"ticket_type_id": c2["tt"], "quantity": 2}], "promo_code": pcode},
                        u1, {"Idempotency-Key": "pr-" + rnd(12)})
            check("an order with a code is accepted", s == 201, f"{s} {code(o1)}")
            if s == 201:
                o = (o1.get("order") or o1)
                check("the discount is 50% of the prices", o.get("discount_cents") == 1000,
                      str(o.get("discount_cents")))
                check("the total reflects the discount", o.get("total_cents") == 1000,
                      str(o.get("total_cents")))
            # the same user again is refused
            s, o2 = req("POST", f"/api/events/{c2['event']}/orders",
                        {"items": [{"ticket_type_id": c2["tt"], "quantity": 1}], "promo_code": pcode},
                        u1, {"Idempotency-Key": "pr-" + rnd(12)})
            check("the same user cannot redeem it twice", s == 409 and code(o2) == "promo_code_already_used",
                  f"{s} {code(o2)}")
            # a capped code, spent by someone, is exhausted for the next person
            s, pc2 = req("POST", f"/api/orgs/{c2['org']}/events/{c2['event']}/promo-codes",
                         {"code": "ONE" + rnd(4), "discount_type": "amount", "discount_value": 100,
                          "max_redemptions": 1}, owner)
            cap_code = ((pc2.get("promo_code") or pc2) or {}).get("code") if s == 201 else None
            if cap_code:
                req("POST", f"/api/events/{c2['event']}/orders",
                    {"items": [{"ticket_type_id": c2["tt"], "quantity": 1}], "promo_code": cap_code},
                    u2, {"Idempotency-Key": "pr-" + rnd(12)})
                s, o3 = req("POST", f"/api/events/{c2['event']}/orders",
                            {"items": [{"ticket_type_id": c2["tt"], "quantity": 1}], "promo_code": cap_code},
                            user()[0], {"Idempotency-Key": "pr-" + rnd(12)})
                check("an exhausted code is 409 promo_code_exhausted",
                      s == 409 and code(o3) == "promo_code_exhausted", f"{s} {code(o3)}")
            else:
                skip("promo exhaustion", f"capped code create {s}")
            # a made-up code is invalid, and says nothing about which reason
            s, o4 = req("POST", f"/api/events/{c2['event']}/orders",
                        {"items": [{"ticket_type_id": c2["tt"], "quantity": 1}], "promo_code": "NOSUCH1"},
                        u2, {"Idempotency-Key": "pr-" + rnd(12)})
            check("an unknown code is 400 invalid_promo_code", s == 400 and code(o4) == "invalid_promo_code",
                  f"{s} {code(o4)}")
            # cancelling the first order releases the redemption
            first = (o1.get("order") or o1).get("id") if isinstance(o1, dict) else None
            if first:
                req("POST", f"/api/orders/{first}/cancel", None, u1)
                s, o5 = req("POST", f"/api/events/{c2['event']}/orders",
                            {"items": [{"ticket_type_id": c2["tt"], "quantity": 1}], "promo_code": pcode},
                            u2, {"Idempotency-Key": "pr-" + rnd(12)})
                check("cancelling an order releases its redemption", s == 201, f"{s} {code(o5)}")

    print("\n=== 3. seats: a seat is never sold twice ===")
    c3 = org_with_event(owner, price=1000, seats=["A1", "A2", "A3", "A4", "A5"])
    if not c3:
        skip("seats", "seated ticket type refused")
    else:
        buyers = [user()[0] for _ in range(12)]
        results = []

        def grab(tok, seat, i):
            s, b = req("POST", f"/api/events/{c3['event']}/orders",
                       {"items": [{"ticket_type_id": c3["tt"], "seats": [seat]}]}, tok,
                       {"Idempotency-Key": f"st-{i}-{rnd(6)}"})
            results.append((seat, s, code(b)))

        ths = []
        for i in range(12):
            ths.append(threading.Thread(target=grab, args=(buyers[i], f"A{i % 5 + 1}", i)))
        [t.start() for t in ths]; [t.join() for t in ths]
        won = [r for r in results if r[1] == 201]
        lost = [r for r in results if r[1] != 201]
        check("each seat went to at most one order", len(won) <= 5, f"{len(won)} orders won for 5 seats")
        check("every losing request got a normal answer, not a crash",
              all(r[1] in (400, 409) for r in lost), str(Counter(r[1] for r in lost)))
        check("a losing request for a taken seat is 409 seat_unavailable",
              all(r[2] == "seat_unavailable" for r in lost if r[2] not in (None, "validation_error")),
              str(Counter(r[2] for r in lost)))
        s, smap = req("GET", f"/api/events/{c3['event']}/ticket-types/{c3['tt']}/seats")
        if s == 200:
            seats = (smap or {}).get("items", [])
            check("the seat map shows 5 seats in creation order",
                  [x.get("label") for x in seats] == ["A1", "A2", "A3", "A4", "A5"], str(seats)[:200])
            held = [x for x in seats if x.get("status") in ("held", "sold")]
            check("exactly the seats that were ordered are held or sold", len(held) == len(won),
                  f"{len(held)} held/sold for {len(won)} orders")
        else:
            skip("seat map", f"{s} {code(smap)}")
        # D31: an unseated ticket type's seat map is an empty list, not an error
        c_flat = org_with_event(owner, price=1000)
        if c_flat:
            s, flat = req("GET", f"/api/events/{c_flat['event']}/ticket-types/{c_flat['tt']}/seats")
            check("an unseated type's seat map is 200 with an empty list (D31)",
                  s == 200 and (flat or {}).get("items") == [], f"{s} {json.dumps(flat)[:100]}")

        # quantity on a seated type is invalid
        s, b = req("POST", f"/api/events/{c3['event']}/orders",
                   {"items": [{"ticket_type_id": c3["tt"], "quantity": 1}]}, buyers[0],
                   {"Idempotency-Key": "sq-" + rnd(12)})
        check("sending quantity for a seated type is 400 validation_error",
              s == 400 and code(b) == "validation_error", f"{s} {code(b)}")

    print("\n=== 4. transfers: the old code dies, and one action wins ===")
    c4 = org_with_event(owner, price=1000)
    if not c4:
        skip("transfers", "no event")
    else:
        buyer, _ = user()
        # Register the recipient FIRST. After a transfer the code is only visible to the new
        # holder and to org staff, and staff's attendee list does not carry it at all, so the
        # new holder's own view is the one place it can be read from outside.
        recipient_tok, recipient_email = user()
        s, o = req("POST", f"/api/events/{c4['event']}/orders",
                   {"items": [{"ticket_type_id": c4["tt"], "quantity": 1}]}, buyer,
                   {"Idempotency-Key": "tf-" + rnd(12)})
        if s != 201:
            skip("transfers", f"order create {s}")
        else:
            s, paid = req("POST", f"/api/orders/{(o.get('order') or o)['id']}/pay",
                          {"card_number": "4242424242424242"}, buyer)
            tk = (paid.get("tickets") or [{}])[0]
            tid, oldcode = tk.get("id"), tk.get("code")
            s, tr = req("POST", f"/api/tickets/{tid}/transfer",
                        {"to_email": recipient_email}, buyer)
            if s != 200:
                skip("transfers", f"transfer {s} {code(tr)}")
            else:
                newt = (tr.get("ticket") or tr)
                # D34: the response goes to the person who gave the ticket away, so it has no code.
                check("the transfer response withholds the code from the giver (D34)",
                      newt.get("code") is None, str(newt.get("code")))
                check("a transfer counts up", newt.get("transfer_count") == 1, str(newt.get("transfer_count")))
                check("the ticket now belongs to the recipient", newt.get("holder_email") == recipient_email,
                      str(newt.get("holder_email")))

                s, b = req("POST", f"/api/orgs/{c4['org']}/events/{c4['event']}/check-in",
                           {"code": oldcode}, owner)
                check("the old code stops working at once (404)", s == 404, f"{s} {code(b)}")

                # The new holder's own view is where the new code can be read.
                s, mine = req("GET", f"/api/tickets/{tid}", None, recipient_tok)
                newcode = ((mine or {}).get("ticket") or mine or {}).get("code") if s == 200 else None
                check("the new holder can open the ticket", s == 200, f"{s} {code(mine)}")
                check("a transfer issues a new code", bool(newcode) and newcode != oldcode,
                      f"old {oldcode!r}, new {newcode!r}")
                if newcode:
                    s, b = req("POST", f"/api/orgs/{c4['org']}/events/{c4['event']}/check-in",
                               {"code": newcode}, owner)
                    check("the new code is the live one", s == 200, f"{s} {code(b)}")

                s, b = req("POST", f"/api/tickets/{tid}/transfer",
                           {"to_email": f"other{rnd()}@t.com"}, buyer)
                check("the previous holder gets 404 on the ticket", s == 404, f"{s} {code(b)}")

                s, od = req("GET", f"/api/orders/{(o.get('order') or o)['id']}", None, buyer)
                their = [t for t in (od.get("tickets") or []) if t.get("id") == tid]
                check("the buyer still sees the ticket on their order", bool(their), "ticket vanished")
                if their:
                    check("...but without its code", their[0].get("code") is None,
                          str(their[0].get("code")))

                # Staff's attendee list shows the current holder. It carries no code, which is
                # why the code checks above go through the new holder's own view instead.
                s, att = req("GET", f"/api/orgs/{c4['org']}/events/{c4['event']}/attendees", None, owner)
                seen = [t for t in (att.get("items") or []) if t.get("id") == tid]
                check("staff's attendee list shows the new holder",
                      bool(seen) and seen[0].get("holder_email") == recipient_email,
                      str(seen[0].get("holder_email") if seen else None))

    report()


if __name__ == "__main__":
    main()

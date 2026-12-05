"""Refunds, ledger, waitlist promotion, event cancel cascade."""
import os
import time
import unittest
import uuid
from gh import (three, Case, call, register, add_member, make_tt, items_of, email, world, order, buy, GOOD_CARD)

HOLD = int(os.environ.get("ORDER_HOLD_SECONDS", "600"))


def refund(tok, w, oid, ticket_ids, key=None):
    return call("POST", "/api/orgs/%s/orders/%s/refunds" % (w["org"]["id"], oid), tok,
                {"ticket_ids": ticket_ids}, {"Idempotency-Key": key or str(uuid.uuid4())})


def ledger(w):
    r = call("GET", "/api/orgs/%s/ledger" % w["org"]["id"], w["otok"])
    assert r.status == 200, r
    return r.json


def remaining(w, tt=None):
    tid = (tt or w["tt"])["id"]
    for t in call("GET", "/api/events/%s" % w["event"]["id"]).json["ticket_types"]:
        if t["id"] == tid:
            return t["remaining"]


def wl(w, tail=""):
    return "/api/events/%s/ticket-types/%s/waitlist%s" % (w["event"]["id"], w["tt"]["id"], tail)


class Refunds(Case):
    def test_partial_then_full_refund(self):
        w = world(quantity=5, price_cents=1000)
        _, btok = register()
        o, tickets = buy(btok, w, 3)
        ids = [t["id"] for t in tickets]
        j = self.ok(refund(w["otok"], w, o["id"], ids[:1]), 201)
        self.assertEqual(j["order"]["status"], "partially_refunded")
        self.assertIn("refund", j)
        self.assertEqual(remaining(w), 3)
        got = self.ok(call("GET", "/api/orders/%s" % o["id"], btok))
        self.assertEqual(sorted(t["status"] for t in got["tickets"]), ["valid", "valid", "void"])
        j = self.ok(refund(w["otok"], w, o["id"], ids[1:]), 201)
        self.assertEqual(j["order"]["status"], "refunded")
        self.assertEqual(remaining(w), 5)
        led = ledger(w)
        self.assertEqual([e["type"] for e in led["items"]], ["payment", "refund", "refund"])
        self.assertEqual([e["amount_cents"] for e in led["items"]], [3000, 1000, 2000])
        self.assertEqual(three(led["summary"]), {"gross_cents": 3000, "refunded_cents": 3000, "net_cents": 0})
        self.err(refund(w["otok"], w, o["id"], ids[:1]), 409)  # order is refunded now: invalid_order_state or already_refunded

    def test_refund_errors_are_all_or_nothing(self):
        w = world(quantity=10, price_cents=1000)
        _, btok = register()
        o1, t1 = buy(btok, w, 2)
        o2, t2 = buy(btok, w, 1)
        self.err(refund(w["otok"], w, o1["id"], [t1[0]["id"], t2[0]["id"]]), 400, "validation_error")
        self.err(refund(w["otok"], w, o1["id"], []), 400, "validation_error")
        self.err(refund(w["otok"], w, o1["id"], ["nope"]), 400, "validation_error")
        self.err(call("POST", "/api/orgs/%s/orders/%s/refunds" % (w["org"]["id"], o1["id"]), w["otok"],
                      {"ticket_ids": [t1[0]["id"]]}), 400, "validation_error")  # no Idempotency-Key
        self.ok(refund(w["otok"], w, o1["id"], [t1[0]["id"]]), 201)
        self.err(refund(w["otok"], w, o1["id"], [t1[0]["id"], t1[1]["id"]]), 409, "already_refunded")
        got = self.ok(call("GET", "/api/orders/%s" % o1["id"], btok))
        self.assertEqual(sorted(t["status"] for t in got["tickets"]), ["valid", "void"])
        self.assertEqual(ledger(w)["summary"]["refunded_cents"], 1000)

    def test_checked_in_ticket_cannot_be_refunded(self):
        w = world(price_cents=1000)
        _, btok = register()
        o, tickets = buy(btok, w, 2)
        r = call("POST", "/api/orgs/%s/events/%s/check-in" % (w["org"]["id"], w["event"]["id"]), w["otok"], {"code": tickets[0]["code"]})
        self.assertEqual(r.status, 200, r)
        self.err(refund(w["otok"], w, o["id"], [tickets[1]["id"], tickets[0]["id"]]), 409, "ticket_checked_in")
        self.assertEqual(ledger(w)["summary"]["refunded_cents"], 0)

    def test_only_paid_orders(self):
        w = world()
        _, btok = register()
        r = order(btok, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 1}])
        self.err(refund(w["otok"], w, r.json["order"]["id"], ["x"]), 409, "invalid_order_state")

    def test_refund_is_idempotent(self):
        w = world(price_cents=700)
        _, btok = register()
        o, tickets = buy(btok, w, 2)
        key = str(uuid.uuid4())
        a = refund(w["otok"], w, o["id"], [tickets[0]["id"]], key)
        b = refund(w["otok"], w, o["id"], [tickets[0]["id"]], key)
        self.assertEqual((a.status, b.status), (201, 201), (a, b))
        self.assertEqual(a.json, b.json)
        self.assertEqual(three(ledger(w)["summary"]), {"gross_cents": 1400, "refunded_cents": 700, "net_cents": 700})
        self.err(refund(w["otok"], w, o["id"], [tickets[1]["id"]], key), 409, "idempotency_conflict")

    def test_a_used_key_with_an_invalid_ticket_list_is_400_not_409(self):
        """ "return the first that applies in this order: 401, 404, 403, 400, then 409" """
        w = world(quantity=10, price_cents=1000)
        _, btok = register()
        o1, t1 = buy(btok, w, 2)
        o2, t2 = buy(btok, w, 1)
        key = str(uuid.uuid4())
        self.ok(refund(w["otok"], w, o1["id"], [t1[0]["id"]], key), 201)
        self.err(refund(w["otok"], w, o1["id"], [], key), 400, "validation_error")
        self.err(refund(w["otok"], w, o1["id"], [t2[0]["id"]], key), 400, "validation_error")
        self.err(refund(w["otok"], w, o1["id"], [t1[1]["id"]], key), 409, "idempotency_conflict")   # a valid other body is the conflict
        j = self.ok(refund(w["otok"], w, o1["id"], [t1[0]["id"]], key), 201)                        # and the replay still replays
        self.assertEqual(j["order"]["status"], "partially_refunded")
        self.assertEqual(ledger(w)["summary"]["refunded_cents"], 1000)

    def test_only_owner_refunds_and_sees_ledger(self):
        w = world()
        smail = email()
        _, stok = register(mail=smail)
        add_member(w["otok"], w["org"]["id"], smail, "staff")
        _, btok = register()
        o, tickets = buy(btok, w, 1)
        self.err(refund(stok, w, o["id"], [tickets[0]["id"]]), 403, "forbidden")
        self.err(refund(btok, w, o["id"], [tickets[0]["id"]]), 404, "not_found")
        self.err(call("GET", "/api/orgs/%s/ledger" % w["org"]["id"], stok), 403, "forbidden")
        self.err(call("GET", "/api/orgs/%s/ledger" % w["org"]["id"], btok), 404, "not_found")

    def test_order_from_another_org_is_404(self):
        w = world()
        other = world()
        _, btok = register()
        o, tickets = buy(btok, other, 1)
        # w's owner names other's order under w's org
        self.err(refund(w["otok"], w, o["id"], [tickets[0]["id"]]), 404, "not_found")
        self.assertEqual(self.ok(call("GET", "/api/orders/%s" % o["id"], btok))["order"]["status"], "paid")

    def test_ledger_summary_covers_whole_org_on_every_page(self):
        w = world(quantity=20, price_cents=100)
        _, btok = register()
        for _ in range(3):
            buy(btok, w, 1)
        r = call("GET", "/api/orgs/%s/ledger?limit=2" % w["org"]["id"], w["otok"])
        j = self.ok(r)
        self.assertEqual(len(j["items"]), 2)
        self.assertEqual(three(j["summary"]), {"gross_cents": 300, "refunded_cents": 0, "net_cents": 300})
        j2 = self.ok(call("GET", "/api/orgs/%s/ledger?limit=2&cursor=%s" % (w["org"]["id"], j["next_cursor"]), w["otok"]))
        self.assertEqual(len(j2["items"]), 1)
        self.assertEqual(j2["summary"]["gross_cents"], 300)


class Waitlist(Case):
    def test_join_rules_and_positions(self):
        w = world(quantity=1)
        _, btok = register()
        _, a = register()
        _, b = register()
        self.err(call("POST", wl(w), a), 409, "not_sold_out")
        hold = order(btok, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 1}]).json["order"]
        self.assertEqual(self.ok(call("POST", wl(w), a), 201)["position"], 1)
        self.assertEqual(self.ok(call("POST", wl(w), b), 201)["position"], 2)
        self.err(call("POST", wl(w), a), 409, "already_on_waitlist")
        self.assertEqual(self.ok(call("GET", wl(w, "/me"), b))["position"], 2)
        self.err(call("GET", wl(w, "/me"), btok), 404, "not_found")
        self.err(call("POST", wl(w)), 401, "unauthenticated")
        # leaving moves everyone up
        self.assertEqual(call("DELETE", wl(w), a).status, 204)
        self.assertEqual(self.ok(call("GET", wl(w, "/me"), b))["position"], 1)
        self.err(call("DELETE", wl(w), a), 404, "not_found")
        self.err(call("POST", "/api/events/nope/ticket-types/%s/waitlist" % w["tt"]["id"], a), 404, "not_found")
        self.err(call("POST", "/api/events/%s/ticket-types/nope/waitlist" % w["event"]["id"], a), 404, "not_found")

    def test_release_promotes_first_in_line(self):
        w = world(quantity=1, price_cents=900)
        _, btok = register()
        _, a = register()
        _, b = register()
        hold = order(btok, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 1}]).json["order"]
        call("POST", wl(w), a)
        call("POST", wl(w), b)
        self.ok(call("POST", "/api/orders/%s/cancel" % hold["id"], btok))
        # a now holds a pending order for 1 ticket and is off the list; b moved up; nothing on public sale
        mine = items_of(call("GET", "/api/me/orders", a))
        self.assertEqual(len(mine), 1)
        self.assertEqual(mine[0]["status"], "pending")
        self.assertEqual(mine[0]["total_cents"], 900)
        self.err(call("GET", wl(w, "/me"), a), 404, "not_found")
        self.assertEqual(self.ok(call("GET", wl(w, "/me"), b))["position"], 1)
        self.assertEqual(remaining(w), 0)
        _, c = register()
        self.err(order(c, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 1}]), 409, "sold_out")
        # a pays: b stays first. a's promoted order can be paid like any other
        j = self.ok(call("POST", "/api/orders/%s/pay" % mine[0]["id"], a, {"card_number": GOOD_CARD}))
        self.assertEqual(len(j["tickets"]), 1)
        self.assertEqual(self.ok(call("GET", wl(w, "/me"), b))["position"], 1)

    def test_promoted_order_cancelled_promotes_next(self):
        w = world(quantity=1)
        _, btok = register()
        _, a = register()
        _, b = register()
        hold = order(btok, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 1}]).json["order"]
        call("POST", wl(w), a)
        call("POST", wl(w), b)
        call("POST", "/api/orders/%s/cancel" % hold["id"], btok)
        a_order = items_of(call("GET", "/api/me/orders", a))[0]
        self.ok(call("POST", "/api/orders/%s/cancel" % a_order["id"], a))
        b_orders = items_of(call("GET", "/api/me/orders", b))
        self.assertEqual([o["status"] for o in b_orders], ["pending"])
        self.err(call("GET", wl(w, "/me"), b), 404, "not_found")

    def test_refund_releases_to_waitlist_each_unit_one_person(self):
        w = world(quantity=2, price_cents=500)
        _, btok = register()
        o, tickets = buy(btok, w, 2)
        people = [register()[1] for _ in range(3)]
        for p in people:
            self.ok(call("POST", wl(w), p), 201)
        self.ok(refund(w["otok"], w, o["id"], [t["id"] for t in tickets]), 201)
        got = [len(items_of(call("GET", "/api/me/orders", p))) for p in people]
        self.assertEqual(got, [1, 1, 0])
        self.assertEqual(self.ok(call("GET", wl(w, "/me"), people[2]))["position"], 1)
        self.assertEqual(remaining(w), 0)

    def test_free_ticket_promotion_is_paid(self):
        w = world(quantity=1, price_cents=0)
        _, btok = register()
        first = order(btok, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 1}]).json
        self.assertEqual(first["order"]["status"], "paid")
        _, a = register()
        self.ok(call("POST", wl(w), a), 201)
        # free tickets are refunded for 0; the unit is released
        self.ok(refund(w["otok"], w, first["order"]["id"], [first["tickets"][0]["id"]]), 201)
        mine = items_of(call("GET", "/api/me/orders", a))
        self.assertEqual([o["status"] for o in mine], ["paid"])
        self.assertEqual(len(items_of(call("GET", "/api/me/tickets", a))), 1)

    def test_empty_waitlist_goes_back_on_sale(self):
        w = world(quantity=1)
        _, btok = register()
        hold = order(btok, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 1}]).json["order"]
        call("POST", "/api/orders/%s/cancel" % hold["id"], btok)
        self.assertEqual(remaining(w), 1)

    @unittest.skipUnless(HOLD <= 5, "needs the app started with ORDER_HOLD_SECONDS <= 5")
    def test_expiry_promotes(self):
        w = world(quantity=1)
        _, btok = register()
        order(btok, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 1}])
        _, a = register()
        self.ok(call("POST", wl(w), a), 201)
        deadline = time.time() + HOLD + 10
        got = []
        while time.time() < deadline and not got:
            got = items_of(call("GET", "/api/me/orders", a))
            time.sleep(0.5)
        self.assertEqual([o["status"] for o in got], ["pending"])


class CancelEvent(Case):
    def test_cascade(self):
        w = world(quantity=10, price_cents=1000)
        _, b1 = register()
        _, b2 = register()
        _, b3 = register()
        paid, paid_t = buy(b1, w, 2)
        r = call("POST", "/api/orgs/%s/events/%s/check-in" % (w["org"]["id"], w["event"]["id"]), w["otok"], {"code": paid_t[0]["code"]})
        self.assertEqual(r.status, 200, r)
        pending = order(b2, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 1}]).json["order"]
        partly, partly_t = buy(b3, w, 2)
        self.ok(refund(w["otok"], w, partly["id"], [partly_t[0]["id"]]), 201)
        j = self.ok(call("POST", "/api/orgs/%s/events/%s/cancel" % (w["org"]["id"], w["event"]["id"]), w["otok"]))
        self.assertEqual(j["event"]["status"], "cancelled")
        got = self.ok(call("GET", "/api/orders/%s" % paid["id"], b1))
        self.assertEqual(got["order"]["status"], "refunded")
        self.assertEqual([t["status"] for t in got["tickets"]], ["void", "void"])  # checked-in included
        self.assertEqual(self.ok(call("GET", "/api/orders/%s" % pending["id"], b2))["order"]["status"], "cancelled")
        got = self.ok(call("GET", "/api/orders/%s" % partly["id"], b3))
        self.assertEqual(got["order"]["status"], "refunded")
        led = ledger(w)
        self.assertEqual(three(led["summary"]), {"gross_cents": 4000, "refunded_cents": 4000, "net_cents": 0})
        self.err(call("POST", "/api/orders/%s/pay" % pending["id"], b2, {"card_number": GOOD_CARD}), 409, "invalid_order_state")
        self.err(call("POST", "/api/orgs/%s/events/%s/check-in" % (w["org"]["id"], w["event"]["id"]), w["otok"],
                      {"code": paid_t[1]["code"]}), 409, "ticket_void")

    def test_cancel_clears_waitlist(self):
        w = world(quantity=1)
        _, btok = register()
        buy(btok, w, 1)
        _, a = register()
        self.ok(call("POST", wl(w), a), 201)
        self.ok(call("POST", "/api/orgs/%s/events/%s/cancel" % (w["org"]["id"], w["event"]["id"]), w["otok"]))
        self.assertEqual(items_of(call("GET", "/api/me/orders", a)), [])  # nobody promoted into a cancelled event
        self.err(call("GET", wl(w, "/me"), a), 404, "not_found")


if __name__ == "__main__":
    unittest.main()

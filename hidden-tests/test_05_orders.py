"""Orders: creation rules, idempotency, visibility, pay, cancel, tickets, expiry."""
import os
import time
import unittest
import uuid
from gh import (three, Case, call, register, make_org, add_member, make_event, make_tt, publish, items_of, email, world,
                order, buy, GOOD_CARD, DECLINE_CARD)

HOLD = int(os.environ.get("ORDER_HOLD_SECONDS", "600"))


def remaining(w):
    return call("GET", "/api/events/%s" % w["event"]["id"]).json["ticket_types"][0]["remaining"]


class Create(Case):
    def test_pending_order_holds_inventory(self):
        w = world(quantity=5, price_cents=2500)
        buyer, btok = register()
        r = order(btok, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 2}])
        j = self.ok(r, 201)
        o = j["order"]
        self.assertEqual(o["status"], "pending")
        self.assertEqual(o["total_cents"], 5000)
        self.assertTrue(o["expires_at"].endswith("Z"), o)
        self.assertIsInstance(o["id"], str)
        self.assertIn("tickets", j)
        self.assertEqual(j["tickets"], [])
        self.assertEqual(remaining(w), 3)

    def test_needs_auth_and_published_event(self):
        w = world()
        self.err(call("POST", "/api/events/%s/orders" % w["event"]["id"], None,
                      {"items": [{"ticket_type_id": w["tt"]["id"], "quantity": 1}]}, {"Idempotency-Key": "k"}), 401, "unauthenticated")
        _, btok = register()
        self.err(order(btok, "nope", [{"ticket_type_id": w["tt"]["id"], "quantity": 1}]), 404, "not_found")
        draft = make_event(w["otok"], w["org"]["id"])
        dtt = make_tt(w["otok"], w["org"]["id"], draft["id"])
        self.err(order(btok, draft["id"], [{"ticket_type_id": dtt["id"], "quantity": 1}]), 404, "not_found")
        # even the owner cannot order on a draft
        self.err(order(w["otok"], draft["id"], [{"ticket_type_id": dtt["id"], "quantity": 1}]), 404, "not_found")
        call("POST", "/api/orgs/%s/events/%s/cancel" % (w["org"]["id"], w["event"]["id"]), w["otok"])
        self.err(order(btok, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 1}]), 404, "not_found")

    def test_all_or_nothing_sold_out(self):
        w = world(quantity=3)
        vip = make_tt(w["otok"], w["org"]["id"], w["event"]["id"], name="VIP", quantity=5)
        _, btok = register()
        r = order(btok, w["event"]["id"], [{"ticket_type_id": vip["id"], "quantity": 2},
                                          {"ticket_type_id": w["tt"]["id"], "quantity": 4}])
        self.err(r, 409, "sold_out")
        tts = {t["id"]: t["remaining"] for t in call("GET", "/api/events/%s" % w["event"]["id"]).json["ticket_types"]}
        self.assertEqual(tts[vip["id"]], 5)
        self.assertEqual(tts[w["tt"]["id"]], 3)

    def test_validation(self):
        w = world()
        other = world()
        _, btok = register()
        eid = w["event"]["id"]
        self.err(order(btok, eid, [{"ticket_type_id": other["tt"]["id"], "quantity": 1}]), 400, "validation_error")
        self.err(order(btok, eid, [{"ticket_type_id": "nope", "quantity": 1}]), 400, "validation_error")
        for items in ([], [{"ticket_type_id": w["tt"]["id"], "quantity": 0}], [{"ticket_type_id": w["tt"]["id"], "quantity": -1}],
                      [{"ticket_type_id": w["tt"]["id"], "quantity": 1.5}], [{"ticket_type_id": w["tt"]["id"]}],
                      [{"quantity": 1}], "x", [1]):
            self.err(order(btok, eid, items), 400, "validation_error")
        self.err(call("POST", "/api/events/%s/orders" % eid, btok, {}, {"Idempotency-Key": "k1"}), 400, "validation_error")

    def test_max_per_order_sums_lines(self):
        w = world(quantity=50, max_per_order=4)
        _, btok = register()
        r = order(btok, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 3},
                                          {"ticket_type_id": w["tt"]["id"], "quantity": 2}])
        self.err(r, 400, "max_per_order_exceeded")
        r = order(btok, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 2},
                                          {"ticket_type_id": w["tt"]["id"], "quantity": 2}])
        self.assertEqual(self.ok(r, 201)["order"]["total_cents"], 4 * 2500)

    def test_max_per_order_400_beats_sold_out_409(self):
        w = world(quantity=2, max_per_order=3)
        _, btok = register()
        self.err(order(btok, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 4}]), 400, "max_per_order_exceeded")
        self.err(order(btok, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 3}]), 409, "sold_out")

    def test_sales_window(self):
        w = world()
        _, btok = register()
        future = make_tt(w["otok"], w["org"]["id"], w["event"]["id"], name="Later", sales_start="2027-05-01T00:00:00Z")
        past = make_tt(w["otok"], w["org"]["id"], w["event"]["id"], name="Early", sales_end="2026-01-01T00:00:00Z")
        self.err(order(btok, w["event"]["id"], [{"ticket_type_id": future["id"], "quantity": 1}]), 409, "sales_closed")
        self.err(order(btok, w["event"]["id"], [{"ticket_type_id": past["id"], "quantity": 1}]), 409, "sales_closed")

    def test_event_already_started_is_sales_closed(self):
        owner, otok = register()
        org = make_org(otok)
        ev = make_event(otok, org["id"], starts_at_local="2026-01-01T10:00", ends_at_local="2027-12-01T10:00")
        tt = make_tt(otok, org["id"], ev["id"])
        publish(otok, org["id"], ev["id"])
        _, btok = register()
        self.err(order(btok, ev["id"], [{"ticket_type_id": tt["id"], "quantity": 1}]), 409, "sales_closed")

    def test_free_order_is_paid_immediately(self):
        w = world(price_cents=0)
        buyer, btok = register()
        j = self.ok(order(btok, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 2}]), 201)
        self.assertEqual(j["order"]["status"], "paid")
        self.assertEqual(j["order"]["total_cents"], 0)
        self.assertEqual(len(j["tickets"]), 2)
        led = self.ok(call("GET", "/api/orgs/%s/ledger" % w["org"]["id"], w["otok"]))
        self.assertEqual(led["items"], [])
        self.assertEqual(three(led["summary"]), {"gross_cents": 0, "refunded_cents": 0, "net_cents": 0})


class Idempotency(Case):
    def test_key_required_and_bounded(self):
        w = world()
        _, btok = register()
        body = {"items": [{"ticket_type_id": w["tt"]["id"], "quantity": 1}]}
        p = "/api/events/%s/orders" % w["event"]["id"]
        self.err(call("POST", p, btok, body), 400, "validation_error")
        self.err(call("POST", p, btok, body, {"Idempotency-Key": "k" * 256}), 400, "validation_error")
        self.assertEqual(call("POST", p, btok, body, {"Idempotency-Key": "k" * 255}).status, 201)

    def test_replay_returns_same_response(self):
        w = world(quantity=10)
        _, btok = register()
        key = str(uuid.uuid4())
        a = order(btok, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 2}], key)
        b = order(btok, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 2}], key)
        self.assertEqual(a.status, 201)
        self.assertEqual(b.status, 201)
        self.assertEqual(a.json["order"]["id"], b.json["order"]["id"])
        self.assertEqual(a.json, b.json)
        self.assertEqual(remaining(w), 8)
        self.assertEqual(len(items_of(call("GET", "/api/me/orders", btok))), 1)

    def test_line_order_and_split_are_the_same_body(self):
        w = world(quantity=20)
        vip = make_tt(w["otok"], w["org"]["id"], w["event"]["id"], name="VIP", quantity=20)
        _, btok = register()
        key = str(uuid.uuid4())
        a = order(btok, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 3}, {"ticket_type_id": vip["id"], "quantity": 1}], key)
        b = order(btok, w["event"]["id"], [{"ticket_type_id": vip["id"], "quantity": 1}, {"ticket_type_id": w["tt"]["id"], "quantity": 1},
                                          {"ticket_type_id": w["tt"]["id"], "quantity": 2}], key)
        self.assertEqual((a.status, b.status), (201, 201), (a, b))
        self.assertEqual(a.json["order"]["id"], b.json["order"]["id"])

    def test_different_body_conflicts(self):
        w = world()
        _, btok = register()
        key = str(uuid.uuid4())
        self.ok(order(btok, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 1}], key), 201)
        self.err(order(btok, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 2}], key), 409, "idempotency_conflict")

    def test_failed_request_does_not_use_up_key(self):
        w = world(quantity=1)
        _, btok = register()
        key = str(uuid.uuid4())
        self.err(order(btok, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 2}], key), 409, "sold_out")
        self.ok(order(btok, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 1}], key), 201)

    def test_keys_are_per_user(self):
        w = world()
        _, a = register()
        _, b = register()
        key = str(uuid.uuid4())
        ra = order(a, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 1}], key)
        rb = order(b, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 2}], key)
        self.assertEqual((ra.status, rb.status), (201, 201))
        self.assertNotEqual(ra.json["order"]["id"], rb.json["order"]["id"])


class PayCancelView(Case):
    def test_pay_issues_tickets_and_ledger(self):
        w = world(price_cents=1500)
        buyer, btok = register()
        r = order(btok, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 3}])
        oid = r.json["order"]["id"]
        j = self.ok(call("POST", "/api/orders/%s/pay" % oid, btok, {"card_number": GOOD_CARD}))
        self.assertEqual(j["order"]["status"], "paid")
        self.assertEqual(len(j["tickets"]), 3)
        codes = set()
        for t in j["tickets"]:
            self.assertEqual(t["status"], "valid")
            self.assertEqual(t["holder_email"].lower(), buyer["email"].lower())
            self.assertGreaterEqual(len(t["code"]), 22, "a code needs 128 bits of randomness")
            codes.add(t["code"])
        self.assertEqual(len(codes), 3)
        self.assertNotIn(GOOD_CARD, repr(j))
        led = self.ok(call("GET", "/api/orgs/%s/ledger" % w["org"]["id"], w["otok"]))
        self.assertEqual(len(led["items"]), 1)
        self.assertEqual(led["items"][0]["type"], "payment")
        self.assertEqual(led["items"][0]["amount_cents"], 4500)
        self.assertEqual(three(led["summary"]), {"gross_cents": 4500, "refunded_cents": 0, "net_cents": 4500})
        # paying twice never charges twice
        self.err(call("POST", "/api/orders/%s/pay" % oid, btok, {"card_number": GOOD_CARD}), 409, "invalid_order_state")
        led = self.ok(call("GET", "/api/orgs/%s/ledger" % w["org"]["id"], w["otok"]))
        self.assertEqual(led["summary"]["gross_cents"], 4500)
        mine = items_of(call("GET", "/api/me/tickets", btok))
        self.assertEqual(len(mine), 3)

    def test_declined_and_invalid_cards(self):
        w = world()
        _, btok = register()
        oid = order(btok, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 1}]).json["order"]["id"]
        self.err(call("POST", "/api/orders/%s/pay" % oid, btok, {"card_number": DECLINE_CARD}), 402, "payment_declined")
        self.assertEqual(self.ok(call("GET", "/api/orders/%s" % oid, btok))["order"]["status"], "pending")
        for bad in ("1234", "4242424242424241", "", "4242 4242 4242 4242"):
            self.err(call("POST", "/api/orders/%s/pay" % oid, btok, {"card_number": bad}), 400, "invalid_card")
        for bad in ({}, {"card_number": 4242424242424242}, {"card_number": None}):
            r = call("POST", "/api/orders/%s/pay" % oid, btok, bad)
            self.assertEqual(r.status, 400, r)
            self.assertIn(r.json["error"]["code"], ("invalid_card", "validation_error"))
        self.ok(call("POST", "/api/orders/%s/pay" % oid, btok, {"card_number": GOOD_CARD}))

    def test_who_can_pay_cancel_and_view(self):
        w = world()
        smail = email()
        _, stok = register(mail=smail)
        add_member(w["otok"], w["org"]["id"], smail, "staff")
        _, btok = register()
        _, xtok = register()
        oid = order(btok, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 1}]).json["order"]["id"]
        # view: buyer, owner, staff yes; stranger 404
        for tok in (btok, w["otok"], stok):
            self.assertEqual(self.ok(call("GET", "/api/orders/%s" % oid, tok))["order"]["id"], oid)
        self.err(call("GET", "/api/orders/%s" % oid, xtok), 404, "not_found")
        self.err(call("GET", "/api/orders/%s" % oid), 401, "unauthenticated")
        self.err(call("GET", "/api/orders/nope", btok), 404, "not_found")
        # pay or cancel someone else's: org members 403, strangers 404 (404 and 403 beat 400)
        for tok in (w["otok"], stok):
            self.err(call("POST", "/api/orders/%s/pay" % oid, tok, {"card_number": GOOD_CARD}), 403, "forbidden")
            self.err(call("POST", "/api/orders/%s/pay" % oid, tok, {"card_number": "junk"}), 403, "forbidden")
            self.err(call("POST", "/api/orders/%s/cancel" % oid, tok), 403, "forbidden")
        self.err(call("POST", "/api/orders/%s/pay" % oid, xtok, {"card_number": GOOD_CARD}), 404, "not_found")
        self.err(call("POST", "/api/orders/%s/cancel" % oid, xtok), 404, "not_found")
        # lists
        self.assertEqual([o["id"] for o in items_of(call("GET", "/api/me/orders", btok))], [oid])
        self.assertEqual(items_of(call("GET", "/api/me/orders", xtok)), [])
        for tok in (w["otok"], stok):
            self.assertEqual([o["id"] for o in items_of(call("GET", "/api/orgs/%s/orders" % w["org"]["id"], tok))], [oid])
        self.err(call("GET", "/api/orgs/%s/orders" % w["org"]["id"], btok), 404, "not_found")

    def test_cancel_releases_inventory(self):
        w = world(quantity=4)
        _, btok = register()
        oid = order(btok, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 3}]).json["order"]["id"]
        self.assertEqual(remaining(w), 1)
        j = self.ok(call("POST", "/api/orders/%s/cancel" % oid, btok))
        self.assertEqual(j["order"]["status"], "cancelled")
        self.assertEqual(remaining(w), 4)
        self.err(call("POST", "/api/orders/%s/cancel" % oid, btok), 409, "invalid_order_state")
        self.err(call("POST", "/api/orders/%s/pay" % oid, btok, {"card_number": GOOD_CARD}), 409, "invalid_order_state")

    def test_cancel_paid_order_is_invalid_state(self):
        w = world()
        _, btok = register()
        o, _ = buy(btok, w)
        self.err(call("POST", "/api/orders/%s/cancel" % o["id"], btok), 409, "invalid_order_state")

    def test_me_tickets_follow_holder_email(self):
        w = world()
        a, atok = register()
        buy(atok, w, 2)
        _, btok = register()
        self.assertEqual(items_of(call("GET", "/api/me/tickets", btok)), [])
        self.assertEqual(len(items_of(call("GET", "/api/me/tickets", atok))), 2)

    @unittest.skipUnless(HOLD <= 5, "needs the app started with ORDER_HOLD_SECONDS <= 5")
    def test_expiry_releases_and_blocks_pay(self):
        w = world(quantity=2)
        _, btok = register()
        oid = order(btok, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 2}]).json["order"]["id"]
        self.assertEqual(remaining(w), 0)
        time.sleep(HOLD + 0.3)
        # "even if the order still shows pending a moment later"
        self.err(call("POST", "/api/orders/%s/pay" % oid, btok, {"card_number": GOOD_CARD}), 409, "invalid_order_state")
        self.err(call("POST", "/api/orders/%s/cancel" % oid, btok), 409, "invalid_order_state")
        deadline = time.time() + 10
        while time.time() < deadline and remaining(w) != 2:
            time.sleep(0.5)
        self.assertEqual(remaining(w), 2)
        self.assertEqual(self.ok(call("GET", "/api/orders/%s" % oid, btok))["order"]["status"], "expired")


if __name__ == "__main__":
    unittest.main()

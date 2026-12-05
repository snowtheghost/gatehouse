"""Addendum B, section 1: promo codes. Written by Wren by hand from docs/ADDENDUM-B.md alone."""
import os
import threading
import time
import unittest
import uuid
from gh import Case, call, register, make_org, add_member, make_event, make_tt, publish, items_of, email, GOOD_CARD
from test_15_fees_tax import shop, place, pay, buy, refund, money, tax

HOLD = int(os.environ.get("ORDER_HOLD_SECONDS", "600"))


def promos(w, tail=""):
    return "/api/orgs/%s/events/%s/promo-codes%s" % (w["org"]["id"], w["event"]["id"], tail)


def make_promo(w, code=None, tok=None, **kw):
    body = {"code": code or ("P" + uuid.uuid4().hex[:10]), "discount_type": "percent", "discount_value": 10}
    body.update(kw)
    r = call("POST", promos(w), tok or w["otok"], body)
    assert r.status == 201, r
    return r.json["promo_code"]


def redemptions(w, promo):
    return [p for p in items_of(call("GET", promos(w, "?limit=100"), w["otok"])) if p["id"] == promo["id"]][0]["redemptions"]


class Routes(Case):
    def test_create_and_shape(self):
        w = shop()
        r = call("POST", promos(w), w["otok"], {"code": "save-10", "discount_type": "percent", "discount_value": 10})
        j = self.ok(r, 201)
        self.assertEqual(set(j), {"promo_code"})
        p = j["promo_code"]
        self.assertEqual(p["code"], "SAVE-10")   # returned in upper case
        self.assertEqual((p["discount_type"], p["discount_value"], p["active"], p["redemptions"]), ("percent", 10, True, 0))
        self.assertIsNone(p["max_redemptions"])
        self.assertIsNone(p["starts_at"])
        self.assertIsNone(p["ends_at"])
        self.assertIsInstance(p["id"], str)
        self.assertTrue(p["created_at"].endswith("Z"))
        full = self.ok(call("POST", promos(w), w["otok"], {
            "code": "Early2027", "discount_type": "amount", "discount_value": 500, "max_redemptions": 3,
            "ticket_type_ids": [w["tt"]["id"]], "starts_at": "2026-01-01T00:00:00Z", "ends_at": "2030-01-01T00:00:00Z", "active": False}), 201)["promo_code"]
        self.assertEqual((full["code"], full["discount_type"], full["discount_value"], full["max_redemptions"], full["active"]),
                         ("EARLY2027", "amount", 500, 3, False))
        self.assertEqual(full["ticket_type_ids"], [w["tt"]["id"]])
        self.assertTrue(full["starts_at"].startswith("2026-01-01T00:00:00") and full["starts_at"].endswith("Z"))
        self.assertTrue(full["ends_at"].startswith("2030-01-01T00:00:00") and full["ends_at"].endswith("Z"))
        items = items_of(call("GET", promos(w), w["otok"]))
        self.assertEqual([x["id"] for x in items], [p["id"], full["id"]])   # oldest first
        page = call("GET", promos(w, "?limit=1"), w["otok"]).json
        self.assertEqual(len(page["items"]), 1)
        self.assertIsInstance(page["next_cursor"], str)

    def test_validation(self):
        w = shop()
        ok = {"code": "GOOD-CODE", "discount_type": "percent", "discount_value": 10}
        other = shop()
        bad = [dict(ok, code="abc"), dict(ok, code="x" * 33), dict(ok, code="SAVE 10"), dict(ok, code="SAVE_10"), dict(ok, code=5),
               {"discount_type": "percent", "discount_value": 10}, dict(ok, discount_type="half"), {"code": "NOTYPE1", "discount_value": 10},
               {"code": "NOVALUE", "discount_type": "percent"}, dict(ok, discount_value=0), dict(ok, discount_value=101),
               dict(ok, discount_value="10"), dict(ok, discount_value=10.5), dict(ok, discount_type="amount", discount_value=0),
               dict(ok, max_redemptions=0), dict(ok, max_redemptions=-1), dict(ok, max_redemptions="5"),
               dict(ok, ticket_type_ids=[other["tt"]["id"]]), dict(ok, ticket_type_ids=["tt_nope"]), dict(ok, ticket_type_ids="all"),
               dict(ok, starts_at="2027-01-02T00:00:00Z", ends_at="2027-01-01T00:00:00Z"),
               dict(ok, starts_at="2027-01-01T00:00:00Z", ends_at="2027-01-01T00:00:00Z"),
               dict(ok, starts_at="tomorrow"), dict(ok, active="yes")]
        for body in bad:
            self.err(call("POST", promos(w), w["otok"], body), 400, "validation_error")
        self.assertEqual(items_of(call("GET", promos(w), w["otok"])), [])
        for body in (dict(ok, code="ABCD"), dict(ok, code="x" * 32), dict(ok, code="a-1-b", discount_value=1), dict(ok, code="FULL", discount_value=100),
                     dict(ok, code="AMT1", discount_type="amount", discount_value=1), dict(ok, code="AMT-BIG", discount_type="amount", discount_value=10 ** 9),
                     dict(ok, code="NULLMAX", max_redemptions=None), dict(ok, code="EMPTYLIST", ticket_type_ids=[])):
            self.ok(call("POST", promos(w), w["otok"], body), 201)

    def test_code_is_unique_in_the_event_without_case(self):
        w = shop()
        make_promo(w, "Summer")
        self.err(call("POST", promos(w), w["otok"], {"code": "SUMMER", "discount_type": "percent", "discount_value": 5}), 409, "promo_code_taken")
        self.err(call("POST", promos(w), w["otok"], {"code": "summer", "discount_type": "amount", "discount_value": 5}), 409, "promo_code_taken")
        self.err(call("POST", promos(w), w["otok"], {"code": "summer", "discount_type": "nope", "discount_value": 5}), 400, "validation_error")  # 400 before 409
        second = make_event(w["otok"], w["org"]["id"])
        r = call("POST", "/api/orgs/%s/events/%s/promo-codes" % (w["org"]["id"], second["id"]), w["otok"],
                 {"code": "SUMMER", "discount_type": "percent", "discount_value": 5})
        self.assertEqual(r.status, 201, r)   # unique within the event, not the org

    def test_who_may_use_the_routes(self):
        w = shop()
        p = make_promo(w)
        mail = email()
        _, stok = register(mail=mail)
        add_member(w["otok"], w["org"]["id"], mail, "staff")
        _, stranger = register()
        body = {"code": "STAFF-MADE", "discount_type": "percent", "discount_value": 5}
        self.ok(call("POST", promos(w), stok, body), 201)                       # owner, staff
        self.assertEqual(len(items_of(call("GET", promos(w), stok))), 2)
        self.ok(call("PATCH", promos(w, "/" + p["id"]), stok, {"active": False}))
        for method, path, b in (("POST", promos(w), dict(body, code="X-1234")), ("GET", promos(w), None), ("PATCH", promos(w, "/" + p["id"]), {"active": True})):
            self.err(call(method, path, None, b), 401, "unauthenticated")
            self.err(call(method, path, stranger, b), 404, "not_found")
        self.err(call("PATCH", promos(w, "/promo_nope"), w["otok"], {"active": True}), 404, "not_found")
        # a promo of another event named under this one: 404
        w2 = shop()
        theirs = make_promo(w2)
        self.err(call("PATCH", promos(w, "/" + theirs["id"]), w["otok"], {"active": False}), 404, "not_found")
        self.err(call("PATCH", "/api/orgs/%s/events/%s/promo-codes/%s" % (w["org"]["id"], w2["event"]["id"], theirs["id"]), w["otok"], {"active": False}), 404, "not_found")

    def test_team_rules_apply(self):
        """Addendum A on the new organizer routes: staff in teams only for events they cover."""
        _, otok = register()
        org = make_org(otok)
        mine = call("POST", "/api/orgs/%s/teams" % org["id"], otok, {"name": "Mine"}).json["team"]
        other = call("POST", "/api/orgs/%s/teams" % org["id"], otok, {"name": "Other"}).json["team"]
        mail = email()
        user, stok = register(mail=mail)
        add_member(otok, org["id"], mail, "staff")
        self.ok(call("POST", "/api/orgs/%s/teams/%s/members" % (org["id"], mine["id"]), otok, {"user_id": user["id"], "role": "member"}), 201)
        covered = make_event(otok, org["id"], team_id=mine["id"])
        hidden = make_event(otok, org["id"], team_id=other["id"])
        body = {"code": "TEAM-CODE", "discount_type": "percent", "discount_value": 5}
        path = lambda e, tail="": "/api/orgs/%s/events/%s/promo-codes%s" % (org["id"], e["id"], tail)
        made = self.ok(call("POST", path(covered), stok, body), 201)["promo_code"]
        self.ok(call("PATCH", path(covered, "/" + made["id"]), stok, {"active": False}))
        theirs = self.ok(call("POST", path(hidden), otok, body), 201)["promo_code"]
        self.err(call("POST", path(hidden), stok, dict(body, code="OTHER-1")), 404, "not_found")
        self.err(call("GET", path(hidden), stok), 404, "not_found")
        self.err(call("PATCH", path(hidden, "/" + theirs["id"]), stok, {"active": False}), 404, "not_found")
        self.assertTrue(items_of(call("GET", path(hidden), otok))[0]["active"])

    def test_editing(self):
        w = shop()
        p = make_promo(w, max_redemptions=5, starts_at="2026-01-01T00:00:00Z")
        j = self.ok(call("PATCH", promos(w, "/" + p["id"]), w["otok"], {"max_redemptions": 2, "ends_at": "2031-01-01T00:00:00Z", "active": False}))
        q = j["promo_code"]
        self.assertEqual((q["max_redemptions"], q["active"], q["code"], q["discount_value"]), (2, False, p["code"], 10))
        self.assertTrue(q["ends_at"].startswith("2031-01-01T00:00:00"))
        self.assertEqual(self.ok(call("PATCH", promos(w, "/" + p["id"]), w["otok"], {"active": True}))["promo_code"]["max_redemptions"], 2)  # only what is sent
        self.assertIsNone(self.ok(call("PATCH", promos(w, "/" + p["id"]), w["otok"], {"max_redemptions": None}))["promo_code"]["max_redemptions"])
        for body in ({"code": "RENAMED"}, {"discount_type": "amount"}, {"discount_value": 50}, {"starts_at": "2026-06-01T00:00:00Z"},
                     {"ticket_type_ids": []}, {"active": True, "code": "RENAMED"}, {"max_redemptions": 0}, {"active": "no"},
                     {"ends_at": "2025-01-01T00:00:00Z"}, {"ends_at": "soon"}):
            self.err(call("PATCH", promos(w, "/" + p["id"]), w["otok"], body), 400, "validation_error")
        self.err(call("DELETE", promos(w, "/" + p["id"]), w["otok"]), 404)   # promo codes can't be deleted
        self.assertEqual(len(items_of(call("GET", promos(w), w["otok"]))), 1)

    def test_max_redemptions_cannot_go_below_used(self):
        w = shop()
        p = make_promo(w, max_redemptions=5)
        for _ in range(2):
            _, b = register()
            self.assertEqual(place(b, w, 1, promo_code=p["code"]).status, 201)
        self.assertEqual(redemptions(w, p), 2)
        self.err(call("PATCH", promos(w, "/" + p["id"]), w["otok"], {"max_redemptions": 1}), 409, "max_redemptions_below_used")
        self.assertEqual(self.ok(call("PATCH", promos(w, "/" + p["id"]), w["otok"], {"max_redemptions": 2}))["promo_code"]["max_redemptions"], 2)  # exactly the used count is fine
        _, c = register()
        self.err(place(c, w, 1, promo_code=p["code"]), 409, "promo_code_exhausted")

    def test_cancelled_event(self):
        w = shop()
        p = make_promo(w)
        self.ok(call("POST", "/api/orgs/%s/events/%s/cancel" % (w["org"]["id"], w["event"]["id"]), w["otok"]))
        self.err(call("POST", promos(w), w["otok"], {"code": "TOO-LATE", "discount_type": "percent", "discount_value": 5}), 409, "event_cancelled")  # D26
        self.err(call("PATCH", promos(w, "/" + p["id"]), w["otok"], {"active": False}), 409, "event_cancelled")
        self.assertEqual(len(items_of(call("GET", promos(w), w["otok"]))), 1)


class Discounts(Case):
    def test_percent_floors_per_ticket_and_tax_follows_the_discounted_price(self):
        w = shop(price=999, fee=100, bps=1300)
        p = make_promo(w, "FIFTEEN", discount_value=15)
        _, btok = register()
        r = place(btok, w, 2, promo_code="fifteen")   # matched without regard to case
        self.assertEqual(r.status, 201, r)
        # per ticket: floor(999 x 15 / 100) = 149 off, 850 paid; tax on (850 + 100) x 13% = 123.5 -> 124; the fee is never discounted
        self.assertEqual(tax(950, 1300), 124)
        want = {"subtotal_cents": 1998, "discount_cents": 298, "fees_cents": 200, "tax_cents": 248, "total_cents": 1998 - 298 + 200 + 248}
        self.assertEqual(money(r.json["order"]), want)
        o, tickets = pay(btok, r.json["order"]["id"])
        self.assertEqual(money(o), want)
        self.assertEqual([(t["price_paid_cents"], t["fee_cents"], t["tax_cents"]) for t in tickets], [(850, 100, 124)] * 2)
        self.assertEqual(redemptions(w, p), 1)   # one per order, however many tickets

    def test_amount_is_capped_at_the_price(self):
        w = shop(price=1000, fee=50)
        make_promo(w, "THREE-OFF", discount_type="amount", discount_value=300)
        make_promo(w, "HUGE-OFF", discount_type="amount", discount_value=5000)
        _, a = register()
        _, b = register()
        o, tickets = buy(a, w, 2, promo_code="THREE-OFF")
        self.assertEqual(money(o), {"subtotal_cents": 2000, "discount_cents": 600, "fees_cents": 100, "tax_cents": 0, "total_cents": 1500})
        self.assertEqual([t["price_paid_cents"] for t in tickets], [700, 700])
        o, tickets = buy(b, w, 1, promo_code="HUGE-OFF")   # min(5000, 1000): the price goes to 0, the fee stays
        self.assertEqual(money(o), {"subtotal_cents": 1000, "discount_cents": 1000, "fees_cents": 50, "tax_cents": 0, "total_cents": 50})
        self.assertEqual((tickets[0]["price_paid_cents"], tickets[0]["fee_cents"]), (0, 50))

    def test_a_full_discount_with_no_fee_is_a_free_order(self):
        w = shop(price=1000, bps=1300)
        p = make_promo(w, "FREEBIE", discount_value=100)
        _, btok = register()
        r = place(btok, w, 2, promo_code="FREEBIE")
        self.assertEqual((r.status, r.json["order"]["status"], r.json["order"]["total_cents"]), (201, "paid", 0))
        self.assertEqual(len(r.json["tickets"]), 2)
        self.assertEqual([(t["price_paid_cents"], t["tax_cents"]) for t in r.json["tickets"]], [(0, 0), (0, 0)])
        self.assertEqual(redemptions(w, p), 1)
        self.err(place(btok, w, 1, promo_code="FREEBIE"), 409, "promo_code_already_used")   # it was paid

    def test_only_eligible_ticket_types_are_discounted(self):
        w = shop(price=1000)
        vip = make_tt(w["otok"], w["org"]["id"], w["event"]["id"], name="VIP", price_cents=4000, quantity=5)
        make_promo(w, "VIP-ONLY", discount_value=50, ticket_type_ids=[vip["id"]])
        _, a = register()
        r = call("POST", "/api/events/%s/orders" % w["event"]["id"], a,
                 {"items": [{"ticket_type_id": w["tt"]["id"], "quantity": 2}, {"ticket_type_id": vip["id"], "quantity": 1}], "promo_code": "VIP-ONLY"},
                 {"Idempotency-Key": str(uuid.uuid4())})
        self.assertEqual(r.status, 201, r)
        self.assertEqual(money(r.json["order"]), {"subtotal_cents": 6000, "discount_cents": 2000, "fees_cents": 0, "tax_cents": 0, "total_cents": 4000})
        o, tickets = pay(a, r.json["order"]["id"])
        self.assertEqual(sorted(t["price_paid_cents"] for t in tickets), [1000, 1000, 2000])
        _, b = register()
        self.err(place(b, w, 1, promo_code="VIP-ONLY"), 400, "invalid_promo_code")   # applies to no ticket type in the order


class Using(Case):
    def test_the_four_invalid_cases_share_one_message(self):
        w = shop(price=1000)
        vip = make_tt(w["otok"], w["org"]["id"], w["event"]["id"], name="VIP", price_cents=4000, quantity=5)
        make_promo(w, "INACTIVE", active=False)
        make_promo(w, "NOT-YET", starts_at="2099-01-01T00:00:00Z")
        make_promo(w, "TOO-LATE", ends_at="2020-01-01T00:00:00Z")
        make_promo(w, "VIP-ONLY", ticket_type_ids=[vip["id"]])
        w2 = shop()
        make_promo(w2, "ELSEWHERE")
        _, btok = register()
        messages = set()
        for code in ("NO-SUCH-CODE", "INACTIVE", "NOT-YET", "TOO-LATE", "VIP-ONLY", "ELSEWHERE"):
            r = place(btok, w, 1, promo_code=code)
            self.err(r, 400, "invalid_promo_code")
            messages.add(r.json["error"]["message"])
        self.assertEqual(len(messages), 1, messages)
        self.assertEqual(items_of(call("GET", "/api/me/orders", btok)), [])   # nothing was held
        for code in (5, ["SAVE"], {"code": "SAVE"}, True):
            self.err(place(btok, w, 1, promo_code=code), 400, "validation_error")
        r = place(btok, w, 1, promo_code=None)   # null means no code (D25)
        self.assertEqual((r.status, r.json["order"]["discount_cents"]), (201, 0))
        # a window that is open works
        make_promo(w, "OPEN-NOW", starts_at="2020-01-01T00:00:00Z", ends_at="2099-01-01T00:00:00Z")
        _, c = register()
        self.assertEqual(place(c, w, 1, promo_code="open-now").json["order"]["discount_cents"], 100)
        # switching a code off and on
        p = make_promo(w, "SWITCH")
        self.ok(call("PATCH", promos(w, "/" + p["id"]), w["otok"], {"active": False}))
        _, d = register()
        self.err(place(d, w, 1, promo_code="SWITCH"), 400, "invalid_promo_code")
        self.ok(call("PATCH", promos(w, "/" + p["id"]), w["otok"], {"active": True}))
        self.assertEqual(place(d, w, 1, promo_code="SWITCH").status, 201)

    def test_exhausted(self):
        w = shop()
        p = make_promo(w, "ONLY-ONE", max_redemptions=1)
        _, a = register()
        _, b = register()
        self.assertEqual(place(a, w, 3, promo_code="ONLY-ONE").status, 201)   # counts from the moment the order is created
        self.assertEqual(redemptions(w, p), 1)
        self.err(place(b, w, 1, promo_code="ONLY-ONE"), 409, "promo_code_exhausted")
        self.err(place(a, w, 1, promo_code="ONLY-ONE"), 409, "promo_code_already_used")   # D24: the user's own redemption is checked first
        self.assertEqual(place(b, w, 1).status, 201)                                    # without the code they can still buy
        self.assertEqual(redemptions(w, p), 1)

    def test_once_per_user(self):
        w = shop()
        p = make_promo(w, "ONCE")
        other = make_promo(w, "ANOTHER")
        _, a = register()
        first = place(a, w, 1, promo_code="ONCE")
        self.assertEqual(first.status, 201, first)
        self.err(place(a, w, 1, promo_code="once"), 409, "promo_code_already_used")      # first order pending
        o, tickets = pay(a, first.json["order"]["id"])
        self.err(place(a, w, 1, promo_code="ONCE"), 409, "promo_code_already_used")      # first order paid
        self.ok(refund(w, o["id"], [tickets[0]["id"]]), 201)
        self.err(place(a, w, 1, promo_code="ONCE"), 409, "promo_code_already_used")      # refunds never release a redemption
        self.assertEqual(redemptions(w, p), 1)
        self.assertEqual(place(a, w, 1, promo_code="ANOTHER").status, 201)               # a different code is a different matter
        _, b = register()
        self.assertEqual(place(b, w, 1, promo_code="ONCE").status, 201)                  # and so is a different user
        self.assertEqual((redemptions(w, p), redemptions(w, other)), (2, 1))

    def test_cancelling_before_payment_releases_the_redemption(self):
        w = shop()
        p = make_promo(w, "BACK", max_redemptions=1)
        _, a = register()
        _, b = register()
        first = place(a, w, 1, promo_code="BACK").json["order"]
        self.err(place(b, w, 1, promo_code="BACK"), 409, "promo_code_exhausted")
        self.ok(call("POST", "/api/orders/%s/cancel" % first["id"], a))
        self.assertEqual(redemptions(w, p), 0)
        again = place(a, w, 1, promo_code="BACK")           # the same user can use it again
        self.assertEqual(again.status, 201, again)
        self.assertEqual(redemptions(w, p), 1)
        self.ok(call("POST", "/api/orders/%s/cancel" % again.json["order"]["id"], a))
        self.assertEqual(place(b, w, 1, promo_code="BACK").status, 201)   # and so can someone else
        self.assertEqual(redemptions(w, p), 1)

    def test_event_cancel_releases_pending_redemptions_only(self):
        w = shop()
        p = make_promo(w, "CANCELLED")
        _, a = register()
        _, b = register()
        self.assertEqual(place(a, w, 1, promo_code="CANCELLED").status, 201)   # pending when the event is cancelled
        buy(b, w, 1, promo_code="CANCELLED")                                   # paid: refunded by the cancel, never released
        self.assertEqual(redemptions(w, p), 2)
        self.ok(call("POST", "/api/orgs/%s/events/%s/cancel" % (w["org"]["id"], w["event"]["id"]), w["otok"]))
        self.assertEqual(redemptions(w, p), 1)

    def test_waitlist_promotion_gets_no_discount(self):
        w = shop(price=1000, quantity=1)
        make_promo(w, "NOT-FOR-WAITLIST", discount_value=50)
        _, holder = register()
        _, a = register()
        held = place(holder, w, 1, promo_code="NOT-FOR-WAITLIST").json["order"]
        self.assertEqual(held["total_cents"], 500)
        self.ok(call("POST", "/api/events/%s/ticket-types/%s/waitlist" % (w["event"]["id"], w["tt"]["id"]), a), 201)
        self.ok(call("POST", "/api/orders/%s/cancel" % held["id"], holder))
        mine = items_of(call("GET", "/api/me/orders", a))
        self.assertEqual([(o["status"], o["discount_cents"], o["total_cents"]) for o in mine], [("pending", 0, 1000)])

    @unittest.skipUnless(HOLD <= 5, "needs the app started with ORDER_HOLD_SECONDS <= 5")
    def test_expiry_releases_the_redemption(self):
        w = shop()
        p = make_promo(w, "EXPIRES", max_redemptions=1)
        _, a = register()
        self.assertEqual(place(a, w, 1, promo_code="EXPIRES").status, 201)
        self.assertEqual(redemptions(w, p), 1)
        deadline = time.time() + HOLD + 10
        while time.time() < deadline and redemptions(w, p) != 0:
            time.sleep(0.5)
        self.assertEqual(redemptions(w, p), 0)
        self.assertEqual(place(a, w, 1, promo_code="EXPIRES").status, 201)

    def test_the_code_is_part_of_the_idempotency_body(self):
        w = shop()
        p = make_promo(w, "KEYED")
        make_promo(w, "OTHER-KEYED")
        _, a = register()
        key = str(uuid.uuid4())
        body = {"items": [{"ticket_type_id": w["tt"]["id"], "quantity": 1}], "promo_code": "KEYED"}
        send = lambda b, k=key: call("POST", "/api/events/%s/orders" % w["event"]["id"], a, b, {"Idempotency-Key": k})
        first = send(body)
        self.assertEqual(first.status, 201, first)
        replay = send(body)
        self.assertEqual((replay.status, replay.json["order"]["id"]), (201, first.json["order"]["id"]))
        self.assertEqual(send(dict(body, promo_code="keyed")).json["order"]["id"], first.json["order"]["id"])   # case is not a different body (D25)
        self.assertEqual(redemptions(w, p), 1)                                                                  # a replay is not another redemption
        self.err(send(dict(body, promo_code="OTHER-KEYED")), 409, "idempotency_conflict")
        self.err(send({"items": body["items"]}), 409, "idempotency_conflict")                                    # the code dropped
        # a code where there was none
        key2 = str(uuid.uuid4())
        _, b = register()
        plain = call("POST", "/api/events/%s/orders" % w["event"]["id"], b, {"items": body["items"]}, {"Idempotency-Key": key2})
        self.assertEqual(plain.status, 201, plain)
        self.err(call("POST", "/api/events/%s/orders" % w["event"]["id"], b, body, {"Idempotency-Key": key2}), 409, "idempotency_conflict")
        self.assertEqual(redemptions(w, p), 1)
        self.assertEqual(len(items_of(call("GET", "/api/me/orders", a))), 1)


class Replays(Case):
    """Base spec: "The same key with the same body returns the original response with the same status code." (D43)"""

    def test_a_replay_returns_the_original_whatever_changed_since(self):
        w = shop()
        p = make_promo(w, "REPLAYED")
        _, a = register()
        key = str(uuid.uuid4())
        body = {"items": [{"ticket_type_id": w["tt"]["id"], "quantity": 3}], "promo_code": "REPLAYED"}
        send = lambda: call("POST", "/api/events/%s/orders" % w["event"]["id"], a, body, {"Idempotency-Key": key})
        first = send()
        self.assertEqual(first.status, 201, first)
        oid = first.json["order"]["id"]
        # the code is switched off
        self.ok(call("PATCH", promos(w, "/" + p["id"]), w["otok"], {"active": False}))
        r = send()
        self.assertEqual((r.status, r.json["order"]["id"], r.json["order"]["discount_cents"]), (201, oid, 300), r)
        # the same key and body sent to another event's route is not a replay of this order
        w2 = shop()
        other = call("POST", "/api/events/%s/orders" % w2["event"]["id"], a, body, {"Idempotency-Key": key})
        self.assertNotEqual(other.status, 201, other)
        # max_per_order drops below the order
        self.ok(call("PATCH", "/api/orgs/%s/events/%s/ticket-types/%s" % (w["org"]["id"], w["event"]["id"], w["tt"]["id"]), w["otok"], {"max_per_order": 1}))
        r = send()
        self.assertEqual((r.status, r.json["order"]["id"]), (201, oid), r)
        # the event is cancelled
        self.ok(call("POST", "/api/orgs/%s/events/%s/cancel" % (w["org"]["id"], w["event"]["id"]), w["otok"]))
        r = send()
        self.assertEqual((r.status, r.json["order"]["id"]), (201, oid), r)
        self.assertEqual(len(items_of(call("GET", "/api/me/orders", a))), 1)
        # a new request with a new key meets today's rules: "A draft, cancelled or unknown event returns 404"
        fresh = call("POST", "/api/events/%s/orders" % w["event"]["id"], a, body, {"Idempotency-Key": str(uuid.uuid4())})
        self.err(fresh, 404, "not_found")


class Rush(Case):
    def test_max_redemptions_is_never_exceeded(self):
        w = shop(quantity=100)
        p = make_promo(w, "RUSH", max_redemptions=5)
        buyers = [register()[1] for _ in range(15)]
        res = []
        start = threading.Event()

        def go(tok):
            start.wait()
            res.append(place(tok, w, 1, promo_code="RUSH"))

        ts = [threading.Thread(target=go, args=(t,)) for t in buyers]
        [t.start() for t in ts]
        start.set()
        [t.join() for t in ts]
        codes = sorted((r.status, (r.json.get("error") or {}).get("code")) for r in res)
        self.assertEqual(codes, [(201, None)] * 5 + [(409, "promo_code_exhausted")] * 10, codes)
        self.assertEqual(redemptions(w, p), 5)
        self.assertEqual(sorted(r.json["order"]["discount_cents"] for r in res if r.status == 201), [100] * 5)

    def test_one_user_never_redeems_twice(self):
        w = shop(quantity=100)
        p = make_promo(w, "MINE")
        _, a = register()
        res = []
        start = threading.Event()

        def go():
            start.wait()
            res.append(place(a, w, 1, promo_code="MINE"))   # a fresh key each time: eight different requests

        ts = [threading.Thread(target=go) for _ in range(8)]
        [t.start() for t in ts]
        start.set()
        [t.join() for t in ts]
        codes = sorted((r.status, (r.json.get("error") or {}).get("code")) for r in res)
        self.assertEqual(codes, [(201, None)] + [(409, "promo_code_already_used")] * 7, codes)
        self.assertEqual(redemptions(w, p), 1)
        self.assertEqual(len(items_of(call("GET", "/api/me/orders", a))), 1)


if __name__ == "__main__":
    unittest.main()

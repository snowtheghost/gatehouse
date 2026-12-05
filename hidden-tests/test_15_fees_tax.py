"""Addendum B, section 2: fees and tax. Written by Wren by hand from docs/ADDENDUM-B.md alone.

Every expected number is worked out here from the addendum's formulas, per ticket:
    tax = (price_paid + fee) x bps / 10,000, to the nearest cent, halves up.
"""
import unittest
import uuid
from gh import Case, call, register, make_org, add_member, make_event, make_tt, publish, order, items_of, email, multipart, GOOD_CARD


def tax(amount, bps):
    return (amount * bps + 5000) // 10000


def shop(price=1000, fee=0, bps=0, quantity=20, **tt):
    """An owner, an org, a published event with tax_rate_bps, one ticket type with fee_cents."""
    owner, otok = register("Owner")
    org = make_org(otok)
    ev = make_event(otok, org["id"], tax_rate_bps=bps)
    t = make_tt(otok, org["id"], ev["id"], price_cents=price, fee_cents=fee, quantity=quantity, **tt)
    ev = publish(otok, org["id"], ev["id"])
    return {"owner": owner, "otok": otok, "org": org, "event": ev, "tt": t}


def place(tok, w, quantity=1, **extra):
    body = {"items": [{"ticket_type_id": w["tt"]["id"], "quantity": quantity}]}
    body.update(extra)
    return call("POST", "/api/events/%s/orders" % w["event"]["id"], tok, body, {"Idempotency-Key": str(uuid.uuid4())})


def pay(tok, oid):
    r = call("POST", "/api/orders/%s/pay" % oid, tok, {"card_number": GOOD_CARD})
    assert r.status == 200, r
    return r.json["order"], r.json["tickets"]


def buy(tok, w, quantity=1, **extra):
    r = place(tok, w, quantity, **extra)
    assert r.status == 201, r
    if r.json["order"]["status"] == "paid":
        return r.json["order"], r.json["tickets"]
    return pay(tok, r.json["order"]["id"])


def refund(w, oid, ticket_ids, tok=None):
    return call("POST", "/api/orgs/%s/orders/%s/refunds" % (w["org"]["id"], oid), tok or w["otok"],
                {"ticket_ids": ticket_ids}, {"Idempotency-Key": str(uuid.uuid4())})


def ledger(w):
    r = call("GET", "/api/orgs/%s/ledger" % w["org"]["id"], w["otok"])
    assert r.status == 200, r
    return r.json


def money(o):
    return {k: o.get(k) for k in ("subtotal_cents", "discount_cents", "fees_cents", "tax_cents", "total_cents")}


class Fields(Case):
    def test_defaults_and_set_on_create(self):
        _, otok = register()
        org = make_org(otok)
        ev = make_event(otok, org["id"])
        self.assertEqual(ev["tax_rate_bps"], 0)
        t = make_tt(otok, org["id"], ev["id"])
        self.assertEqual(t["fee_cents"], 0)
        ev2 = make_event(otok, org["id"], tax_rate_bps=1300)
        self.assertEqual(ev2["tax_rate_bps"], 1300)
        t2 = make_tt(otok, org["id"], ev2["id"], fee_cents=250)
        self.assertEqual(t2["fee_cents"], 250)

    def test_patch_and_public_views(self):
        w = shop(price=1000, fee=100, bps=500)
        o, e, t = w["org"]["id"], w["event"]["id"], w["tt"]["id"]
        j = self.ok(call("PATCH", "/api/orgs/%s/events/%s" % (o, e), w["otok"], {"tax_rate_bps": 1300}))
        self.assertEqual(j["event"]["tax_rate_bps"], 1300)
        j = self.ok(call("PATCH", "/api/orgs/%s/events/%s/ticket-types/%s" % (o, e, t), w["otok"], {"fee_cents": 175}))
        self.assertEqual(j["ticket_type"]["fee_cents"], 175)
        pub = self.ok(call("GET", "/api/events/" + e))   # no token: a buyer sees the full price before ordering
        self.assertEqual(pub["event"]["tax_rate_bps"], 1300)
        self.assertEqual(pub["ticket_types"][0]["fee_cents"], 175)
        listed = [x for x in items_of(call("GET", "/api/events?org=" + w["org"]["slug"])) if x["id"] == e]
        self.assertEqual(listed[0]["tax_rate_bps"], 1300)
        # a PATCH that does not name them leaves them alone
        j = self.ok(call("PATCH", "/api/orgs/%s/events/%s" % (o, e), w["otok"], {"title": "Still taxed"}))
        self.assertEqual(j["event"]["tax_rate_bps"], 1300)
        j = self.ok(call("PATCH", "/api/orgs/%s/events/%s/ticket-types/%s" % (o, e, t), w["otok"], {"name": "Still has a fee"}))
        self.assertEqual(j["ticket_type"]["fee_cents"], 175)

    def test_bounds(self):
        _, otok = register()
        org = make_org(otok)
        base = {"title": "T", "description": "d", "timezone": "America/Toronto", "starts_at_local": "2027-06-01T19:00", "ends_at_local": "2027-06-01T22:00"}
        for bad in (-1, 2501, "1300", 13.5, True):
            self.err(call("POST", "/api/orgs/%s/events" % org["id"], otok, dict(base, tax_rate_bps=bad)), 400, "validation_error")
        for good in (0, 1, 2500):
            self.assertEqual(self.ok(call("POST", "/api/orgs/%s/events" % org["id"], otok, dict(base, tax_rate_bps=good)), 201)["event"]["tax_rate_bps"], good)
        ev = make_event(otok, org["id"])
        tt = {"name": "G", "price_cents": 100, "quantity": 5}
        path = "/api/orgs/%s/events/%s/ticket-types" % (org["id"], ev["id"])
        for bad in (-1, 100000001, "5", 1.5, True):
            self.err(call("POST", path, otok, dict(tt, fee_cents=bad)), 400, "validation_error")
        for good in (0, 1, 100000000):
            self.assertEqual(self.ok(call("POST", path, otok, dict(tt, fee_cents=good)), 201)["ticket_type"]["fee_cents"], good)
        made = make_tt(otok, org["id"], ev["id"])
        for bad in (-1, 100000001, "5"):
            self.err(call("PATCH", path + "/" + made["id"], otok, {"fee_cents": bad}), 400, "validation_error")
        for bad in (-1, 2501, "5"):
            self.err(call("PATCH", "/api/orgs/%s/events/%s" % (org["id"], ev["id"]), otok, {"tax_rate_bps": bad}), 400, "validation_error")


class Pricing(Case):
    def test_order_totals_and_ticket_values(self):
        w = shop(price=1250, fee=199, bps=1300)
        _, btok = register()
        r = place(btok, w, 2)
        self.assertEqual(r.status, 201, r)
        each_tax = tax(1250 + 199, 1300)
        self.assertEqual(each_tax, 188)   # 188.37
        want = {"subtotal_cents": 2500, "discount_cents": 0, "fees_cents": 398, "tax_cents": 376, "total_cents": 3274}
        self.assertEqual(r.json["order"]["status"], "pending")
        self.assertEqual(money(r.json["order"]), want)
        o, tickets = pay(btok, r.json["order"]["id"])
        self.assertEqual(money(o), want)
        self.assertEqual(len(tickets), 2)
        for t in tickets:
            self.assertEqual((t["price_paid_cents"], t["fee_cents"], t["tax_cents"], t["refunded_cents"]), (1250, 199, 188, 0))
        got = self.ok(call("GET", "/api/orders/" + o["id"], btok))
        self.assertEqual(money(got["order"]), want)
        self.assertEqual(money(items_of(call("GET", "/api/me/orders", btok))[0]), want)
        self.assertEqual(money(items_of(call("GET", "/api/orgs/%s/orders" % w["org"]["id"], w["otok"]))[0]), want)
        mine = items_of(call("GET", "/api/me/tickets", btok))
        self.assertEqual(sorted((t["price_paid_cents"], t["fee_cents"], t["tax_cents"]) for t in mine), [(1250, 199, 188)] * 2)
        led = ledger(w)
        self.assertEqual([(e["type"], e["amount_cents"]) for e in led["items"]], [("payment", 3274)])   # the order's total
        s = led["summary"]
        self.assertEqual((s["gross_cents"], s["refunded_cents"], s["net_cents"], s["fees_cents"], s["tax_cents"]), (3274, 0, 3274, 398, 376))

    def test_no_fee_no_tax_is_the_base_spec(self):
        w = shop(price=1000)
        _, btok = register()
        o, tickets = buy(btok, w, 3)
        self.assertEqual(money(o), {"subtotal_cents": 3000, "discount_cents": 0, "fees_cents": 0, "tax_cents": 0, "total_cents": 3000})
        self.assertEqual([(t["price_paid_cents"], t["fee_cents"], t["tax_cents"]) for t in tickets], [(1000, 0, 0)] * 3)
        s = ledger(w)["summary"]
        self.assertEqual((s["gross_cents"], s["fees_cents"], s["tax_cents"]), (3000, 0, 0))

    def test_tax_is_per_ticket_and_halves_round_up(self):
        # 50 x 1% = 0.5 -> 1 per ticket. On the order total (100 x 1% = 1.0) it would be 1; per ticket it is 2.
        w = shop(price=50, bps=100)
        _, btok = register()
        o, tickets = buy(btok, w, 2)
        self.assertEqual([t["tax_cents"] for t in tickets], [1, 1])
        self.assertEqual(money(o), {"subtotal_cents": 100, "discount_cents": 0, "fees_cents": 0, "tax_cents": 2, "total_cents": 102})
        # 49 x 1% = 0.49 -> 0 per ticket. Three of them on the total (1.47) would be 1; per ticket it is 0.
        w = shop(price=49, bps=100)
        o, tickets = buy(btok, w, 3)
        self.assertEqual([t["tax_cents"] for t in tickets], [0, 0, 0])
        self.assertEqual(o["total_cents"], 147)
        # 150 x 1% = 1.5 -> 2. The fee is taxed too: (100 + 50) x 1%.
        w = shop(price=100, fee=50, bps=100)
        o, tickets = buy(btok, w, 1)
        self.assertEqual((tickets[0]["tax_cents"], o["total_cents"]), (2, 152))
        # the largest rate: 25% of 999 = 249.75 -> 250
        w = shop(price=999, bps=2500)
        o, tickets = buy(btok, w, 1)
        self.assertEqual((tickets[0]["tax_cents"], o["total_cents"]), (250, 1249))
        # a big fee stays exact: (100,000,000 + 1) x 13% = 13,000,000.13 -> 13,000,000
        w = shop(price=1, fee=100000000, bps=1300)
        o, tickets = buy(btok, w, 1)
        self.assertEqual((tickets[0]["tax_cents"], o["total_cents"]), (13000000, 113000001))

    def test_two_ticket_types_in_one_order(self):
        w = shop(price=1000, fee=100, bps=1300)
        vip = make_tt(w["otok"], w["org"]["id"], w["event"]["id"], name="VIP", price_cents=5555, fee_cents=0, quantity=5)
        _, btok = register()
        r = call("POST", "/api/events/%s/orders" % w["event"]["id"], btok,
                 {"items": [{"ticket_type_id": w["tt"]["id"], "quantity": 2}, {"ticket_type_id": vip["id"], "quantity": 1}]},
                 {"Idempotency-Key": str(uuid.uuid4())})
        self.assertEqual(r.status, 201, r)
        t_general, t_vip = tax(1100, 1300), tax(5555, 1300)   # 143 and 722.15 -> 722
        self.assertEqual((t_general, t_vip), (143, 722))
        self.assertEqual(money(r.json["order"]), {"subtotal_cents": 7555, "discount_cents": 0, "fees_cents": 200,
                                                  "tax_cents": 2 * 143 + 722, "total_cents": 7555 + 200 + 1008})

    def test_free_only_when_the_total_is_zero(self):
        _, btok = register()
        # price 0 with a fee is not free
        w = shop(price=0, fee=100)
        r = place(btok, w, 1)
        self.assertEqual((r.status, r.json["order"]["status"], r.json["order"]["total_cents"]), (201, "pending", 100))
        self.assertNotIn("tickets", {k: v for k, v in r.json.items() if v})
        o, tickets = pay(btok, r.json["order"]["id"])
        self.assertEqual((o["status"], tickets[0]["price_paid_cents"], tickets[0]["fee_cents"]), ("paid", 0, 100))
        self.assertEqual(ledger(w)["summary"]["gross_cents"], 100)
        # price 0, no fee, with tax: the total is 0, so it is created paid
        w = shop(price=0, fee=0, bps=1300)
        r = place(btok, w, 2)
        self.assertEqual((r.status, r.json["order"]["status"], r.json["order"]["total_cents"]), (201, "paid", 0))
        self.assertEqual(len(r.json["tickets"]), 2)

    def test_later_changes_never_touch_existing_orders(self):
        w = shop(price=1000, fee=100, bps=1000)
        o, e, t = w["org"]["id"], w["event"]["id"], w["tt"]["id"]
        _, btok = register()
        want = {"subtotal_cents": 1000, "discount_cents": 0, "fees_cents": 100, "tax_cents": 110, "total_cents": 1210}
        pending = place(btok, w, 1).json["order"]
        paid, _ = buy(btok, w, 1)
        self.assertEqual(self.ok(call("PATCH", "/api/orgs/%s/events/%s/ticket-types/%s" % (o, e, t), w["otok"], {"price_cents": 9000, "fee_cents": 900}))["ticket_type"]["fee_cents"], 900)
        self.ok(call("PATCH", "/api/orgs/%s/events/%s" % (o, e), w["otok"], {"tax_rate_bps": 2500}))
        self.assertEqual(money(self.ok(call("GET", "/api/orders/" + pending["id"], btok))["order"]), want)
        got = self.ok(call("GET", "/api/orders/" + paid["id"], btok))
        self.assertEqual(money(got["order"]), want)
        self.assertEqual((got["tickets"][0]["price_paid_cents"], got["tickets"][0]["fee_cents"], got["tickets"][0]["tax_cents"]), (1000, 100, 110))
        po, pt = pay(btok, pending["id"])   # the held order is paid at the price it was created with
        self.assertEqual(money(po), want)
        self.assertEqual((pt[0]["price_paid_cents"], pt[0]["fee_cents"], pt[0]["tax_cents"]), (1000, 100, 110))
        # a new order uses the new numbers: (9000 + 900) x 25% = 2475
        new, nt = buy(btok, w, 1)
        self.assertEqual(money(new), {"subtotal_cents": 9000, "discount_cents": 0, "fees_cents": 900, "tax_cents": 2475, "total_cents": 12375})
        self.assertEqual(ledger(w)["summary"]["gross_cents"], 1210 + 1210 + 12375)

    def test_csv_import_tickets_cost_nothing(self):
        w = shop(price=1000, fee=100, bps=1300)
        raw, h = multipart("file", "a.csv", b"email,name,ticket_type\nguest@example.com,Guest,General\n", "text/csv")
        r = call("POST", "/api/orgs/%s/events/%s/attendees/import" % (w["org"]["id"], w["event"]["id"]), w["otok"], raw=raw, headers=h)
        self.assertEqual((r.status, r.json["imported"]), (200, 1), r)
        att = items_of(call("GET", "/api/orgs/%s/events/%s/attendees" % (w["org"]["id"], w["event"]["id"]), w["otok"]))
        self.assertEqual(len(att), 1)
        self.assertEqual((att[0]["price_paid_cents"], att[0]["fee_cents"], att[0]["tax_cents"]), (0, 0, 0))
        s = ledger(w)
        self.assertEqual(s["items"], [])
        self.assertEqual((s["summary"]["gross_cents"], s["summary"]["fees_cents"], s["summary"]["tax_cents"]), (0, 0, 0))

    def test_waitlist_promotion_pays_the_fee_and_tax(self):
        w = shop(price=0, fee=100, bps=1000, quantity=1)
        _, btok = register()
        _, a = register()
        hold = place(btok, w, 1).json["order"]
        wl = "/api/events/%s/ticket-types/%s/waitlist" % (w["event"]["id"], w["tt"]["id"])
        self.ok(call("POST", wl, a), 201)
        self.ok(call("POST", "/api/orders/%s/cancel" % hold["id"], btok))
        mine = items_of(call("GET", "/api/me/orders", a))
        self.assertEqual(len(mine), 1)
        # price 0, but the fee and its tax are owed: 100 + 10. Not free, so it is pending (D29)
        self.assertEqual((mine[0]["status"], mine[0]["total_cents"], mine[0]["discount_cents"]), ("pending", 110, 0))


class RefundsAndCancel(Case):
    def test_a_refund_keeps_the_fee(self):
        w = shop(price=1000, fee=200, bps=1300)
        _, btok = register()
        o, tickets = buy(btok, w, 2)
        each_tax = tax(1200, 1300)
        self.assertEqual((each_tax, o["total_cents"]), (156, 2712))
        j = self.ok(refund(w, o["id"], [tickets[0]["id"]]), 201)
        self.assertEqual(j["refund"]["amount_cents"], 1000 + 156)   # price paid + tax, never the fee
        self.assertEqual(j["order"]["status"], "partially_refunded")
        got = {t["id"]: t for t in self.ok(call("GET", "/api/orders/" + o["id"], btok))["tickets"]}
        self.assertEqual((got[tickets[0]["id"]]["status"], got[tickets[0]["id"]]["refunded_cents"]), ("void", 1156))
        self.assertEqual((got[tickets[1]["id"]]["status"], got[tickets[1]["id"]]["refunded_cents"]), ("valid", 0))
        self.assertEqual(got[tickets[0]["id"]]["fee_cents"], 200)   # what it cost never changes
        self.assertEqual(self.ok(call("GET", "/api/orders/" + o["id"], btok))["order"]["total_cents"], 2712)
        led = ledger(w)
        self.assertEqual([(e["type"], e["amount_cents"]) for e in led["items"]], [("payment", 2712), ("refund", 1156)])
        s = led["summary"]
        self.assertEqual((s["gross_cents"], s["refunded_cents"], s["net_cents"]), (2712, 1156, 1556))
        self.assertEqual(s["fees_cents"], 400)   # both fees were charged and neither was refunded
        self.assertEqual(s["tax_cents"], 156)    # the refunded ticket's tax went back
        # the second ticket too: the order is refunded, and the two fees are what is left
        j = self.ok(refund(w, o["id"], [tickets[1]["id"]]), 201)
        self.assertEqual((j["refund"]["amount_cents"], j["order"]["status"]), (1156, "refunded"))
        s = ledger(w)["summary"]
        self.assertEqual((s["gross_cents"], s["refunded_cents"], s["net_cents"], s["fees_cents"], s["tax_cents"]), (2712, 2312, 400, 400, 0))

    def test_a_refund_of_several_tickets_sums_them(self):
        w = shop(price=333, fee=50, bps=777)
        _, btok = register()
        o, tickets = buy(btok, w, 3)
        each_tax = tax(383, 777)   # 29.7591 -> 30
        self.assertEqual(each_tax, 30)
        j = self.ok(refund(w, o["id"], [t["id"] for t in tickets]), 201)
        self.assertEqual(j["refund"]["amount_cents"], 3 * (333 + 30))
        got = self.ok(call("GET", "/api/orders/" + o["id"], btok))["tickets"]
        self.assertEqual([t["refunded_cents"] for t in got], [363] * 3)

    def test_cancelling_the_event_returns_the_fee_too(self):
        w = shop(price=1000, fee=200, bps=1300)
        _, b1 = register()
        _, b2 = register()
        o1, t1 = buy(b1, w, 2)
        o2, t2 = buy(b2, w, 1)
        self.ok(refund(w, o1["id"], [t1[0]["id"]]), 201)                       # an ordinary refund first: 1156, fee kept
        self.ok(call("POST", "/api/orgs/%s/events/%s/check-in" % (w["org"]["id"], w["event"]["id"]), w["otok"], {"code": t2[0]["code"]}))
        r = call("POST", "/api/orgs/%s/events/%s/cancel" % (w["org"]["id"], w["event"]["id"]), w["otok"])
        self.assertEqual(r.status, 200, r)
        got1 = {t["id"]: t for t in self.ok(call("GET", "/api/orders/" + o1["id"], b1))["tickets"]}
        self.assertEqual(got1[t1[0]["id"]]["refunded_cents"], 1156)            # already void: untouched, its fee stays kept
        self.assertEqual(got1[t1[1]["id"]]["refunded_cents"], 1356)            # price + fee + tax
        got2 = self.ok(call("GET", "/api/orders/" + o2["id"], b2))
        self.assertEqual((got2["tickets"][0]["status"], got2["tickets"][0]["refunded_cents"]), ("void", 1356))  # checked in, still refunded
        self.assertEqual(got2["order"]["status"], "refunded")
        led = ledger(w)
        refunds = sorted(e["amount_cents"] for e in led["items"] if e["type"] == "refund")
        self.assertEqual(sum(refunds), 1156 + 1356 + 1356)
        s = led["summary"]
        self.assertEqual(s["gross_cents"], 3 * 1356)
        self.assertEqual(s["refunded_cents"], 1156 + 1356 + 1356)             # the sum of refunded_cents over every void ticket
        self.assertEqual(s["net_cents"], 200)                                  # the one fee an ordinary refund kept
        self.assertEqual((s["fees_cents"], s["tax_cents"]), (200, 0))

    def test_a_leads_summary_is_their_slice(self):
        """Addendum A's ledger slice with addendum B's two new sums (D28)."""
        _, otok = register()
        org = make_org(otok)
        team = call("POST", "/api/orgs/%s/teams" % org["id"], otok, {"name": "Music"}).json["team"]
        mail = email()
        lead, ltok = register(mail=mail)
        add_member(otok, org["id"], mail, "staff")
        self.ok(call("POST", "/api/orgs/%s/teams/%s/members" % (org["id"], team["id"]), otok, {"user_id": lead["id"], "role": "lead"}), 201)
        _, btok = register()
        worlds = []
        for team_id, price, fee in ((team["id"], 1000, 200), (None, 5000, 700)):
            kw = {"team_id": team_id} if team_id else {}
            ev = make_event(otok, org["id"], tax_rate_bps=1000, **kw)
            t = make_tt(otok, org["id"], ev["id"], price_cents=price, fee_cents=fee, quantity=10)
            publish(otok, org["id"], ev["id"])
            w = {"otok": otok, "org": org, "event": ev, "tt": t}
            w["order"], w["tickets"] = buy(btok, w, 2)
            worlds.append(w)
        led_w, other_w = worlds   # per ticket: 1000 + 200 + 120 = 1320, and 5000 + 700 + 570 = 6270
        path = "/api/orgs/%s/ledger" % org["id"]
        s = self.ok(call("GET", path, ltok))["summary"]
        self.assertEqual((s["gross_cents"], s["refunded_cents"], s["net_cents"], s["fees_cents"], s["tax_cents"]), (2640, 0, 2640, 400, 240))
        j = self.ok(refund(led_w, led_w["order"]["id"], [led_w["tickets"][0]["id"]], tok=ltok), 201)   # the lead refunds: fee kept
        self.assertEqual(j["refund"]["amount_cents"], 1120)
        s = self.ok(call("GET", path, ltok))["summary"]
        self.assertEqual((s["gross_cents"], s["refunded_cents"], s["net_cents"], s["fees_cents"], s["tax_cents"]), (2640, 1120, 1520, 400, 120))
        s = self.ok(call("GET", path, otok))["summary"]   # the owner sees both events
        self.assertEqual((s["gross_cents"], s["refunded_cents"], s["fees_cents"], s["tax_cents"]), (2640 + 12540, 1120, 400 + 1400, 120 + 1140))

    def test_cancel_with_no_fee_matches_the_base_spec(self):
        w = shop(price=700)
        _, btok = register()
        o, tickets = buy(btok, w, 2)
        self.ok(call("POST", "/api/orgs/%s/events/%s/cancel" % (w["org"]["id"], w["event"]["id"]), w["otok"]))
        got = self.ok(call("GET", "/api/orders/" + o["id"], btok))
        self.assertEqual([t["refunded_cents"] for t in got["tickets"]], [700, 700])
        s = ledger(w)["summary"]
        self.assertEqual((s["gross_cents"], s["refunded_cents"], s["net_cents"], s["fees_cents"], s["tax_cents"]), (1400, 1400, 0, 0, 0))


if __name__ == "__main__":
    unittest.main()

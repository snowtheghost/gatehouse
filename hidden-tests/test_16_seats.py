"""Addendum B, section 3: reserved seats. Written by Wren by hand from docs/ADDENDUM-B.md alone."""
import csv
import io
import os
import random
import threading
import time
import unittest
import uuid
from gh import Case, call, register, make_org, make_event, make_tt, publish, items_of, multipart, GOOD_CARD
from test_15_fees_tax import pay, refund

HOLD = int(os.environ.get("ORDER_HOLD_SECONDS", "600"))


def hall(labels=("A1", "A2", "A3", "A4", "A5"), price=1000, published=True, **tt):
    """An owner, an org, an event with one seated ticket type."""
    owner, otok = register("Owner")
    org = make_org(otok)
    ev = make_event(otok, org["id"])
    body = {"name": "Stalls", "price_cents": price, "seats": list(labels)}
    body.update(tt)
    r = call("POST", "/api/orgs/%s/events/%s/ticket-types" % (org["id"], ev["id"]), otok, body)
    assert r.status == 201, r
    if published:
        ev = publish(otok, org["id"], ev["id"])
    return {"owner": owner, "otok": otok, "org": org, "event": ev, "tt": r.json["ticket_type"]}


def tts(w, tail=""):
    return "/api/orgs/%s/events/%s/ticket-types%s" % (w["org"]["id"], w["event"]["id"], tail)


def seat_map(w, tt=None, query="?limit=100"):
    return items_of(call("GET", "/api/events/%s/ticket-types/%s/seats%s" % (w["event"]["id"], (tt or w["tt"])["id"], query)))


def statuses(w, tt=None):
    return {s["label"]: s["status"] for s in seat_map(w, tt)}


def sit(tok, w, seats, key=None, tt=None, **extra):
    body = {"items": [{"ticket_type_id": (tt or w["tt"])["id"], "seats": list(seats)}]}
    body.update(extra)
    return call("POST", "/api/events/%s/orders" % w["event"]["id"], tok, body, {"Idempotency-Key": key or str(uuid.uuid4())})


def remaining(w, tt=None):
    tid = (tt or w["tt"])["id"]
    return [t for t in call("GET", "/api/events/" + w["event"]["id"]).json["ticket_types"] if t["id"] == tid][0]["remaining"]


class SeatedTypes(Case):
    def test_create_and_shape(self):
        w = hall(["A12", "BAL-3", "b7"])
        t = w["tt"]
        self.assertIs(t["seated"], True)
        self.assertEqual((t["quantity"], t["remaining"]), (3, 3))   # its quantity is the number of seats
        plain = make_tt(w["otok"], w["org"]["id"], w["event"]["id"], name="Standing")
        self.assertIs(plain["seated"], False)
        pub = {x["id"]: x for x in call("GET", "/api/events/" + w["event"]["id"]).json["ticket_types"]}
        self.assertEqual((pub[t["id"]]["seated"], pub[t["id"]]["remaining"], pub[plain["id"]]["seated"]), (True, 3, False))
        org_view = {x["id"]: x for x in call("GET", "/api/orgs/%s/events/%s" % (w["org"]["id"], w["event"]["id"]), w["otok"]).json["ticket_types"]}
        self.assertIs(org_view[t["id"]]["seated"], True)

    def test_create_validation(self):
        _, otok = register()
        org = make_org(otok)
        ev = make_event(otok, org["id"])
        w = {"org": org, "event": ev}
        base = {"name": "S", "price_cents": 100}
        bad = [dict(base), dict(base, seats=["A1"], quantity=1), dict(base, seats=[]), dict(base, seats="A1"), dict(base, seats=[1, 2]),
               dict(base, seats=[""]), dict(base, seats=["ABCDEFGHIJK"]), dict(base, seats=["A 1"]), dict(base, seats=["A_1"]), dict(base, seats=["A1", "A1"]),
               dict(base, seats=["a1", "A1"]), dict(base, seats=["S%d" % i for i in range(5001)]), dict(base, seats=None, quantity=None)]
        for body in bad:
            self.err(call("POST", tts(w), otok, body), 400, "validation_error")
        self.assertEqual(call("GET", "/api/orgs/%s/events/%s" % (org["id"], ev["id"]), otok).json["ticket_types"], [])
        for good in (["A"], ["ABCDEFGHIJ"], ["A-1", "a-2", "9"]):
            self.ok(call("POST", tts(w), otok, dict(base, seats=good)), 201)
        big = self.ok(call("POST", tts(w), otok, dict(base, seats=["S%d" % i for i in range(5000)])), 201)["ticket_type"]
        self.assertEqual((big["quantity"], big["remaining"]), (5000, 5000))

    def test_seats_cannot_change(self):
        w = hall(["A1", "A2"])
        path = tts(w, "/" + w["tt"]["id"])
        self.err(call("PATCH", path, w["otok"], {"seats": ["A1", "A2", "A3"]}), 400, "validation_error")
        self.err(call("PATCH", path, w["otok"], {"quantity": 5}), 400, "validation_error")
        self.err(call("PATCH", path, w["otok"], {"name": "Renamed", "quantity": 2}), 400, "validation_error")
        j = self.ok(call("PATCH", path, w["otok"], {"name": "Circle", "price_cents": 2000, "max_per_order": 2}))
        self.assertEqual((j["ticket_type"]["name"], j["ticket_type"]["seated"], j["ticket_type"]["quantity"]), ("Circle", True, 2))
        self.assertEqual([s["label"] for s in seat_map(w)], ["A1", "A2"])
        # an unseated type cannot be given seats either: it has a quantity
        plain = make_tt(w["otok"], w["org"]["id"], w["event"]["id"], name="Standing")
        self.err(call("PATCH", tts(w, "/" + plain["id"]), w["otok"], {"seats": ["Z1"]}), 400, "validation_error")
        self.assertIs(self.ok(call("PATCH", tts(w, "/" + plain["id"]), w["otok"], {"quantity": 7}))["ticket_type"]["seated"], False)


class SeatMap(Case):
    def test_map(self):
        labels = ["B2", "a1", "BAL-3", "A10", "C-1"]
        w = hall(labels)
        got = call("GET", "/api/events/%s/ticket-types/%s/seats" % (w["event"]["id"], w["tt"]["id"]))   # anyone
        items = items_of(got)
        self.assertEqual([s["label"] for s in items], labels)   # the order they were created, the label as it was created
        self.assertEqual([s["status"] for s in items], ["available"] * 5)
        self.assertEqual(set(items[0]), {"label", "status"})
        page = call("GET", "/api/events/%s/ticket-types/%s/seats?limit=2" % (w["event"]["id"], w["tt"]["id"])).json
        seen = [s["label"] for s in page["items"]]
        while page["next_cursor"]:
            page = call("GET", "/api/events/%s/ticket-types/%s/seats?limit=2&cursor=%s" % (w["event"]["id"], w["tt"]["id"], page["next_cursor"])).json
            seen += [s["label"] for s in page["items"]]
        self.assertEqual(seen, labels)
        self.err(call("GET", "/api/events/%s/ticket-types/tt_nope/seats" % w["event"]["id"]), 404, "not_found")
        self.err(call("GET", "/api/events/evt_nope/ticket-types/%s/seats" % w["tt"]["id"]), 404, "not_found")
        plain = make_tt(w["otok"], w["org"]["id"], w["event"]["id"], name="Standing")
        self.assertEqual(seat_map(w, plain), [])   # D30

    def test_only_published_events(self):
        w = hall(["A1"], published=False)
        path = "/api/events/%s/ticket-types/%s/seats" % (w["event"]["id"], w["tt"]["id"])
        self.err(call("GET", path), 404, "not_found")
        self.err(call("GET", path, w["otok"]), 404, "not_found")   # a public route: the owner gets the public answer
        publish(w["otok"], w["org"]["id"], w["event"]["id"])
        self.assertEqual(call("GET", path).status, 200)

    def test_held_sold_and_freed(self):
        w = hall(["A1", "A2", "A3"])
        _, a = register()
        _, b = register()
        r = sit(a, w, ["a2"])                       # matched ignoring case
        self.assertEqual((r.status, r.json["order"]["status"], r.json["order"]["total_cents"]), (201, "pending", 1000))
        self.assertEqual(statuses(w), {"A1": "available", "A2": "held", "A3": "available"})
        self.assertEqual(remaining(w), 2)
        self.assertEqual((r.json["order"]["items"][0]["quantity"], r.json["order"]["items"][0]["seats"]), (1, ["A2"]))   # D37
        o, tickets = pay(a, r.json["order"]["id"])
        self.assertEqual([t["seat"] for t in tickets], ["A2"])   # the label as it was created
        self.assertEqual(statuses(w)["A2"], "sold")
        held = sit(b, w, ["a3", "A1"])
        self.assertEqual(held.status, 201, held)
        self.assertEqual(held.json["order"]["items"][0]["seats"], ["A1", "A3"])   # as created, in seat map order
        self.assertEqual(self.ok(call("GET", "/api/orders/" + held.json["order"]["id"], b))["order"]["items"][0]["seats"], ["A1", "A3"])
        self.assertEqual(statuses(w), {"A1": "held", "A2": "sold", "A3": "held"})
        self.assertEqual(remaining(w), 0)
        self.ok(call("POST", "/api/orders/%s/cancel" % held.json["order"]["id"], b))   # a cancellation frees them
        self.assertEqual(statuses(w), {"A1": "available", "A2": "sold", "A3": "available"})
        self.ok(refund(w, o["id"], [tickets[0]["id"]]), 201)                            # so does a refund
        self.assertEqual(statuses(w), {"A1": "available", "A2": "available", "A3": "available"})
        self.assertEqual(remaining(w), 3)
        again = sit(b, w, ["A2"])                   # a freed seat can be bought again
        self.assertEqual(again.status, 201, again)
        _, t2 = pay(b, again.json["order"]["id"])
        self.assertEqual(t2[0]["seat"], "A2")

    @unittest.skipUnless(HOLD <= 5, "needs the app started with ORDER_HOLD_SECONDS <= 5")
    def test_expiry_frees_the_seat(self):
        w = hall(["A1", "A2"])
        _, a = register()
        self.assertEqual(sit(a, w, ["A1"]).status, 201)
        self.assertEqual(statuses(w)["A1"], "held")
        deadline = time.time() + HOLD + 10
        while time.time() < deadline and statuses(w)["A1"] != "available":
            time.sleep(0.5)
        self.assertEqual(statuses(w), {"A1": "available", "A2": "available"})
        self.assertEqual(remaining(w), 2)


class BuyingSeats(Case):
    def test_line_validation(self):
        w = hall(["A1", "A2", "A3", "A4"], max_per_order=2)
        plain = make_tt(w["otok"], w["org"]["id"], w["event"]["id"], name="Standing")
        _, a = register()
        post = lambda items: call("POST", "/api/events/%s/orders" % w["event"]["id"], a, {"items": items}, {"Idempotency-Key": str(uuid.uuid4())})
        st, pl = w["tt"]["id"], plain["id"]
        bad = [[{"ticket_type_id": st, "quantity": 1}],                                   # quantity for a seated type
               [{"ticket_type_id": pl, "seats": ["A1"]}],                                 # seats for an unseated one
               [{"ticket_type_id": st, "seats": ["Z9"]}],                                 # an unknown label
               [{"ticket_type_id": st, "seats": ["A1", "A1"]}],                           # the same seat twice
               [{"ticket_type_id": st, "seats": ["A1", "a1"]}],                           # ... ignoring case
               [{"ticket_type_id": st, "seats": ["A1"]}, {"ticket_type_id": st, "seats": ["A1"]}],   # ... across two lines of one order
               [{"ticket_type_id": st, "seats": ["A1"], "quantity": 1}],
               [{"ticket_type_id": st, "seats": []}], [{"ticket_type_id": st, "seats": "A1"}], [{"ticket_type_id": st, "seats": [1]}],
               [{"ticket_type_id": st}]]
        for items in bad:
            self.err(post(items), 400, "validation_error")
        self.err(post([{"ticket_type_id": st, "seats": ["A1", "A2", "A3"]}]), 400, "max_per_order_exceeded")   # max_per_order counts seats
        self.err(post([{"ticket_type_id": st, "seats": ["A1", "A2"]}, {"ticket_type_id": st, "seats": ["A3"]}]), 400, "max_per_order_exceeded")
        self.assertEqual(set(statuses(w).values()), {"available"})   # nothing was held by any refusal
        # an unknown label is 400 even when another seat in the request is taken (400 before 409)
        _, b = register()
        self.assertEqual(sit(b, w, ["A4"]).status, 201)
        self.err(post([{"ticket_type_id": st, "seats": ["A4", "Z9"]}]), 400, "validation_error")
        # two lines for one seated type are added together, and a seated and an unseated line can share an order
        r = post([{"ticket_type_id": st, "seats": ["A1"]}, {"ticket_type_id": st, "seats": ["A2"]}, {"ticket_type_id": pl, "quantity": 2}])
        self.assertEqual(r.status, 201, r)
        self.assertEqual(r.json["order"]["total_cents"], 2 * 1000 + 2 * 2500)
        _, tickets = pay(a, r.json["order"]["id"])
        self.assertEqual(sorted(t["seat"] or "" for t in tickets), ["", "", "A1", "A2"])   # unseated tickets have seat null
        self.assertEqual([t["seat"] for t in tickets if t["seat"] is None], [None, None])

    def test_seat_unavailable_holds_nothing(self):
        w = hall(["A1", "A2", "A3"])
        _, a = register()
        _, b = register()
        first = sit(a, w, ["A1"])
        self.assertEqual(first.status, 201, first)
        self.err(sit(b, w, ["A1"]), 409, "seat_unavailable")                # held
        self.err(sit(b, w, ["A2", "A1", "A3"]), 409, "seat_unavailable")    # any one of them
        self.assertEqual(statuses(w), {"A1": "held", "A2": "available", "A3": "available"})   # nothing is held
        self.assertEqual(items_of(call("GET", "/api/me/orders", b)), [])
        pay(a, first.json["order"]["id"])
        self.err(sit(b, w, ["a1"]), 409, "seat_unavailable")                # sold
        self.err(sit(a, w, ["A1"]), 409, "seat_unavailable")                # even for its owner
        self.assertEqual(sit(b, w, ["A2", "A3"]).status, 201)
        self.assertEqual(remaining(w), 0)

    def test_seat_order_and_case_do_not_change_an_idempotent_body(self):
        w = hall(["A1", "A2", "A3"])
        _, a = register()
        key = str(uuid.uuid4())
        first = sit(a, w, ["A1", "A2"], key)
        self.assertEqual(first.status, 201, first)
        for same in (["A2", "A1"], ["a2", "a1"], ["A1", "A2"]):
            r = sit(a, w, same, key)
            self.assertEqual((r.status, r.json["order"]["id"]), (201, first.json["order"]["id"]), r)
        self.err(sit(a, w, ["A1", "A3"], key), 409, "idempotency_conflict")
        self.err(sit(a, w, ["A1"], key), 409, "idempotency_conflict")
        self.assertEqual(statuses(w), {"A1": "held", "A2": "held", "A3": "available"})
        self.assertEqual(len(items_of(call("GET", "/api/me/orders", a))), 1)

    def test_fees_tax_and_promo_work_on_seats(self):
        w = hall(["A1", "A2"], price=1000, fee_cents=100)
        self.ok(call("PATCH", "/api/orgs/%s/events/%s" % (w["org"]["id"], w["event"]["id"]), w["otok"], {"tax_rate_bps": 1000}))
        self.ok(call("POST", "/api/orgs/%s/events/%s/promo-codes" % (w["org"]["id"], w["event"]["id"]), w["otok"],
                     {"code": "SEATS", "discount_type": "percent", "discount_value": 50}), 201)
        _, a = register()
        r = sit(a, w, ["A1", "A2"], promo_code="SEATS")
        self.assertEqual(r.status, 201, r)
        o = r.json["order"]   # per seat: 500 paid, 100 fee, tax (600 x 10%) = 60
        self.assertEqual((o["subtotal_cents"], o["discount_cents"], o["fees_cents"], o["tax_cents"], o["total_cents"]), (2000, 1000, 200, 120, 1320))


    def test_a_taken_seat_outranks_a_used_up_code(self):
        """D24: seat_unavailable comes before the two promo 409s."""
        w = hall(["A1", "A2"])
        self.ok(call("POST", "/api/orgs/%s/events/%s/promo-codes" % (w["org"]["id"], w["event"]["id"]), w["otok"],
                     {"code": "ONE-USE", "discount_type": "percent", "discount_value": 10, "max_redemptions": 1}), 201)
        _, a = register()
        _, b = register()
        self.assertEqual(sit(a, w, ["A1"], promo_code="ONE-USE").status, 201)      # a holds A1 and the only redemption
        self.err(sit(b, w, ["A1"], promo_code="ONE-USE"), 409, "seat_unavailable")  # both are true: the seat answers
        self.err(sit(a, w, ["A1"], promo_code="ONE-USE"), 409, "seat_unavailable")
        self.err(sit(b, w, ["A2"], promo_code="ONE-USE"), 409, "promo_code_exhausted")
        self.assertEqual(statuses(w), {"A1": "held", "A2": "available"})


class SeatsElsewhere(Case):
    def test_tickets_checkin_attendees_and_export_show_the_seat(self):
        w = hall(["A1", "B-2"])
        plain = make_tt(w["otok"], w["org"]["id"], w["event"]["id"], name="Standing")
        _, a = register("Seat Holder")
        r = call("POST", "/api/events/%s/orders" % w["event"]["id"], a,
                 {"items": [{"ticket_type_id": w["tt"]["id"], "seats": ["b-2"]}, {"ticket_type_id": plain["id"], "quantity": 1}]}, {"Idempotency-Key": str(uuid.uuid4())})
        self.assertEqual(r.status, 201, r)
        o, tickets = pay(a, r.json["order"]["id"])
        seated = [t for t in tickets if t["seat"]][0]
        standing = [t for t in tickets if not t["seat"]][0]
        self.assertEqual((seated["seat"], standing["seat"]), ("B-2", None))
        got = self.ok(call("GET", "/api/orders/" + o["id"], a))
        self.assertEqual(sorted(t["seat"] or "" for t in got["tickets"]), ["", "B-2"])
        self.assertEqual(sorted(t["seat"] or "" for t in items_of(call("GET", "/api/me/tickets", a))), ["", "B-2"])
        base = "/api/orgs/%s/events/%s" % (w["org"]["id"], w["event"]["id"])
        ci = self.ok(call("POST", base + "/check-in", w["otok"], {"code": seated["code"]}))
        self.assertEqual(ci["ticket"]["seat"], "B-2")
        self.assertIsNone(self.ok(call("POST", base + "/check-in", w["otok"], {"code": standing["code"]}))["ticket"]["seat"])
        att = {t["id"]: t for t in items_of(call("GET", base + "/attendees", w["otok"]))}
        self.assertEqual((att[seated["id"]]["seat"], att[standing["id"]]["seat"]), ("B-2", None))
        rows = list(csv.reader(io.StringIO(call("GET", base + "/attendees.csv", w["otok"]).raw.decode("utf-8"))))
        self.assertEqual(rows[0], ["ticket_id", "email", "name", "ticket_type", "seat", "status", "checked_in_at"])   # seat after ticket_type
        by_id = {row[0]: row for row in rows[1:]}
        self.assertEqual((by_id[seated["id"]][4], by_id[standing["id"]][4]), ("B-2", ""))
        self.assertEqual(by_id[seated["id"]][3], "Stalls")

    def test_a_transferred_ticket_keeps_its_seat(self):
        w = hall(["A1", "B-2"])
        from gh import email as _email
        a_mail = _email()
        _, a = register("Seat Buyer", mail=a_mail)
        o, tickets = pay(a, sit(a, w, ["b-2"]).json["order"]["id"])
        b_mail = _email()
        _, b = register("Seat Taker", mail=b_mail)
        j = self.ok(call("POST", "/api/tickets/%s/transfer" % tickets[0]["id"], a, {"to_email": b_mail}))
        self.assertEqual((j["ticket"]["seat"], j["ticket"]["holder_email"]), ("B-2", b_mail))
        mine = self.ok(call("GET", "/api/tickets/" + tickets[0]["id"], b))["ticket"]
        self.assertEqual((mine["seat"], mine["transfer_count"]), ("B-2", 1))
        self.assertEqual(statuses(w), {"A1": "available", "B-2": "sold"})
        ci = self.ok(call("POST", "/api/orgs/%s/events/%s/check-in" % (w["org"]["id"], w["event"]["id"]), w["otok"], {"code": mine["code"]}))
        self.assertEqual(ci["ticket"]["seat"], "B-2")

    def test_csv_import_refuses_rows_for_a_seated_type(self):
        w = hall(["A1", "A2"])
        make_tt(w["otok"], w["org"]["id"], w["event"]["id"], name="Standing")
        raw, h = multipart("file", "a.csv", b"email,name,ticket_type\none@example.com,One,Stalls\ntwo@example.com,Two,Standing\n", "text/csv")
        r = call("POST", "/api/orgs/%s/events/%s/attendees/import" % (w["org"]["id"], w["event"]["id"]), w["otok"], raw=raw, headers=h)
        self.assertEqual(r.status, 200, r)
        self.assertEqual(r.json["imported"], 1)
        self.assertEqual(len(r.json["errors"]), 1)   # the Stalls row, reported, not imported
        self.assertIsInstance(r.json["errors"][0]["reason"], str)
        self.assertEqual(set(statuses(w).values()), {"available"})
        self.assertEqual(remaining(w), 2)

    def test_waitlist_takes_the_freed_seat(self):
        w = hall(["A1", "A2"])
        _, holder = register()
        _, other = register()
        _, a = register()
        wl = "/api/events/%s/ticket-types/%s/waitlist" % (w["event"]["id"], w["tt"]["id"])
        self.err(call("POST", wl, a), 409, "not_sold_out")                    # remaining is the available seats
        h1 = sit(holder, w, ["A1"]).json["order"]
        o2, t2 = pay(other, sit(other, w, ["A2"]).json["order"]["id"])
        self.assertEqual(self.ok(call("POST", wl, a), 201)["position"], 1)
        self.ok(call("POST", "/api/orders/%s/cancel" % h1["id"], holder))
        mine = items_of(call("GET", "/api/me/orders", a))
        self.assertEqual([(o["status"], o["total_cents"]) for o in mine], [("pending", 1000)])   # a pending order for that seat
        self.assertEqual(mine[0]["items"][0]["seats"], ["A1"])
        self.assertEqual(statuses(w), {"A1": "held", "A2": "sold"})                              # the waitlist took it first
        _, late = register()
        self.err(sit(late, w, ["A1"]), 409, "seat_unavailable")
        _, tickets = pay(a, mine[0]["id"])
        self.assertEqual([t["seat"] for t in tickets], ["A1"])
        self.assertEqual(statuses(w), {"A1": "sold", "A2": "sold"})
        # a refund frees a seat for the next in line too
        _, b = register()
        self.ok(call("POST", wl, b), 201)
        self.ok(refund(w, o2["id"], [t2[0]["id"]]), 201)
        nxt = items_of(call("GET", "/api/me/orders", b))
        self.assertEqual(len(nxt), 1)
        _, tb = pay(b, nxt[0]["id"])
        self.assertEqual(tb[0]["seat"], "A2")


class SeatRush(Case):
    def test_one_seat_many_buyers(self):
        w = hall(["A1"])
        buyers = [register()[1] for _ in range(12)]
        res = []
        start = threading.Event()

        def go(tok):
            start.wait()
            res.append(sit(tok, w, ["A1"]))

        ts = [threading.Thread(target=go, args=(t,)) for t in buyers]
        [t.start() for t in ts]
        start.set()
        [t.join() for t in ts]
        codes = sorted((r.status, (r.json.get("error") or {}).get("code")) for r in res)
        self.assertEqual(codes, [(201, None)] + [(409, "seat_unavailable")] * 11, codes)
        self.assertEqual(statuses(w), {"A1": "held"})

    def test_overlapping_orders_never_share_a_seat(self):
        labels = ["A1", "A2", "A3", "A4", "A5"]
        for round_no in range(3):
            w = hall(labels)
            rnd = random.Random(round_no)
            asks = [rnd.sample(labels, 2) for _ in range(12)]
            buyers = [register()[1] for _ in asks]
            res = [None] * len(asks)
            start = threading.Event()

            def go(i):
                start.wait()
                res[i] = sit(buyers[i], w, asks[i])

            ts = [threading.Thread(target=go, args=(i,)) for i in range(len(asks))]
            [t.start() for t in ts]
            start.set()
            [t.join() for t in ts]
            won = []
            for i, r in enumerate(res):
                self.assertIn(r.status, (201, 409), r)   # a normal response, never a 500 or a timeout
                if r.status == 409:
                    self.assertEqual(r.json["error"]["code"], "seat_unavailable", r)
                else:
                    won += asks[i]
            self.assertEqual(len(won), len(set(won)), "a seat went to two orders: %r" % sorted(won))
            self.assertGreaterEqual(len(won), 2)
            got = statuses(w)
            self.assertEqual(sorted(l for l, s in got.items() if s == "held"), sorted(won))
            self.assertEqual(remaining(w), 5 - len(won))


if __name__ == "__main__":
    unittest.main()

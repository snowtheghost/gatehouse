"""Correctness under load: no oversell, one order per key, one payment, one check-in, ledger balance."""
import threading
import unittest
import uuid
from concurrent.futures import ThreadPoolExecutor
from gh import Case, call, register, items_of, world, order, buy, GOOD_CARD

N = 40


def run_all(fns):
    with ThreadPoolExecutor(max_workers=len(fns)) as ex:
        return [f.result() for f in [ex.submit(fn) for fn in fns]]


class Load(Case):
    def test_no_oversell(self):
        w = world(quantity=10, max_per_order=3)
        toks = [register()[1] for _ in range(N)]
        rs = run_all([lambda t=t: order(t, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 1 + (i % 3)}])
                      for i, t in enumerate(toks)])
        self.assertTrue(all(r.status in (201, 409) for r in rs), [r for r in rs if r.status not in (201, 409)][:2])
        orders = items_of(call("GET", "/api/orgs/%s/orders?limit=100" % w["org"]["id"], w["otok"]))
        total_units = sum(o["total_cents"] for o in orders) // 2500
        self.assertLessEqual(total_units, 10, "oversold: %d units held for 10" % total_units)
        rem = call("GET", "/api/events/%s" % w["event"]["id"]).json["ticket_types"][0]["remaining"]
        self.assertEqual(rem, 10 - total_units)
        for r in rs:
            if r.status == 409:
                self.assertEqual(r.json["error"]["code"], "sold_out")

    def test_same_key_makes_one_order(self):
        w = world(quantity=50)
        _, tok = register()
        key = str(uuid.uuid4())
        rs = run_all([lambda: order(tok, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 2}], key) for _ in range(20)])
        self.assertTrue(all(r.status == 201 for r in rs), [r for r in rs if r.status != 201][:2])
        self.assertEqual(len({r.json["order"]["id"] for r in rs}), 1)
        self.assertEqual(len(items_of(call("GET", "/api/me/orders", tok))), 1)
        self.assertEqual(call("GET", "/api/events/%s" % w["event"]["id"]).json["ticket_types"][0]["remaining"], 48)

    def test_double_pay_charges_once(self):
        w = world(quantity=50, price_cents=1234)
        _, tok = register()
        oid = order(tok, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 2}]).json["order"]["id"]
        rs = run_all([lambda: call("POST", "/api/orders/%s/pay" % oid, tok, {"card_number": GOOD_CARD}) for _ in range(20)])
        self.assertEqual(sorted(set(r.status for r in rs)), [200, 409])
        self.assertEqual(sum(1 for r in rs if r.status == 200), 1)
        led = call("GET", "/api/orgs/%s/ledger" % w["org"]["id"], w["otok"]).json
        self.assertEqual(led["summary"]["gross_cents"], 2468)
        self.assertEqual(len(led["items"]), 1)
        self.assertEqual(len(call("GET", "/api/orders/%s" % oid, tok).json["tickets"]), 2)

    def test_double_check_in_one_wins(self):
        w = world()
        _, tok = register()
        _, tickets = buy(tok, w, 1)
        p = "/api/orgs/%s/events/%s/check-in" % (w["org"]["id"], w["event"]["id"])
        rs = run_all([lambda: call("POST", p, w["otok"], {"code": tickets[0]["code"]}) for _ in range(20)])
        self.assertEqual(sum(1 for r in rs if r.status == 200), 1)
        self.assertTrue(all(r.status == 409 and r.json["error"]["code"] == "already_checked_in" for r in rs if r.status != 200))

    def test_ledger_balances_after_concurrent_buying_and_refunding(self):
        w = world(quantity=200, price_cents=300, max_per_order=5)
        toks = [register()[1] for _ in range(20)]
        bought = run_all([lambda t=t: buy(t, w, 2) for t in toks])
        paid_total = sum(o["total_cents"] for o, _ in bought)

        def refund(o, tickets, n):
            return call("POST", "/api/orgs/%s/orders/%s/refunds" % (w["org"]["id"], o["id"]), w["otok"],
                        {"ticket_ids": [t["id"] for t in tickets[:n]]}, {"Idempotency-Key": str(uuid.uuid4())})

        # every order: two concurrent refunds of the same first ticket (one must lose), plus more buyers at once
        more = [register()[1] for _ in range(10)]
        fns = []
        for o, tickets in bought:
            fns.append(lambda o=o, t=tickets: refund(o, t, 1))
            fns.append(lambda o=o, t=tickets: refund(o, t, 1))
        fns += [lambda t=t: buy(t, w, 1) for t in more]
        rs = run_all(fns)
        refunds_ok = sum(1 for r in rs if hasattr(r, "status") and r.status == 201)
        self.assertEqual(refunds_ok, 20, "each ticket refunded exactly once")
        led = call("GET", "/api/orgs/%s/ledger?limit=100" % w["org"]["id"], w["otok"]).json
        self.assertEqual(led["summary"]["gross_cents"], paid_total + 10 * 300)
        self.assertEqual(led["summary"]["refunded_cents"], 20 * 300)
        self.assertEqual(led["summary"]["net_cents"], led["summary"]["gross_cents"] - led["summary"]["refunded_cents"])
        rem = call("GET", "/api/events/%s" % w["event"]["id"]).json["ticket_types"][0]["remaining"]
        self.assertEqual(rem, 200 - 40 + 20 - 10)

    def test_waitlist_promotes_each_unit_once_under_concurrent_cancels(self):
        w = world(quantity=5)
        holders = [register()[1] for _ in range(5)]
        oids = [order(t, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 1}]).json["order"]["id"] for t in holders]
        waiters = [register()[1] for _ in range(8)]
        for t in waiters:
            call("POST", "/api/events/%s/ticket-types/%s/waitlist" % (w["event"]["id"], w["tt"]["id"]), t)
        run_all([lambda t=t, o=o: call("POST", "/api/orders/%s/cancel" % o, t) for t, o in zip(holders, oids)])
        promoted = [len(items_of(call("GET", "/api/me/orders", t))) for t in waiters]
        self.assertEqual(promoted, [1, 1, 1, 1, 1, 0, 0, 0], "first come, first served, one per unit")
        self.assertEqual(call("GET", "/api/events/%s" % w["event"]["id"]).json["ticket_types"][0]["remaining"], 0)


if __name__ == "__main__":
    unittest.main()

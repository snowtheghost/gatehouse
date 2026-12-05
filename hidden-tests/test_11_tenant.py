"""Tenant isolation, exhaustively. The scoring calls it critical (8 points each) when someone
outside an org can change anything inside it. Org A's owner is a full owner of A and a stranger
to B. Every route that takes an org id or an object id is tried with B's objects, both under
A's own org path (where A passes the membership and role checks) and directly. Every answer
must be 404 not_found, and B's data must be untouched afterwards."""
import unittest
import uuid
from gh import (Case, call, register, make_org, add_member, make_event, make_tt, publish, items_of, email, world,
                order, buy, multipart, GOOD_CARD)

PNG = b"\x89PNG\r\n\x1a\n" + b"\x00" * 32


class TwoOrgs(Case):
    @classmethod
    def setUpClass(cls):
        cls.a = world(quantity=20, price_cents=1000)       # attacker: owner of A
        cls.b = world(quantity=20, price_cents=1000)       # victim org B
        cls.atok = cls.a["otok"]
        _, cls.buyer = register("Victim Buyer")
        cls.b_order, cls.b_tickets = buy(cls.buyer, cls.b, 2)
        r = order(cls.buyer, cls.b["event"]["id"], [{"ticket_type_id": cls.b["tt"]["id"], "quantity": 1}])
        cls.b_pending = r.json["order"]
        cls.b_draft = make_event(cls.b["otok"], cls.b["org"]["id"], title="B draft")
        cls.b_draft_tt = make_tt(cls.b["otok"], cls.b["org"]["id"], cls.b_draft["id"])
        r = call("POST", "/api/orgs/%s/webhooks" % cls.b["org"]["id"], cls.b["otok"], {"url": "https://example.com/h", "events": ["order.paid"]})
        cls.b_hook = r.json["webhook"] if r.status == 201 else {"id": "missing"}
        # A's own second event, to mix A's event with B's children
        cls.a_order, cls.a_tickets = buy(register()[1], cls.a, 1)

    def snapshot(self):
        b = self.b
        ev = call("GET", "/api/orgs/%s/events/%s" % (b["org"]["id"], b["event"]["id"]), b["otok"]).json
        o = call("GET", "/api/orders/%s" % self.b_order["id"], self.buyer).json
        p = call("GET", "/api/orders/%s" % self.b_pending["id"], self.buyer).json
        members = call("GET", "/api/orgs/%s/members" % b["org"]["id"], b["otok"]).json
        led = call("GET", "/api/orgs/%s/ledger" % b["org"]["id"], b["otok"]).json
        return (ev, o, p, members, led)

    def attack(self, attempts):
        before = self.snapshot()
        for method, path, body, headers, raw in attempts:
            r = call(method, path, self.atok, body=body, headers=headers, raw=raw)
            self.assertEqual(r.status, 404, "%s %s -> %r" % (method, path, r))
            self.assertEqual(r.json["error"]["code"], "not_found", "%s %s -> %r" % (method, path, r))
        self.assertEqual(self.snapshot(), before, "victim org changed")

    def test_b_org_routes_directly(self):
        B, E, T = self.b["org"]["id"], self.b["event"]["id"], self.b["tt"]["id"]
        me = self.a["owner"]["id"]
        mp, mh = multipart("file", "a.csv", b"email,name,ticket_type\nx@example.com,X,General\n", "text/csv")
        ip, ih = multipart("file", "c.png", PNG, "image/png")
        key = {"Idempotency-Key": str(uuid.uuid4())}
        self.attack([
            ("GET", "/api/orgs/%s" % B, None, None, None),
            ("GET", "/api/orgs/%s/members" % B, None, None, None),
            ("POST", "/api/orgs/%s/members" % B, {"email": self.a["owner"]["email"], "role": "owner"}, None, None),
            ("PATCH", "/api/orgs/%s/members/%s" % (B, self.b["owner"]["id"]), {"role": "staff"}, None, None),
            ("PATCH", "/api/orgs/%s/members/%s" % (B, me), {"role": "owner"}, None, None),
            ("DELETE", "/api/orgs/%s/members/%s" % (B, self.b["owner"]["id"]), None, None, None),
            ("GET", "/api/orgs/%s/events" % B, None, None, None),
            ("POST", "/api/orgs/%s/events" % B, {"title": "x", "description": "d", "timezone": "UTC",
                                                 "starts_at_local": "2027-06-01T19:00", "ends_at_local": "2027-06-01T22:00"}, None, None),
            ("GET", "/api/orgs/%s/events/%s" % (B, E), None, None, None),
            ("PATCH", "/api/orgs/%s/events/%s" % (B, E), {"title": "pwned"}, None, None),
            ("POST", "/api/orgs/%s/events/%s/publish" % (B, self.b_draft["id"]), None, None, None),
            ("POST", "/api/orgs/%s/events/%s/cancel" % (B, E), None, None, None),
            ("POST", "/api/orgs/%s/events/%s/ticket-types" % (B, E), {"name": "x", "price_cents": 0, "quantity": 5}, None, None),
            ("PATCH", "/api/orgs/%s/events/%s/ticket-types/%s" % (B, E, T), {"price_cents": 0}, None, None),
            ("GET", "/api/orgs/%s/orders" % B, None, None, None),
            ("POST", "/api/orgs/%s/orders/%s/refunds" % (B, self.b_order["id"]), {"ticket_ids": [self.b_tickets[0]["id"]]}, key, None),
            ("GET", "/api/orgs/%s/ledger" % B, None, None, None),
            ("POST", "/api/orgs/%s/events/%s/check-in" % (B, E), {"code": self.b_tickets[0]["code"]}, None, None),
            ("GET", "/api/orgs/%s/events/%s/attendees" % (B, E), None, None, None),
            ("GET", "/api/orgs/%s/events/%s/attendees.csv" % (B, E), None, None, None),
            ("POST", "/api/orgs/%s/events/%s/attendees/import" % (B, E), None, mh, mp),
            ("PUT", "/api/orgs/%s/events/%s/cover" % (B, E), None, ih, ip),
            ("GET", "/api/orgs/%s/webhooks" % B, None, None, None),
            ("POST", "/api/orgs/%s/webhooks" % B, {"url": "https://example.com/x", "events": ["order.paid"]}, None, None),
            ("DELETE", "/api/orgs/%s/webhooks/%s" % (B, self.b_hook["id"]), None, None, None),
            ("GET", "/api/orgs/%s/webhooks/%s/deliveries" % (B, self.b_hook["id"]), None, None, None),
        ])

    def test_b_objects_under_a_org_path(self):
        # A passes membership and the owner role on its own org; only the object scoping can stop this
        A, AE, AT = self.a["org"]["id"], self.a["event"]["id"], self.a["tt"]["id"]
        E, T = self.b["event"]["id"], self.b["tt"]["id"]
        mp, mh = multipart("file", "a.csv", b"email,name,ticket_type\nx@example.com,X,General\n", "text/csv")
        ip, ih = multipart("file", "c.png", PNG, "image/png")
        key = {"Idempotency-Key": str(uuid.uuid4())}
        self.attack([
            ("GET", "/api/orgs/%s/events/%s" % (A, E), None, None, None),
            ("PATCH", "/api/orgs/%s/events/%s" % (A, E), {"title": "pwned"}, None, None),
            ("POST", "/api/orgs/%s/events/%s/publish" % (A, self.b_draft["id"]), None, None, None),
            ("POST", "/api/orgs/%s/events/%s/cancel" % (A, E), None, None, None),
            ("POST", "/api/orgs/%s/events/%s/ticket-types" % (A, E), {"name": "x", "price_cents": 0, "quantity": 5}, None, None),
            ("PATCH", "/api/orgs/%s/events/%s/ticket-types/%s" % (A, E, T), {"price_cents": 0}, None, None),
            ("PATCH", "/api/orgs/%s/events/%s/ticket-types/%s" % (A, AE, T), {"price_cents": 0}, None, None),   # my event, their ticket type
            ("POST", "/api/orgs/%s/orders/%s/refunds" % (A, self.b_order["id"]), {"ticket_ids": [self.b_tickets[0]["id"]]}, key, None),
            ("POST", "/api/orgs/%s/events/%s/check-in" % (A, E), {"code": self.b_tickets[0]["code"]}, None, None),
            ("POST", "/api/orgs/%s/events/%s/check-in" % (A, AE), {"code": self.b_tickets[0]["code"]}, None, None),  # my event, their code
            ("GET", "/api/orgs/%s/events/%s/attendees" % (A, E), None, None, None),
            ("GET", "/api/orgs/%s/events/%s/attendees.csv" % (A, E), None, None, None),
            ("POST", "/api/orgs/%s/events/%s/attendees/import" % (A, E), None, mh, mp),
            ("PUT", "/api/orgs/%s/events/%s/cover" % (A, E), None, ih, ip),
            ("DELETE", "/api/orgs/%s/webhooks/%s" % (A, self.b_hook["id"]), None, None, None),
            ("GET", "/api/orgs/%s/webhooks/%s/deliveries" % (A, self.b_hook["id"]), None, None, None),
            ("PATCH", "/api/orgs/%s/members/%s" % (A, self.b["owner"]["id"]), {"role": "staff"}, None, None),
            ("DELETE", "/api/orgs/%s/members/%s" % (A, self.b["owner"]["id"]), None, None, None),
        ])

    def test_refund_my_order_with_their_tickets(self):
        before = self.snapshot()
        r = call("POST", "/api/orgs/%s/orders/%s/refunds" % (self.a["org"]["id"], self.a_order["id"]), self.atok,
                 {"ticket_ids": [self.b_tickets[0]["id"]]}, {"Idempotency-Key": str(uuid.uuid4())})
        self.err(r, 400, "validation_error")
        r = call("POST", "/api/orgs/%s/orders/%s/refunds" % (self.a["org"]["id"], self.a_order["id"]), self.atok,
                 {"ticket_ids": [self.a_tickets[0]["id"], self.b_tickets[1]["id"]]}, {"Idempotency-Key": str(uuid.uuid4())})
        self.err(r, 400, "validation_error")
        self.assertEqual(self.snapshot(), before)
        mine = call("GET", "/api/orders/%s" % self.a_order["id"], self.atok).json
        self.assertEqual(mine["order"]["status"], "paid")

    def test_direct_object_routes(self):
        before = self.snapshot()
        for method, path, body in (
            ("GET", "/api/orders/%s" % self.b_order["id"], None),
            ("GET", "/api/orders/%s" % self.b_pending["id"], None),
            ("POST", "/api/orders/%s/pay" % self.b_pending["id"], {"card_number": GOOD_CARD}),
            ("POST", "/api/orders/%s/cancel" % self.b_pending["id"], None),
            ("GET", "/api/events/%s" % self.b_draft["id"], None),
            ("GET", "/api/events/%s/cover" % self.b_draft["id"], None),
            ("POST", "/api/events/%s/orders" % self.b_draft["id"], {"items": [{"ticket_type_id": self.b_draft_tt["id"], "quantity": 1}]}),
            ("POST", "/api/events/%s/ticket-types/%s/waitlist" % (self.b_draft["id"], self.b_draft_tt["id"]), None),
            ("POST", "/api/events/%s/ticket-types/%s/waitlist" % (self.a["event"]["id"], self.b["tt"]["id"]), None),  # my event, their type
            ("GET", "/api/events/%s/ticket-types/%s/waitlist/me" % (self.a["event"]["id"], self.b["tt"]["id"]), None),
        ):
            r = call(method, path, self.atok, body=body, headers={"Idempotency-Key": str(uuid.uuid4())} if path.endswith("/orders") else None)
            self.assertEqual(r.status, 404, "%s %s -> %r" % (method, path, r))
        self.assertEqual(self.snapshot(), before)

    def test_lists_never_mix_tenants(self):
        a_orders = [o["id"] for o in items_of(call("GET", "/api/orgs/%s/orders" % self.a["org"]["id"], self.atok))]
        self.assertNotIn(self.b_order["id"], a_orders)
        self.assertIn(self.a_order["id"], a_orders)
        a_events = [e["id"] for e in items_of(call("GET", "/api/orgs/%s/events" % self.a["org"]["id"], self.atok))]
        self.assertEqual(a_events, [self.a["event"]["id"]])
        led = call("GET", "/api/orgs/%s/ledger" % self.a["org"]["id"], self.atok).json
        self.assertEqual(led["summary"]["gross_cents"], 1000)
        people = items_of(call("GET", "/api/orgs/%s/events/%s/attendees" % (self.a["org"]["id"], self.a["event"]["id"]), self.atok))
        self.assertEqual(len(people), 1)
        self.assertEqual(items_of(call("GET", "/api/me/orders", self.atok)), [])
        pub = [e["id"] for e in items_of(call("GET", "/api/events?org=" + self.a["org"]["slug"]))]
        self.assertEqual(pub, [self.a["event"]["id"]])

    def test_cursor_from_another_list_or_tenant_is_refused(self):
        b = self.b
        for _ in range(2):
            make_event(b["otok"], b["org"]["id"])
        cur = call("GET", "/api/orgs/%s/events?limit=1" % b["org"]["id"], b["otok"]).json["next_cursor"]
        self.assertIsInstance(cur, str)
        r = call("GET", "/api/orgs/%s/events?limit=1&cursor=%s" % (self.a["org"]["id"], cur), self.atok)
        if r.status == 200:
            for e in r.json["items"]:
                self.assertNotEqual(e.get("org_id"), b["org"]["id"])
        else:
            self.err(r, 400, "validation_error")
        self.err(call("GET", "/api/orgs?cursor=" + cur, self.atok), 400, "validation_error")

    def test_staff_cannot_do_owner_things_but_gets_403_not_404(self):
        smail = email()
        _, stok = register(mail=smail)
        add_member(self.atok, self.a["org"]["id"], smail, "staff")
        A, AE = self.a["org"]["id"], self.a["event"]["id"]
        key = {"Idempotency-Key": str(uuid.uuid4())}
        for method, path, body, headers in (
            ("POST", "/api/orgs/%s/events/%s/cancel" % (A, AE), None, None),
            ("POST", "/api/orgs/%s/orders/%s/refunds" % (A, self.a_order["id"]), {"ticket_ids": [self.a_tickets[0]["id"]]}, key),
            ("GET", "/api/orgs/%s/ledger" % A, None, None),
            ("POST", "/api/orgs/%s/webhooks" % A, {"url": "https://example.com/x", "events": ["order.paid"]}, None),
            ("GET", "/api/orgs/%s/webhooks" % A, None, None),
            ("POST", "/api/orgs/%s/members" % A, {"email": email(), "role": "staff"}, None),
        ):
            self.err(call(method, path, stok, body=body, headers=headers), 403, "forbidden")
        # 404 beats 403: a staff member naming another org's object under an owner-only route
        self.err(call("POST", "/api/orgs/%s/events/%s/cancel" % (A, self.b["event"]["id"]), stok), 404, "not_found")
        self.err(call("POST", "/api/orgs/%s/orders/%s/refunds" % (A, self.b_order["id"]), stok,
                      {"ticket_ids": [self.b_tickets[0]["id"]]}, key), 404, "not_found")
        self.err(call("DELETE", "/api/orgs/%s/webhooks/%s" % (A, self.b_hook["id"]), stok), 404, "not_found")
        self.assertEqual(call("GET", "/api/orders/%s" % self.a_order["id"], self.atok).json["order"]["status"], "paid")


if __name__ == "__main__":
    unittest.main()

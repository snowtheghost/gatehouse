"""Addendum B, section 4: ticket transfers. Written by Wren by hand from docs/ADDENDUM-B.md alone.

The webhook delivery test needs a receiver the app can reach, like test_08 (RECEIVER_HOST, RECEIVER_PORT + 2).
"""
import csv
import http.server
import io
import json
import os
import threading
import time
import unittest
import uuid
from gh import Case, call, register, make_org, make_event, make_tt, publish, items_of, email, multipart, GOOD_CARD
from test_15_fees_tax import shop, buy, refund

RECEIVER_HOST = os.environ.get("RECEIVER_HOST", "host.docker.internal")
RECEIVER_PORT = int(os.environ.get("RECEIVER_PORT", "18999")) + 2
RECEIVED = []
_server = None


class Handler(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        body = self.rfile.read(int(self.headers.get("Content-Length", "0")))
        RECEIVED.append((self.path, body))
        self.send_response(200)
        self.end_headers()

    def log_message(self, *a):
        pass


def setUpModule():
    global _server
    if RECEIVER_HOST == "none":
        return
    _server = http.server.ThreadingHTTPServer(("0.0.0.0", RECEIVER_PORT), Handler)
    threading.Thread(target=_server.serve_forever, daemon=True).start()


def tearDownModule():
    if _server:
        _server.shutdown()
        _server.server_close()


def person(name="Person"):
    mail = email()
    user, tok = register(name, mail=mail)
    return mail, tok


def tk(ticket_id, tail=""):
    return "/api/tickets/%s%s" % (ticket_id, tail)


def transfer(tok, ticket_id, to):
    return call("POST", tk(ticket_id, "/transfer"), tok, {"to_email": to})


def checkin(w, code):
    return call("POST", "/api/orgs/%s/events/%s/check-in" % (w["org"]["id"], w["event"]["id"]), w["otok"], {"code": code})


def sold(quantity=1, **kw):
    """A shop, a buyer A with a known email, and one paid order of `quantity` tickets."""
    w = shop(**kw)
    a_mail, a = person("Buyer")
    o, tickets = buy(a, w, quantity)
    return w, a_mail, a, o, tickets


class Holder(Case):
    def test_get_is_for_the_current_holder_only(self):
        w, a_mail, a, o, tickets = sold()
        t = tickets[0]
        j = self.ok(call("GET", tk(t["id"]), a))
        self.assertEqual(set(j), {"ticket"})
        got = j["ticket"]
        self.assertEqual((got["id"], got["code"], got["status"], got["transfer_count"]), (t["id"], t["code"], "valid", 0))
        self.assertEqual(got["holder_email"].lower(), a_mail.lower())
        self.assertIsNone(got["seat"])
        _, stranger = register()
        self.err(call("GET", tk(t["id"])), 401, "unauthenticated")
        self.err(call("GET", tk(t["id"]), stranger), 404, "not_found")
        self.err(call("GET", tk(t["id"]), w["otok"]), 404, "not_found")       # the org's owner is not the holder (D31)
        self.err(call("GET", tk("tkt_nope"), a), 404, "not_found")
        self.err(transfer(None, t["id"], email()), 401, "unauthenticated")
        self.err(transfer(stranger, t["id"], email()), 404, "not_found")
        self.err(transfer(w["otok"], t["id"], email()), 404, "not_found")
        self.err(transfer(a, "tkt_nope", email()), 404, "not_found")
        self.assertEqual(self.ok(call("GET", tk(t["id"]), a))["ticket"]["transfer_count"], 0)

    def test_a_transfer_moves_the_ticket(self):
        w, a_mail, a, o, tickets = sold(price=1000, fee=100, bps=1000)
        t = tickets[0]
        b_mail, b = person("Recipient")
        r = transfer(a, t["id"], b_mail)
        j = self.ok(r)
        self.assertEqual(set(j), {"ticket"})
        moved = j["ticket"]
        self.assertEqual((moved["id"], moved["holder_email"], moved["transfer_count"], moved["status"]), (t["id"], b_mail, 1, "valid"))
        self.assertNotIn("code", moved)                                    # the caller just gave it away (D34)
        self.assertNotIn(t["code"], r.raw.decode())
        # the previous holder is nobody to this ticket now
        self.err(call("GET", tk(t["id"]), a), 404, "not_found")
        self.err(transfer(a, t["id"], email()), 404, "not_found")
        self.assertEqual(items_of(call("GET", "/api/me/tickets", a)), [])
        # the new holder has it, with a new code, and everything else as it was
        mine = self.ok(call("GET", tk(t["id"]), b))["ticket"]
        self.assertNotEqual(mine["code"], t["code"])
        self.assertIsInstance(mine["code"], str)
        self.assertNotIn(mine["code"], r.raw.decode())
        for k in ("price_paid_cents", "fee_cents", "tax_cents", "refunded_cents", "seat"):
            self.assertEqual(mine[k], t[k], k)
        self.assertEqual((mine["price_paid_cents"], mine["fee_cents"], mine["tax_cents"]), (1000, 100, 110))
        self.assertEqual([x["id"] for x in items_of(call("GET", "/api/me/tickets", b))], [t["id"]])
        # the old code stops working at once; the new one lets them in
        self.err(checkin(w, t["code"]), 404, "not_found")
        self.assertEqual(self.ok(checkin(w, mine["code"]))["ticket"]["id"], t["id"])

    def test_the_buyer_keeps_the_ticket_on_their_order_without_its_code(self):
        w, a_mail, a, o, tickets = sold(quantity=2)
        kept, given = tickets
        b_mail, b = person()
        self.ok(transfer(a, given["id"], b_mail))
        new_code = self.ok(call("GET", tk(given["id"]), b))["ticket"]["code"]
        r = call("GET", "/api/orders/" + o["id"], a)
        seen = {t["id"]: t for t in self.ok(r)["tickets"]}
        self.assertEqual(len(seen), 2)                                    # every ticket of their order
        self.assertEqual(seen[kept["id"]]["code"], kept["code"])           # the one they still hold keeps its code
        self.assertNotIn("code", seen[given["id"]])
        self.assertEqual(seen[given["id"]]["holder_email"], b_mail)        # its holder is shown
        self.assertNotIn(new_code, r.raw.decode())
        self.assertNotIn(new_code, call("GET", "/api/me/orders", a).raw.decode())
        self.assertNotIn(given["code"], call("GET", "/api/me/orders", a).raw.decode())
        # the org's owners and staff may see the new code
        org_view = {t["id"]: t for t in self.ok(call("GET", "/api/orders/" + o["id"], w["otok"]))["tickets"]}
        self.assertEqual(org_view[given["id"]]["code"], new_code)
        # the new holder is not the buyer: the order itself is not theirs
        self.err(call("GET", "/api/orders/" + o["id"], b), 404, "not_found")
        # given back, the buyer holds it again and sees its (newest) code
        self.ok(transfer(b, given["id"], a_mail))
        back = {t["id"]: t for t in self.ok(call("GET", "/api/orders/" + o["id"], a))["tickets"]}
        self.assertIsInstance(back[given["id"]]["code"], str)
        self.assertNotIn(back[given["id"]]["code"], (given["code"], new_code))
        self.assertEqual(self.ok(call("GET", tk(given["id"]), a))["ticket"]["transfer_count"], 2)

    def test_the_recipient_needs_no_account_and_case_does_not_matter(self):
        w, a_mail, a, o, tickets = sold()
        t = tickets[0]
        later = "Later." + uuid.uuid4().hex[:10] + "@Example.com"
        j = self.ok(transfer(a, t["id"], later))
        self.assertEqual(j["ticket"]["holder_email"], later)              # stored as sent (D32)
        _, tok = register("Late Comer", mail=later.lower())                # they register afterwards, in lower case
        self.assertEqual([x["id"] for x in items_of(call("GET", "/api/me/tickets", tok))], [t["id"]])
        self.assertEqual(self.ok(call("GET", tk(t["id"]), tok))["ticket"]["transfer_count"], 1)
        self.ok(transfer(tok, t["id"], email()))

    def test_to_email_must_be_an_email_and_someone_else(self):
        w, a_mail, a, o, tickets = sold()
        t = tickets[0]
        for body in ({}, {"to_email": ""}, {"to_email": "nope"}, {"to_email": 5}, {"to_email": None}, {"to_email": "a@b"},
                     {"to_email": a_mail}, {"to_email": a_mail.upper()}):
            self.err(call("POST", tk(t["id"], "/transfer"), a, body), 400, "validation_error")
        got = self.ok(call("GET", tk(t["id"]), a))["ticket"]
        self.assertEqual((got["code"], got["transfer_count"]), (t["code"], 0))

    def test_at_most_three_transfers(self):
        w, a_mail, a, o, tickets = sold()
        t = tickets[0]
        people = [person() for _ in range(4)]
        tok, codes = a, {t["code"]}
        for n, (mail, next_tok) in enumerate(people[:3], start=1):
            self.assertEqual(self.ok(transfer(tok, t["id"], mail))["ticket"]["transfer_count"], n)
            tok = next_tok
            codes.add(self.ok(call("GET", tk(t["id"]), tok))["ticket"]["code"])
        self.assertEqual(len(codes), 4)                                   # a new code every time
        self.err(transfer(tok, t["id"], people[3][0]), 409, "transfer_limit_reached")   # the fourth attempt
        self.err(transfer(tok, t["id"], "nope"), 400, "validation_error")               # 400 before 409
        got = self.ok(call("GET", tk(t["id"]), tok))["ticket"]
        self.assertEqual((got["transfer_count"], got["status"]), (3, "valid"))
        self.assertEqual(self.ok(checkin(w, got["code"]))["ticket"]["id"], t["id"])     # it still lets its holder in

    def test_only_a_valid_ticket_of_a_live_event(self):
        # void by refund
        w, a_mail, a, o, tickets = sold(quantity=3)
        void, used, live = tickets
        self.ok(refund(w, o["id"], [void["id"]]), 201)
        self.err(transfer(a, void["id"], email()), 409, "ticket_void")
        self.err(transfer(a, void["id"], "nope"), 400, "validation_error")   # 400 before 409
        self.assertEqual(self.ok(call("GET", tk(void["id"]), a))["ticket"]["status"], "void")
        # checked in
        self.ok(checkin(w, used["code"]))
        self.err(transfer(a, used["id"], email()), 409, "ticket_checked_in")
        self.assertEqual(self.ok(call("GET", tk(used["id"]), a))["ticket"]["status"], "checked_in")
        # the event has started: move its start into the past
        r = call("PATCH", "/api/orgs/%s/events/%s" % (w["org"]["id"], w["event"]["id"]), w["otok"],
                 {"starts_at_local": "2026-01-01T10:00", "ends_at_local": "2027-12-01T10:00"})
        self.assertEqual(r.status, 200, r)
        self.err(transfer(a, live["id"], email()), 409, "transfer_closed")
        self.err(transfer(a, used["id"], email()), 409, "ticket_checked_in")   # the addendum's order: state of the ticket first (D31)
        # the event is cancelled: its tickets are void
        w2, _, a2, o2, t2 = sold()
        self.ok(call("POST", "/api/orgs/%s/events/%s/cancel" % (w2["org"]["id"], w2["event"]["id"]), w2["otok"]))
        self.err(transfer(a2, t2[0]["id"], email()), 409, "ticket_void")

    def test_a_refund_of_a_transferred_ticket(self):
        w, a_mail, a, o, tickets = sold(price=1000, fee=100)
        t = tickets[0]
        b_mail, b = person()
        self.ok(transfer(a, t["id"], b_mail))
        j = self.ok(refund(w, o["id"], [t["id"]]), 201)                   # refunds still go to the order's buyer
        self.assertEqual((j["refund"]["amount_cents"], j["order"]["status"]), (1000, "refunded"))
        got = self.ok(call("GET", tk(t["id"]), b))["ticket"]               # void for its new holder
        self.assertEqual((got["status"], got["refunded_cents"], got["holder_email"]), ("void", 1000, b_mail))
        self.err(transfer(b, t["id"], email()), 409, "ticket_void")
        self.err(checkin(w, got["code"]), 409, "ticket_void")
        self.assertEqual(self.ok(call("GET", "/api/orders/" + o["id"], a))["order"]["status"], "refunded")

    def test_attendees_and_export_show_the_current_holder(self):
        w, a_mail, a, o, tickets = sold()
        t = tickets[0]
        b_mail, b = person("New Holder")
        self.ok(transfer(a, t["id"], b_mail))
        base = "/api/orgs/%s/events/%s" % (w["org"]["id"], w["event"]["id"])
        att = items_of(call("GET", base + "/attendees", w["otok"]))
        self.assertEqual([(x["id"], x["holder_email"], x["holder_name"]) for x in att], [(t["id"], b_mail, "New Holder")])   # D36
        self.assertEqual(len(items_of(call("GET", base + "/attendees?q=" + b_mail.split("@")[0], w["otok"]))), 1)
        self.assertEqual(items_of(call("GET", base + "/attendees?q=" + a_mail.split("@")[0], w["otok"])), [])
        rows = list(csv.reader(io.StringIO(call("GET", base + "/attendees.csv", w["otok"]).raw.decode("utf-8"))))
        self.assertEqual(len(rows), 2)
        self.assertEqual(rows[1][rows[0].index("email")], b_mail)
        self.assertEqual(rows[1][rows[0].index("name")], "New Holder")

    def test_an_imported_ticket_belongs_to_its_holder_too(self):
        w = shop()
        mail, tok = person("Guest")
        raw, h = multipart("file", "a.csv", ("email,name,ticket_type\n%s,Guest,General\n" % mail).encode(), "text/csv")
        r = call("POST", "/api/orgs/%s/events/%s/attendees/import" % (w["org"]["id"], w["event"]["id"]), w["otok"], raw=raw, headers=h)
        self.assertEqual((r.status, r.json["imported"]), (200, 1), r)
        mine = items_of(call("GET", "/api/me/tickets", tok))
        self.assertEqual(len(mine), 1)
        self.assertEqual(self.ok(call("GET", tk(mine[0]["id"]), tok))["ticket"]["id"], mine[0]["id"])
        b_mail, b = person()
        self.assertEqual(self.ok(transfer(tok, mine[0]["id"], b_mail))["ticket"]["holder_email"], b_mail)
        self.assertEqual(len(items_of(call("GET", "/api/me/tickets", b))), 1)

    def test_webhook_type_is_accepted(self):
        w = shop()
        r = call("POST", "/api/orgs/%s/webhooks" % w["org"]["id"], w["otok"], {"url": "https://93.184.216.34/hook", "events": ["ticket.transferred"]})
        self.assertEqual(r.status, 201, r)
        self.assertEqual(r.json["webhook"]["events"], ["ticket.transferred"])


class Races(Case):
    def both(self, f, g):
        out = [None, None]
        start = threading.Event()

        def run(i, fn):
            start.wait()
            out[i] = fn()

        ts = [threading.Thread(target=run, args=(0, f)), threading.Thread(target=run, args=(1, g))]
        [t.start() for t in ts]
        start.set()
        [t.join() for t in ts]
        return out

    def test_transfer_against_check_in(self):
        seen = set()
        for _ in range(10):
            w, a_mail, a, o, tickets = sold()
            t = tickets[0]
            b_mail, b = person()
            tr, ci = self.both(lambda: transfer(a, t["id"], b_mail), lambda: checkin(w, t["code"]))
            if ci.status == 200:      # checked in first: the transfer fails as if it had already happened
                self.err(tr, 409, "ticket_checked_in")
                got = self.ok(call("GET", tk(t["id"]), a))["ticket"]
                self.assertEqual((got["status"], got["transfer_count"], got["code"]), ("checked_in", 0, t["code"]))
            else:                     # transferred first: the old code is unknown
                self.err(ci, 404, "not_found")
                self.assertEqual(tr.status, 200, tr)
                got = self.ok(call("GET", tk(t["id"]), b))["ticket"]
                self.assertEqual((got["status"], got["transfer_count"]), ("valid", 1))
            seen.add(ci.status)
        self.assertTrue(seen <= {200, 404})

    def test_transfer_against_refund(self):
        for _ in range(10):
            w, a_mail, a, o, tickets = sold()
            t = tickets[0]
            b_mail, b = person()
            tr, rf = self.both(lambda: transfer(a, t["id"], b_mail), lambda: refund(w, o["id"], [t["id"]]))
            self.assertEqual(rf.status, 201, rf)   # the refund works either way
            if tr.status == 200:      # transferred, then refunded: void for its new holder
                got = self.ok(call("GET", tk(t["id"]), b))["ticket"]
                self.assertEqual((got["status"], got["transfer_count"]), ("void", 1))
                self.err(call("GET", tk(t["id"]), a), 404, "not_found")
            else:                     # void first
                self.err(tr, 409, "ticket_void")
                got = self.ok(call("GET", tk(t["id"]), a))["ticket"]
                self.assertEqual((got["status"], got["transfer_count"]), ("void", 0))
            led = call("GET", "/api/orgs/%s/ledger" % w["org"]["id"], w["otok"]).json["summary"]
            self.assertEqual((led["gross_cents"], led["refunded_cents"]), (1000, 1000))

    def test_two_transfers_of_one_ticket(self):
        for _ in range(10):
            w, a_mail, a, o, tickets = sold()
            t = tickets[0]
            b_mail, b = person()
            c_mail, c = person()
            r1, r2 = self.both(lambda: transfer(a, t["id"], b_mail), lambda: transfer(a, t["id"], c_mail))
            self.assertEqual(sorted([r1.status, r2.status]), [200, 404], (r1, r2))   # the loser is no longer the holder
            winner_tok = b if r1.status == 200 else c
            loser_tok = c if r1.status == 200 else b
            got = self.ok(call("GET", tk(t["id"]), winner_tok))["ticket"]
            self.assertEqual(got["transfer_count"], 1)
            self.err(call("GET", tk(t["id"]), loser_tok), 404, "not_found")
            self.err(checkin(w, t["code"]), 404, "not_found")


@unittest.skipIf(RECEIVER_HOST == "none", "no receiver the app can reach")
class TransferWebhook(Case):
    def test_ticket_transferred_is_delivered_without_any_code(self):
        w, a_mail, a, o, tickets = sold()
        t = tickets[0]
        path = "/moved-" + w["org"]["id"][-6:]
        r = call("POST", "/api/orgs/%s/webhooks" % w["org"]["id"], w["otok"],
                 {"url": "http://%s:%d%s" % (RECEIVER_HOST, RECEIVER_PORT, path), "events": ["ticket.transferred"]})
        self.assertEqual(r.status, 201, r)
        b_mail, b = person()
        self.ok(transfer(a, t["id"], b_mail))
        new_code = self.ok(call("GET", tk(t["id"]), b))["ticket"]["code"]
        deadline = time.time() + 15
        got = []
        while time.time() < deadline and not got:
            got = [body for p, body in RECEIVED if p == path]
            time.sleep(0.2)
        self.assertEqual(len(got), 1, "expected exactly one delivery")
        payload = json.loads(got[0])
        self.assertEqual(payload["type"], "ticket.transferred")
        data = payload["data"]
        self.assertEqual((data["from_email"].lower(), data["to_email"]), (a_mail.lower(), b_mail))
        self.assertEqual((data["ticket"]["id"], data["ticket"]["holder_email"], data["ticket"]["transfer_count"]), (t["id"], b_mail, 1))
        self.assertNotIn("code", data["ticket"])
        self.assertNotIn(new_code, got[0].decode())
        self.assertNotIn(t["code"], got[0].decode())


if __name__ == "__main__":
    unittest.main()

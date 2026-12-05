"""Addendum A: what a lead's webhook receives. From docs/ADDENDUM-A.md alone.

"A lead's webhook belongs to that lead: it only receives events for events the lead leads when
the event fires ... Webhooks created by an org owner receive everything, as before."
"A lead whose team membership is removed keeps their webhooks, which receive nothing until they
lead events again."

Needs a receiver the app can reach, like test_08 (RECEIVER_HOST, RECEIVER_PORT + 1).
"""
import http.server
import json
import os
import threading
import time
import unittest
from gh import Case, call, register, make_org, make_event, make_tt, publish, order, GOOD_CARD
from test_12_teams import make_team, join, staff, teams_path

RECEIVER_HOST = os.environ.get("RECEIVER_HOST", "host.docker.internal")
RECEIVER_PORT = int(os.environ.get("RECEIVER_PORT", "18999")) + 1
RECEIVED = []   # (path, payload)
_server = None


class Handler(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        body = self.rfile.read(int(self.headers.get("Content-Length", "0")))
        RECEIVED.append((self.path, json.loads(body)))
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


def got(path):
    return [p for q, p in RECEIVED if q == path]


def settle(seconds=3.0):
    """Delivery is asynchronous: give every delivery that is going to happen time to arrive."""
    time.sleep(seconds)


@unittest.skipIf(RECEIVER_HOST == "none", "no receiver the app can reach")
class LeadWebhooks(Case):
    def hook(self, tok, org, path, events=("order.paid", "order.refunded", "ticket.checked_in", "event.cancelled")):
        url = "http://%s:%d%s" % (RECEIVER_HOST, RECEIVER_PORT, path)
        r = call("POST", "/api/orgs/%s/webhooks" % org["id"], tok, {"url": url, "events": list(events)})
        self.assertEqual(r.status, 201, r)
        return r.json["webhook"]["id"]

    def sale(self, otok, org, btok, team_id):
        kw = {"team_id": team_id} if team_id else {}
        ev = make_event(otok, org["id"], **kw)
        tt = make_tt(otok, org["id"], ev["id"], price_cents=500, quantity=20)
        publish(otok, org["id"], ev["id"])
        return ev, tt

    def buy(self, btok, ev, tt):
        r = order(btok, ev["id"], [{"ticket_type_id": tt["id"], "quantity": 1}])
        self.assertEqual(r.status, 201, r)
        p = call("POST", "/api/orders/%s/pay" % r.json["order"]["id"], btok, {"card_number": GOOD_CARD})
        self.assertEqual(p.status, 200, p)
        return p.json["order"], p.json["tickets"]

    def test_a_leads_webhook_gets_only_the_events_they_lead(self):
        _, otok = register()
        org = make_org(otok)
        toronto = make_team(otok, org, "Toronto")
        music = make_team(otok, org, "Music", toronto["id"])
        sports = make_team(otok, org, "Sports", toronto["id"])
        lead_mus, lead_mus_tok = staff(otok, org)
        lead_tor, lead_tor_tok = staff(otok, org)
        self.ok(join(otok, org, music["id"], lead_mus["id"], "lead"), 201)
        self.ok(join(otok, org, toronto["id"], lead_tor["id"], "lead"), 201)
        tag = org["id"][-6:]
        self.hook(otok, org, "/owner-" + tag)
        self.hook(lead_mus_tok, org, "/music-" + tag)
        self.hook(lead_tor_tok, org, "/toronto-" + tag)
        _, btok = register()
        evs = {k: self.sale(otok, org, btok, team) for k, team in (("none", None), ("tor", toronto["id"]), ("mus", music["id"]), ("spo", sports["id"]))}
        orders = {k: self.buy(btok, ev, tt) for k, (ev, tt) in evs.items()}
        settle()
        paid = lambda path: sorted(p["data"]["order"]["id"] for p in got(path) if p["type"] == "order.paid")
        ids = lambda keys: sorted(orders[k][0]["id"] for k in keys.split())
        self.assertEqual(paid("/owner-" + tag), ids("none tor mus spo"))      # the owner's receives everything
        self.assertEqual(paid("/music-" + tag), ids("mus"))                    # only what this lead leads
        self.assertEqual(paid("/toronto-" + tag), ids("tor mus spo"))          # the subtree; never the no-team event
        # other event types follow the same rule: a check-in and a refund on the Sports event
        self.assertEqual(call("POST", "/api/orgs/%s/events/%s/check-in" % (org["id"], evs["spo"][0]["id"]), otok, {"code": orders["spo"][1][0]["code"]}).status, 200)
        o2, t2 = self.buy(btok, *evs["spo"])
        r = call("POST", "/api/orgs/%s/orders/%s/refunds" % (org["id"], o2["id"]), lead_tor_tok, {"ticket_ids": [t2[0]["id"]]}, {"Idempotency-Key": "k-" + tag})
        self.assertEqual(r.status, 201, r)
        self.assertEqual(call("POST", "/api/orgs/%s/events/%s/cancel" % (org["id"], evs["mus"][0]["id"]), otok).status, 200)
        settle()
        types = lambda path: sorted(p["type"] for p in got(path) if p["type"] != "order.paid")
        self.assertEqual(types("/owner-" + tag), ["event.cancelled", "order.refunded", "order.refunded", "ticket.checked_in"])
        self.assertEqual(types("/toronto-" + tag), ["event.cancelled", "order.refunded", "order.refunded", "ticket.checked_in"])
        self.assertEqual(types("/music-" + tag), ["event.cancelled", "order.refunded"])   # only the Music event's cancel and its refund

    def test_leading_is_decided_when_the_event_fires(self):
        _, otok = register()
        org = make_org(otok)
        music = make_team(otok, org, "Music")
        other = make_team(otok, org, "Other")
        lead, ltok = staff(otok, org)
        self.ok(join(otok, org, music["id"], lead["id"], "lead"), 201)
        tag = org["id"][-6:]
        self.hook(ltok, org, "/lead-" + tag, ["order.paid"])
        _, btok = register()
        ev, tt = self.sale(otok, org, btok, music["id"])
        first, _ = self.buy(btok, ev, tt)
        settle()
        self.assertEqual([p["data"]["order"]["id"] for p in got("/lead-" + tag)], [first["id"]])
        # the lead's membership is removed: the webhook is kept and receives nothing
        self.assertEqual(call("DELETE", teams_path(org, "/%s/members/%s" % (music["id"], lead["id"])), otok).status, 204)
        self.buy(btok, ev, tt)
        settle()
        self.assertEqual(len(got("/lead-" + tag)), 1)
        # a member, not a lead: still nothing
        self.ok(join(otok, org, music["id"], lead["id"], "member"), 201)
        self.buy(btok, ev, tt)
        settle()
        self.assertEqual(len(got("/lead-" + tag)), 1)
        # a lead again: it receives again, and only what fires from now on
        self.assertEqual(call("DELETE", teams_path(org, "/%s/members/%s" % (music["id"], lead["id"])), otok).status, 204)
        self.ok(join(otok, org, music["id"], lead["id"], "lead"), 201)
        again, _ = self.buy(btok, ev, tt)
        settle()
        self.assertEqual([p["data"]["order"]["id"] for p in got("/lead-" + tag)], [first["id"], again["id"]])
        # the event moves out of the lead's subtree: nothing more
        self.assertEqual(call("PATCH", "/api/orgs/%s/events/%s" % (org["id"], ev["id"]), otok, {"team_id": other["id"]}).status, 200)
        self.buy(btok, ev, tt)
        settle()
        self.assertEqual(len(got("/lead-" + tag)), 2)


if __name__ == "__main__":
    unittest.main()

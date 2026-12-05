"""Webhooks: registration rules, SSRF block, signing, delivery, retries, deliveries list.

Delivery tests need a receiver the app can reach: the app must be started with
WEBHOOK_ALLOWED_HOSTS containing RECEIVER_HOST (default host.docker.internal), and this
process listens on RECEIVER_PORT. They are skipped when RECEIVER_HOST is "none".
"""
import hashlib
import hmac
import http.server
import json
import os
import threading
import time
import unittest
from gh import Case, call, register, add_member, items_of, email, world, buy

RECEIVER_HOST = os.environ.get("RECEIVER_HOST", "host.docker.internal")
RECEIVER_PORT = int(os.environ.get("RECEIVER_PORT", "18999"))
RETRY_BASE = float(os.environ.get("WEBHOOK_RETRY_BASE_SECONDS", "2"))

RECEIVED = []          # (path, headers, body bytes)
BEHAVIOUR = {}         # path -> list of status codes to answer with, then 200


class Handler(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        body = self.rfile.read(int(self.headers.get("Content-Length", "0")))
        RECEIVED.append((self.path, dict(self.headers), body))
        plan = BEHAVIOUR.get(self.path, [])
        status = plan.pop(0) if plan else 200
        if status == 302:
            self.send_response(302)
            self.send_header("Location", "http://%s:%d/redirected" % (RECEIVER_HOST, RECEIVER_PORT))
            self.end_headers()
            return
        self.send_response(status)
        self.end_headers()

    def log_message(self, *a):
        pass


_server = None


def setUpModule():
    global _server
    if RECEIVER_HOST == "none":
        return
    _server = http.server.ThreadingHTTPServer(("0.0.0.0", RECEIVER_PORT), Handler)
    threading.Thread(target=_server.serve_forever, daemon=True).start()


def tearDownModule():
    if _server:
        _server.shutdown()


def hooks(w, tail=""):
    return "/api/orgs/%s/webhooks%s" % (w["org"]["id"], tail)


def wait_for(path, n=1, timeout=15):
    deadline = time.time() + timeout
    while time.time() < deadline:
        got = [r for r in RECEIVED if r[0] == path]
        if len(got) >= n:
            return got
        time.sleep(0.2)
    return [r for r in RECEIVED if r[0] == path]


class Registration(Case):
    def test_create_list_delete(self):
        w = world()
        j = self.ok(call("POST", hooks(w), w["otok"], {"url": "https://example.com/hook", "events": ["order.paid"]}), 201)
        self.assertIsInstance(j["secret"], str)
        self.assertGreaterEqual(len(j["secret"]), 16)
        wid = j["webhook"]["id"]
        self.assertNotIn(j["secret"], json.dumps(j["webhook"]))
        listed = call("GET", hooks(w), w["otok"])
        self.assertEqual([h["id"] for h in items_of(listed)], [wid])
        self.assertNotIn(j["secret"], listed.raw.decode())
        self.assertNotIn("secret", listed.raw.decode().lower())
        self.assertEqual(call("DELETE", hooks(w, "/" + wid), w["otok"]).status, 204)
        self.err(call("DELETE", hooks(w, "/" + wid), w["otok"]), 404, "not_found")
        self.assertEqual(items_of(call("GET", hooks(w), w["otok"])), [])

    def test_validation(self):
        w = world()
        for body in ({}, {"url": "https://example.com/h"}, {"url": "https://example.com/h", "events": []},
                     {"url": "https://example.com/h", "events": ["order.nope"]}, {"url": "ftp://example.com/h", "events": ["order.paid"]},
                     {"url": "file:///etc/passwd", "events": ["order.paid"]}, {"url": "not a url", "events": ["order.paid"]},
                     {"url": 5, "events": ["order.paid"]}):
            self.err(call("POST", hooks(w), w["otok"], body), 400, "validation_error")

    def test_private_addresses_are_refused(self):
        w = world()
        for url in ("http://127.0.0.1/h", "http://localhost/h", "http://localhost:8080/api/health", "http://10.0.0.5/h",
                    "http://192.168.1.10/h", "http://172.16.0.1/h", "http://169.254.169.254/latest/meta-data/",
                    "http://[::1]/h", "http://0.0.0.0/h", "http://[fd00::1]/h", "http://[fe80::1]/h",
                    "http://2130706433/h", "http://0x7f.0.0.1/h", "http://127.1/h", "http://[::ffff:127.0.0.1]/h",
                    "http://metadata.google.internal/h", "http://db:5432/"):
            r = call("POST", hooks(w), w["otok"], {"url": url, "events": ["order.paid"]})
            self.assertEqual(r.status, 400, (url, r))

    def test_rare_ipv6_ranges_are_refused(self):
        """Found by the judge pass at 3:25: site-local, IPv4-translated and Teredo addresses."""
        w = world()
        for url in ("http://[fec0::1]/h", "http://[::ffff:0:127.0.0.1]/h", "http://[2001:0:4136:e378:8000:63bf:3fff:fdd2]/h"):
            r = call("POST", hooks(w), w["otok"], {"url": url, "events": ["order.paid"]})
            self.assertEqual(r.status, 400, (url, r))

    def test_owner_only(self):
        w = world()
        smail = email()
        _, stok = register(mail=smail)
        add_member(w["otok"], w["org"]["id"], smail, "staff")
        _, xtok = register()
        body = {"url": "https://example.com/h", "events": ["order.paid"]}
        self.err(call("POST", hooks(w), stok, body), 403, "forbidden")
        self.err(call("GET", hooks(w), stok), 403, "forbidden")
        self.err(call("POST", hooks(w), xtok, body), 404, "not_found")
        self.err(call("GET", hooks(w), xtok), 404, "not_found")
        other = world()
        wid = call("POST", hooks(other), other["otok"], body).json["webhook"]["id"]
        self.err(call("DELETE", hooks(w, "/" + wid), w["otok"]), 404, "not_found")
        self.err(call("GET", hooks(w, "/" + wid + "/deliveries"), w["otok"]), 404, "not_found")


@unittest.skipIf(RECEIVER_HOST == "none", "no receiver the app can reach")
class Delivery(Case):
    def hook(self, w, path, events):
        url = "http://%s:%d%s" % (RECEIVER_HOST, RECEIVER_PORT, path)
        r = call("POST", hooks(w), w["otok"], {"url": url, "events": events})
        self.assertEqual(r.status, 201, r)
        return r.json["webhook"]["id"], r.json["secret"]

    def test_order_paid_is_signed_and_carries_no_codes(self):
        w = world()
        path = "/paid-" + w["org"]["id"][-6:]
        wid, secret = self.hook(w, path, ["order.paid"])
        _, btok = register()
        o, tickets = buy(btok, w, 1)
        got = wait_for(path)
        self.assertEqual(len(got), 1, "expected exactly one delivery")
        _, headers, body = got[0]
        payload = json.loads(body)
        self.assertEqual(payload["type"], "order.paid")
        self.assertIsInstance(payload["id"], str)
        self.assertTrue(payload["created_at"].endswith("Z"))
        self.assertEqual(payload["data"]["order"]["id"], o["id"])
        self.assertNotIn(tickets[0]["code"], body.decode())
        ts = headers.get("X-Gatehouse-Timestamp")
        self.assertTrue(ts.isdigit())
        self.assertLess(abs(int(ts) - time.time()), 120)
        want = "sha256=" + hmac.new(secret.encode(), ts.encode() + b"." + body, hashlib.sha256).hexdigest()
        self.assertEqual(headers.get("X-Gatehouse-Signature"), want)
        time.sleep(1.5)
        self.assertEqual(len([r for r in RECEIVED if r[0] == path]), 1)
        dl = items_of(call("GET", hooks(w, "/" + wid + "/deliveries"), w["otok"]))
        self.assertEqual(len(dl), 1)
        self.assertEqual(dl[0]["status_code"], 200)
        self.assertTrue(dl[0]["created_at"].endswith("Z"))

    def test_only_subscribed_types(self):
        w = world()
        path = "/sub-" + w["org"]["id"][-6:]
        self.hook(w, path, ["ticket.checked_in"])
        _, btok = register()
        _, tickets = buy(btok, w, 1)
        time.sleep(1.5)
        self.assertEqual([r for r in RECEIVED if r[0] == path], [])
        call("POST", "/api/orgs/%s/events/%s/check-in" % (w["org"]["id"], w["event"]["id"]), w["otok"], {"code": tickets[0]["code"]})
        got = wait_for(path)
        self.assertEqual(len(got), 1)
        self.assertEqual(json.loads(got[0][2])["type"], "ticket.checked_in")
        self.assertNotIn(tickets[0]["code"], got[0][2].decode())

    def test_retries_keep_the_same_id_and_stop_on_success(self):
        w = world()
        path = "/retry-" + w["org"]["id"][-6:]
        BEHAVIOUR[path] = [500, 302]
        wid, _ = self.hook(w, path, ["order.paid"])
        _, btok = register()
        buy(btok, w, 1)
        got = wait_for(path, 3, timeout=RETRY_BASE * 3 + 15)
        self.assertEqual(len(got), 3, "500, then a redirect (a failure, not followed), then 200")
        ids = {json.loads(b)["id"] for _, _, b in got}
        self.assertEqual(len(ids), 1)
        self.assertEqual([r for r in RECEIVED if r[0] == "/redirected"], [])
        time.sleep(RETRY_BASE + 1)
        self.assertEqual(len([r for r in RECEIVED if r[0] == path]), 3)
        dl = items_of(call("GET", hooks(w, "/" + wid + "/deliveries"), w["otok"]))
        self.assertEqual([d["status_code"] for d in dl], [500, 302, 200])

    def test_refund_and_cancel_and_promotion_events(self):
        w = world(quantity=1, price_cents=100)
        path = "/all-" + w["org"]["id"][-6:]
        self.hook(w, path, ["order.refunded", "waitlist.promoted", "event.cancelled"])
        _, btok = register()
        o, tickets = buy(btok, w, 1)
        _, a = register()
        call("POST", "/api/events/%s/ticket-types/%s/waitlist" % (w["event"]["id"], w["tt"]["id"]), a)
        call("POST", "/api/orgs/%s/orders/%s/refunds" % (w["org"]["id"], o["id"]), w["otok"],
             {"ticket_ids": [tickets[0]["id"]]}, {"Idempotency-Key": "k"})
        got = wait_for(path, 2)
        self.assertEqual(sorted(json.loads(b)["type"] for _, _, b in got), ["order.refunded", "waitlist.promoted"])
        call("POST", "/api/orgs/%s/events/%s/cancel" % (w["org"]["id"], w["event"]["id"]), w["otok"])
        got = wait_for(path, 3)
        self.assertIn("event.cancelled", [json.loads(b)["type"] for _, _, b in got])

    def test_api_is_not_slowed_by_a_dead_receiver(self):
        w = world()
        r = call("POST", hooks(w), w["otok"], {"url": "http://%s:1/dead" % RECEIVER_HOST, "events": ["order.paid"]})
        self.assertEqual(r.status, 201, r)
        _, btok = register()
        t0 = time.time()
        buy(btok, w, 1)
        self.assertLess(time.time() - t0, 3.0)


if __name__ == "__main__":
    unittest.main()

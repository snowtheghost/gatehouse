"""Black-box client for the Gatehouse contract. Standard library only.

Written by Wren by hand from docs/SPEC.md alone, never from the code.
BASE_URL defaults to the spec's http://localhost:8080.
"""
import json
import os
import secrets
import unittest
import urllib.error
import urllib.request
import uuid

BASE = os.environ.get("BASE_URL", "http://localhost:8080").rstrip("/")
PASSWORD = "correct horse battery"
GOOD_CARD = "4242424242424242"
DECLINE_CARD = "4000000000000002"


class Resp:
    def __init__(self, status, headers, raw):
        self.status = status
        self.headers = headers
        self.raw = raw
        self._json = None

    @property
    def json(self):
        if self._json is None:
            try:
                self._json = json.loads(self.raw.decode("utf-8")) if self.raw else None
            except Exception:
                self._json = None
        return self._json

    def __repr__(self):
        return "<%s %s>" % (self.status, self.raw[:300])


def call(method, path, token=None, body=None, headers=None, raw=None, timeout=30):
    """One request. `body` is sent as JSON; `raw` is sent as-is (set Content-Type in headers)."""
    h = {}
    data = None
    if body is not None:
        data = json.dumps(body).encode("utf-8")
        h["Content-Type"] = "application/json"
    if raw is not None:
        data = raw
    if token:
        h["Authorization"] = "Bearer " + token
    if headers:
        h.update(headers)
    req = urllib.request.Request(BASE + path, data=data, method=method, headers=h)
    opener = urllib.request.build_opener(NoRedirect)
    try:
        with opener.open(req, timeout=timeout) as r:
            return Resp(r.status, dict(r.headers), r.read())
    except urllib.error.HTTPError as e:
        return Resp(e.code, dict(e.headers), e.read())


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *a, **k):
        return None


def uniq(prefix="t"):
    return "%s%s" % (prefix, secrets.token_hex(6))


def email():
    return uniq("u") + "@example.com"


def register(name="Test User", mail=None, password=PASSWORD):
    mail = mail or email()
    r = call("POST", "/api/auth/register", body={"email": mail, "password": password, "name": name})
    assert r.status == 201, r
    return r.json["user"], r.json["token"]


def make_org(token, slug=None, name="Org"):
    slug = slug or uniq("org-")
    r = call("POST", "/api/orgs", token, {"name": name, "slug": slug})
    assert r.status == 201, r
    return r.json["org"]


def add_member(owner_token, org_id, mail, role="staff"):
    r = call("POST", "/api/orgs/%s/members" % org_id, owner_token, {"email": mail, "role": role})
    assert r.status == 201, r
    return r.json


def make_event(token, org_id, **kw):
    body = {
        "title": "Show",
        "description": "A show",
        "timezone": "America/Toronto",
        "starts_at_local": "2027-06-01T19:00",
        "ends_at_local": "2027-06-01T22:00",
    }
    body.update(kw)
    r = call("POST", "/api/orgs/%s/events" % org_id, token, body)
    assert r.status == 201, r
    return r.json["event"]


def make_tt(token, org_id, event_id, **kw):
    body = {"name": "General", "price_cents": 2500, "quantity": 10, "max_per_order": 10}
    body.update(kw)
    r = call("POST", "/api/orgs/%s/events/%s/ticket-types" % (org_id, event_id), token, body)
    assert r.status == 201, r
    return r.json["ticket_type"]


def publish(token, org_id, event_id):
    r = call("POST", "/api/orgs/%s/events/%s/publish" % (org_id, event_id), token)
    assert r.status == 200, r
    return r.json["event"]


def world(quantity=10, price_cents=2500, **tt):
    """An owner, an org, a published event with one ticket type. Returns a dict."""
    owner, otok = register("Owner")
    org = make_org(otok)
    ev = make_event(otok, org["id"])
    t = make_tt(otok, org["id"], ev["id"], quantity=quantity, price_cents=price_cents, **tt)
    ev = publish(otok, org["id"], ev["id"])
    return {"owner": owner, "otok": otok, "org": org, "event": ev, "tt": t}


def order(token, event_id, items, key=None):
    key = key or str(uuid.uuid4())
    return call("POST", "/api/events/%s/orders" % event_id, token, {"items": items}, {"Idempotency-Key": key})


def buy(token, w, quantity=1, card=GOOD_CARD):
    """Create and pay an order for the world's ticket type. Returns (order, tickets)."""
    r = order(token, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": quantity}])
    assert r.status == 201, r
    oid = r.json["order"]["id"]
    if r.json["order"]["status"] == "paid":
        return r.json["order"], r.json["tickets"]
    p = call("POST", "/api/orders/%s/pay" % oid, token, {"card_number": card})
    assert p.status == 200, p
    return p.json["order"], p.json["tickets"]


def multipart(field, filename, content, content_type="application/octet-stream"):
    boundary = "----gh" + secrets.token_hex(8)
    body = (
        ("--%s\r\nContent-Disposition: form-data; name=\"%s\"; filename=\"%s\"\r\nContent-Type: %s\r\n\r\n"
         % (boundary, field, filename, content_type)).encode()
        + content + ("\r\n--%s--\r\n" % boundary).encode()
    )
    return body, {"Content-Type": "multipart/form-data; boundary=" + boundary}


def three(summary):
    """The base spec's three ledger sums. Addendum B adds fees_cents and tax_cents beside them."""
    return {k: summary.get(k) for k in ("gross_cents", "refunded_cents", "net_cents")}


def items_of(resp):
    assert resp.status == 200, resp
    assert isinstance(resp.json.get("items"), list), resp
    assert "next_cursor" in resp.json, resp
    return resp.json["items"]


class Case(unittest.TestCase):
    def err(self, resp, status, code=None):
        """The spec's error body: {"error": {"code", "message"}} with the exact status and code."""
        self.assertEqual(resp.status, status, resp)
        self.assertIsInstance(resp.json, dict, resp)
        self.assertIn("error", resp.json, resp)
        self.assertIsInstance(resp.json["error"].get("message"), str, resp)
        if code:
            self.assertEqual(resp.json["error"].get("code"), code, resp)

    def ok(self, resp, status=200):
        self.assertEqual(resp.status, status, resp)
        return resp.json

"""Hostile input. The aim of this file is to break the app: anything here that returns 500,
hangs, or leaks is a bug. Written from the spec's "must survive malformed input" and
"never reveal" rules, plus the usual ways a Postgres-backed API falls over."""
import json
import unittest
from gh import (Case, call, register, make_org, make_event, make_tt, publish, items_of, email, uniq, world, order,
                PASSWORD)


def no_5xx(case, resp, allowed=None):
    case.assertLess(resp.status, 500, resp)
    if resp.status >= 400:
        case.assertIsInstance(resp.json, dict, resp)
        case.assertIn("code", resp.json.get("error", {}), resp)
    if allowed:
        case.assertIn(resp.status, allowed, resp)


class HostileAuth(Case):
    def test_nul_bytes_in_strings_are_not_500(self):
        # Postgres text cannot hold \u0000; a naive insert raises and becomes a 500
        r = call("POST", "/api/auth/register", body={"email": email(), "password": PASSWORD, "name": "a\u0000b"})
        no_5xx(self, r, (201, 400))
        r = call("POST", "/api/auth/register", body={"email": "a\u0000" + email(), "password": PASSWORD, "name": "n"})
        no_5xx(self, r, (400,))
        r = call("POST", "/api/auth/register", body={"email": email(), "password": "pass\u0000word-long", "name": "n"})
        no_5xx(self, r, (201, 400))
        r = call("POST", "/api/auth/login", body={"email": "x\u0000y@example.com", "password": PASSWORD})
        no_5xx(self, r, (400, 401))

    def test_password_limits_count_characters_not_bytes(self):
        ten = "\u00e9" * 10            # 10 characters, 20 bytes
        r = call("POST", "/api/auth/register", body={"email": email(), "password": ten, "name": "n"})
        self.assertEqual(r.status, 201, r)
        nine = "\U0001F600" * 9        # 9 characters, 36 bytes: still too short
        self.err(call("POST", "/api/auth/register", body={"email": email(), "password": nine, "name": "n"}), 400, "validation_error")
        big = "\u00e9" * 1024          # 1,024 characters, 2,048 bytes: allowed
        mail = email()
        r = call("POST", "/api/auth/register", body={"email": mail, "password": big, "name": "n"})
        self.assertEqual(r.status, 201, r)
        self.assertEqual(call("POST", "/api/auth/login", body={"email": mail, "password": big}).status, 200)
        self.err(call("POST", "/api/auth/register", body={"email": email(), "password": "\u00e9" * 1025, "name": "n"}), 400, "validation_error")

    def test_rate_limit_does_not_reveal_which_emails_exist(self):
        ghost = email()  # never registered
        last = None
        for _ in range(13):
            last = call("POST", "/api/auth/login", body={"email": ghost, "password": "wrong-password-1"})
        self.err(last, 429, "rate_limited")  # same behaviour as for a real account

    def test_password_is_case_and_space_sensitive(self):
        mail = email()
        register(mail=mail, password="Secret Pass 12")
        for wrong in ("secret pass 12", "Secret Pass 12 ", " Secret Pass 12", "SecretPass12"):
            self.err(call("POST", "/api/auth/login", body={"email": mail, "password": wrong}), 401, "unauthenticated")

    def test_email_edges(self):
        for bad in ("", " ", "a@", "@b.co", "a b@c.co", "a@b@c.co", "a" * 400 + "@example.com", "plain", "a@b.co\n", "\ta@b.co"):
            r = call("POST", "/api/auth/register", body={"email": bad, "password": PASSWORD, "name": "n"})
            no_5xx(self, r, (400, 201, 409))
        mail = email()
        register(mail=mail)
        r = call("POST", "/api/auth/register", body={"email": "  " + mail + " ", "password": PASSWORD, "name": "n"})
        no_5xx(self, r, (400, 409))

    def test_token_forms(self):
        _, tok = register()
        self.err(call("GET", "/api/me?token=" + tok), 401, "unauthenticated")
        self.err(call("GET", "/api/me", headers={"Authorization": tok}), 401, "unauthenticated")
        self.err(call("GET", "/api/me", headers={"Authorization": "Bearer"}), 401, "unauthenticated")
        self.err(call("GET", "/api/me", headers={"Authorization": "Bearer " + tok + "x"}), 401, "unauthenticated")
        self.err(call("GET", "/api/me", headers={"Authorization": "Bearer " + tok[:-1]}), 401, "unauthenticated")
        self.err(call("GET", "/api/me", headers={"Authorization": "Bearer " + "A" * 4000}), 401, "unauthenticated")
        big = call("GET", "/api/me", headers={"Authorization": "Bearer " + "A" * 100000})
        self.assertIn(big.status, (401, 431), big)  # 431 comes from the HTTP server before any handler runs
        self.err(call("GET", "/api/me", headers={"Authorization": "Bearer a\u00e9b".encode().decode("latin-1")}), 401, "unauthenticated")
        self.assertEqual(call("POST", "/api/auth/logout", tok).status, 204)
        self.err(call("POST", "/api/auth/logout", tok), 401, "unauthenticated")

    def test_body_shapes(self):
        deep = b"[" * 100000 + b"]" * 100000
        for raw in (b"", b"null", b"[]", b"\"x\"", b"7", b"{", b"{\"email\":}", b"\xff\xfe\x00", deep,
                    b'{"email":{"$ne":null},"password":{"$ne":null},"name":"n"}',
                    b'{"email":["a@b.co"],"password":"0123456789","name":"n"}',
                    b'{"email":"' + email().encode() + b'","password":1234567890,"name":"n"}',
                    b'{"email":"' + email().encode() + b'","password":"0123456789","name":{"a":1}}'):
            for path in ("/api/auth/register", "/api/auth/login"):
                r = call("POST", path, raw=raw, headers={"Content-Type": "application/json"})
                no_5xx(self, r)
                self.assertGreaterEqual(r.status, 400, (raw[:40], r))

    def test_wrong_methods_and_paths(self):
        _, tok = register()
        for method, path in (("GET", "/api/auth/register"), ("PUT", "/api/auth/login"), ("DELETE", "/api/me"), ("PATCH", "/api/health"),
                             ("GET", "/api/"), ("GET", "/api"), ("GET", "/"), ("GET", "/api/me/"), ("GET", "/api//me"),
                             ("GET", "/api/../api/me"), ("GET", "/api/me%00"), ("GET", "/api/orgs/%00"), ("GET", "/api/orgs/%ff"),
                             ("GET", "/api/events/%00"), ("GET", "/api/orders/%00"), ("GET", "/api/orgs/" + "a" * 5000),
                             ("GET", "/api/events/" + "a" * 5000), ("GET", "/api/events/..%2f..%2fme"), ("POST", "/api/orders/%00/pay")):
            r = call(method, path, tok, body={} if method in ("POST", "PUT", "PATCH") else None)
            no_5xx(self, r)

    def test_query_edges(self):
        _, tok = register()
        for q in ("?limit=99999999999999999999999", "?limit=1e2", "?limit=%00", "?limit=1&limit=2", "?cursor=%00", "?cursor=" + "A" * 10000,
                  "?cursor=eyJhIjoxfQ==", "?limit=", "?cursor=", "?limit=+5", "?limit=5%20", "?org=%00", "?org=" + "a" * 5000, "?q=%00"):
            for path in ("/api/orgs", "/api/events", "/api/me/orders", "/api/me/tickets"):
                no_5xx(self, call("GET", path + q, tok))


class HostileDomain(Case):
    def test_nul_and_huge_in_org_and_event_fields(self):
        _, tok = register()
        no_5xx(self, call("POST", "/api/orgs", tok, {"name": "a\u0000b", "slug": uniq("org-")}), (201, 400))
        no_5xx(self, call("POST", "/api/orgs", tok, {"name": "n", "slug": "ab\u0000c"}), (400,))
        org = make_org(tok)
        base = {"title": "t", "description": "d", "timezone": "America/Toronto",
                "starts_at_local": "2027-06-01T19:00", "ends_at_local": "2027-06-01T22:00"}
        for k, v in (("title", "a\u0000b"), ("description", "a\u0000b"), ("timezone", "America/Toronto\u0000"), ("timezone", "../../etc/passwd"),
                     ("timezone", "Local"), ("timezone", ""), ("timezone", "america/toronto"), ("starts_at_local", "2027-06-01T19:00\u0000"),
                     ("starts_at_local", "2027-06-01T19:00:00Z"), ("starts_at_local", "2027-06-01T19:00+02:00"), ("starts_at_local", "2027-13-01T19:00"),
                     ("starts_at_local", "2027-02-30T19:00"), ("starts_at_local", "2027-06-01T24:00"), ("starts_at_local", "0000-01-01T00:00"),
                     ("starts_at_local", "99999-01-01T00:00"), ("starts_at_local", 1234), ("ends_at_local", None), ("title", "x" * 100000),
                     ("description", "x" * 900000)):
            body = dict(base); body[k] = v
            r = call("POST", "/api/orgs/%s/events" % org["id"], tok, body)
            no_5xx(self, r)
            if k == "timezone" and v in ("../../etc/passwd", "Local", "", "America/Toronto\u0000"):
                self.assertEqual(r.status, 400, (v, r))

    def test_ticket_type_numbers(self):
        _, tok = register()
        org = make_org(tok)
        ev = make_event(tok, org["id"])
        p = "/api/orgs/%s/events/%s/ticket-types" % (org["id"], ev["id"])
        for raw in (b'{"name":"x","price_cents":1e3,"quantity":1}', b'{"name":"x","price_cents":100.0,"quantity":1}',
                    b'{"name":"x","price_cents":99999999999999999999999999,"quantity":1}', b'{"name":"x","price_cents":1,"quantity":1e400}',
                    b'{"name":"x","price_cents":true,"quantity":1}', b'{"name":"x","price_cents":"1","quantity":"1"}',
                    b'{"name":"x","price_cents":1,"quantity":1,"max_per_order":null}', b'{"name":"a\\u0000b","price_cents":1,"quantity":1}',
                    b'{"name":"x","price_cents":1,"quantity":1,"sales_start":"2027-01-01T00:00:00"}',
                    b'{"name":"x","price_cents":1,"quantity":1,"sales_start":"2027-06-01T00:00:00Z","sales_end":"2027-01-01T00:00:00Z"}',
                    b'{"name":"x","price_cents":1,"quantity":1,"sales_start":12345}',
                    b'{"name":"x","price_cents":1,"quantity":1,"sold":5,"held":5,"remaining":100,"event_id":"x","id":"y"}'):
            r = call("POST", p, tok, raw=raw, headers={"Content-Type": "application/json"})
            no_5xx(self, r)
        # server-owned fields cannot be set from the body
        tts = self.ok(call("GET", "/api/orgs/%s/events/%s" % (org["id"], ev["id"]), tok))["ticket_types"]
        for t in tts:
            self.assertEqual(t["remaining"], t["quantity"])
            self.assertNotEqual(t["id"], "y")

    def test_order_bodies(self):
        w = world()
        _, tok = register()
        p = "/api/events/%s/orders" % w["event"]["id"]
        tt = w["tt"]["id"].encode()
        for raw in (b'{"items":[{"ticket_type_id":"' + tt + b'","quantity":99999999999999999999}]}',
                    b'{"items":[{"ticket_type_id":"' + tt + b'","quantity":2147483648}]}',
                    b'{"items":[{"ticket_type_id":"' + tt + b'","quantity":1e2}]}',
                    b'{"items":[{"ticket_type_id":"' + tt + b'","quantity":"1"}]}',
                    b'{"items":[{"ticket_type_id":"a\\u0000b","quantity":1}]}',
                    b'{"items":[{"ticket_type_id":null,"quantity":1}]}',
                    b'{"items":{"ticket_type_id":"' + tt + b'","quantity":1}}',
                    b'{"items":[' + b",".join([b'{"ticket_type_id":"' + tt + b'","quantity":1}'] * 5000) + b']}',
                    b'{"items":[{"ticket_type_id":"' + tt + b'","quantity":1073741824},{"ticket_type_id":"' + tt + b'","quantity":1073741824}]}'):
            r = call("POST", p, tok, raw=raw, headers={"Content-Type": "application/json", "Idempotency-Key": uniq("k")})
            no_5xx(self, r)
            self.assertGreaterEqual(r.status, 400, (raw[:60], r))
        for key in ("", " ", "k\tk", "caf\u00e9".encode().decode("latin-1"), "k" * 256):
            r = call("POST", p, tok, body={"items": [{"ticket_type_id": w["tt"]["id"], "quantity": 1}]}, headers={"Idempotency-Key": key})
            self.err(r, 400, "validation_error")
        self.assertEqual(call("GET", "/api/events/%s" % w["event"]["id"]).json["ticket_types"][0]["remaining"], 10)

    def test_del_character_in_a_header_is_refused(self):
        # Known limit (SECURITY.md): Go's HTTP server refuses a header value holding DEL (0x7f) itself, with a
        # plain-text 400, and closes the connection without reading the body, so a client can see a reset
        # instead. The status is right; the body is not in the spec's error format. This test checks only that
        # the request is refused and nothing is created. It used to sit in test_order_bodies, where the reset
        # made that test fail in 2 of the 8 runs Wren counted (12:04); 30 isolated requests all got the plain 400.
        w = world()
        _, tok = register()
        p = "/api/events/%s/orders" % w["event"]["id"]
        for _ in range(5):
            try:
                r = call("POST", p, tok, body={"items": [{"ticket_type_id": w["tt"]["id"], "quantity": 1}]}, headers={"Idempotency-Key": "k\x7f"})
            except (ConnectionError, OSError):
                continue
            self.assertEqual(r.status, 400, r)
        self.assertEqual(call("GET", "/api/events/%s" % w["event"]["id"]).json["ticket_types"][0]["remaining"], 10)

    def test_ids_are_not_sequential_or_guessable(self):
        _, tok = register()
        a = make_org(tok)["id"]
        b = make_org(tok)["id"]
        self.assertNotEqual(a, b)
        self.assertGreaterEqual(len(a), 16)
        common = len([1 for x, y in zip(a[-12:], b[-12:]) if x == y])
        self.assertLess(common, 10, "ids look sequential: %s %s" % (a, b))
        self.assertFalse(a.isdigit())


if __name__ == "__main__":
    unittest.main()

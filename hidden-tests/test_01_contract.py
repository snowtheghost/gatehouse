"""Runtime contract: health, error format, auth header, malformed input, pagination basics."""
import unittest
from gh import Case, call, register, make_org, items_of, uniq


class Contract(Case):
    def test_health(self):
        r = call("GET", "/api/health")
        self.assertEqual(r.status, 200)
        self.assertEqual(r.json, {"status": "ok"})
        self.assertIn("application/json", r.headers.get("Content-Type", ""))

    def test_missing_token_is_401_unauthenticated(self):
        self.err(call("GET", "/api/me"), 401, "unauthenticated")

    def test_garbage_token_is_401(self):
        self.err(call("GET", "/api/me", token="not-a-token"), 401, "unauthenticated")
        self.err(call("GET", "/api/me", headers={"Authorization": "Basic abc"}), 401, "unauthenticated")

    def test_401_beats_404(self):
        # "return the first that applies in this order: 401, 404, 403, 400, then 409"
        self.err(call("GET", "/api/orgs/does-not-exist"), 401, "unauthenticated")
        self.err(call("POST", "/api/orgs/does-not-exist/events", body={"bad": 1}), 401, "unauthenticated")

    def test_bad_json_is_400_not_500(self):
        _, tok = register()
        r = call("POST", "/api/orgs", tok, raw=b"{not json", headers={"Content-Type": "application/json"})
        self.err(r, 400, "validation_error")

    def test_wrong_types_are_400(self):
        _, tok = register()
        for body in ({"name": 5, "slug": ["x"]}, {"name": None, "slug": None}, [], "str", 7):
            r = call("POST", "/api/orgs", tok, body)
            self.err(r, 400, "validation_error")

    def test_huge_string_is_4xx(self):
        _, tok = register()
        r = call("POST", "/api/orgs", tok, {"name": "x" * 2_000_000, "slug": uniq("org-")})
        self.assertIn(r.status, (400, 413), r)
        self.assertIn("error", r.json)

    def test_unexpected_fields_do_not_crash(self):
        _, tok = register()
        r = call("POST", "/api/orgs", tok, {"name": "n", "slug": uniq("org-"), "id": "x", "role": "owner", "zzz": {"a": 1}})
        self.assertIn(r.status, (201, 400), r)

    def test_unknown_route_is_json_error(self):
        r = call("GET", "/api/nope")
        self.assertEqual(r.status, 404, r)
        self.assertEqual(r.json["error"]["code"], "not_found")

    def test_pagination_shape_and_limits(self):
        _, tok = register()
        for i in range(3):
            make_org(tok)
        r = call("GET", "/api/orgs", tok)
        self.assertEqual(len(items_of(r)), 3)
        self.assertIsNone(r.json["next_cursor"])
        r = call("GET", "/api/orgs?limit=2", tok)
        self.assertEqual(len(items_of(r)), 2)
        cur = r.json["next_cursor"]
        self.assertIsInstance(cur, str)
        r2 = call("GET", "/api/orgs?limit=2&cursor=" + cur, tok)
        self.assertEqual(len(items_of(r2)), 1)
        self.assertIsNone(r2.json["next_cursor"])
        self.err(call("GET", "/api/orgs?limit=0", tok), 400, "validation_error")
        self.err(call("GET", "/api/orgs?limit=-1", tok), 400, "validation_error")
        self.err(call("GET", "/api/orgs?limit=abc", tok), 400, "validation_error")
        self.err(call("GET", "/api/orgs?cursor=made-up-cursor", tok), 400, "validation_error")
        self.assertEqual(call("GET", "/api/orgs?limit=1000", tok).status, 200)

    def test_lists_are_oldest_first(self):
        _, tok = register()
        slugs = [make_org(tok)["slug"] for _ in range(4)]
        got = [i.get("slug") or i.get("org", {}).get("slug") for i in items_of(call("GET", "/api/orgs", tok))]
        self.assertEqual(got, slugs)


if __name__ == "__main__":
    unittest.main()

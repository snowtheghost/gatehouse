"""Events and ticket types: time zones, DST, PATCH, publish, cancel guards, public routes, bounds."""
import unittest
from gh import (Case, call, register, make_org, add_member, make_event, make_tt, publish, items_of, email, uniq,
                world, order)


def ev_path(org, ev=None, tail=""):
    p = "/api/orgs/%s/events" % org["id"]
    if ev:
        p += "/" + ev["id"]
    return p + tail


class Events(Case):
    def setUp(self):
        self.owner, self.otok = register("Owner")
        self.org = make_org(self.otok)

    def test_create_is_draft_with_local_and_utc_times(self):
        r = call("POST", ev_path(self.org), self.otok, {
            "title": "Gig", "description": "d", "timezone": "America/Toronto",
            "starts_at_local": "2027-06-01T19:00", "ends_at_local": "2027-06-01T22:00"})
        ev = self.ok(r, 201)["event"]
        self.assertEqual(ev["status"], "draft")
        self.assertEqual(ev["title"], "Gig")
        self.assertEqual(ev["timezone"], "America/Toronto")
        self.assertTrue(ev["starts_at_local"].startswith("2027-06-01T19:00"), ev)
        self.assertTrue(ev["ends_at_local"].startswith("2027-06-01T22:00"), ev)
        self.assertTrue(ev["starts_at"].startswith("2027-06-01T23:00:00"), ev)  # EDT is UTC-4
        self.assertTrue(ev["starts_at"].endswith("Z"), ev)
        self.assertTrue(ev["ends_at"].startswith("2027-06-02T02:00:00"), ev)
        self.assertTrue(ev["ends_at"].endswith("Z"), ev)
        self.assertIn("cover_url", ev)
        self.assertIsNone(ev["cover_url"])
        self.assertIsInstance(ev["id"], str)

    def test_winter_offset(self):
        ev = make_event(self.otok, self.org["id"], starts_at_local="2027-01-15T19:00", ends_at_local="2027-01-15T20:00")
        self.assertTrue(ev["starts_at"].startswith("2027-01-16T00:00:00"), ev)  # EST is UTC-5

    def test_unknown_timezone_is_400(self):
        r = call("POST", ev_path(self.org), self.otok, {
            "title": "Gig", "description": "d", "timezone": "Mars/Olympus",
            "starts_at_local": "2027-06-01T19:00", "ends_at_local": "2027-06-01T22:00"})
        self.err(r, 400, "validation_error")

    def test_dst_gap_is_invalid_local_time(self):
        for field in ("starts_at_local", "ends_at_local"):
            body = {"title": "Gig", "description": "d", "timezone": "America/Toronto",
                    "starts_at_local": "2027-03-14T01:00", "ends_at_local": "2027-03-14T05:00"}
            body[field] = "2027-03-14T02:30"
            self.err(call("POST", ev_path(self.org), self.otok, body), 400, "invalid_local_time")

    def test_dst_fold_resolves_to_earlier(self):
        ev = make_event(self.otok, self.org["id"], starts_at_local="2027-11-07T01:30", ends_at_local="2027-11-07T03:00")
        self.assertTrue(ev["starts_at"].startswith("2027-11-07T05:30:00"), ev)  # first 01:30 is EDT, UTC-4
        self.assertTrue(ev["ends_at"].startswith("2027-11-07T08:00:00"), ev)    # 03:00 EST, UTC-5

    def test_end_must_be_after_start(self):
        for s, e in (("2027-06-01T19:00", "2027-06-01T19:00"), ("2027-06-01T19:00", "2027-06-01T18:00")):
            r = call("POST", ev_path(self.org), self.otok, {
                "title": "Gig", "description": "d", "timezone": "America/Toronto", "starts_at_local": s, "ends_at_local": e})
            self.err(r, 400, "validation_error")

    def test_create_validation(self):
        for body in ({}, {"title": "", "description": "d", "timezone": "UTC", "starts_at_local": "2027-06-01T19:00", "ends_at_local": "2027-06-01T22:00"},
                     {"title": "t", "description": "d", "timezone": "UTC", "starts_at_local": "nope", "ends_at_local": "2027-06-01T22:00"},
                     {"title": 5, "description": "d", "timezone": "UTC", "starts_at_local": "2027-06-01T19:00", "ends_at_local": "2027-06-01T22:00"}):
            self.err(call("POST", ev_path(self.org), self.otok, body), 400, "validation_error")

    def test_patch_changes_only_sent_fields(self):
        ev = make_event(self.otok, self.org["id"], title="Old", description="keep me")
        j = self.ok(call("PATCH", ev_path(self.org, ev), self.otok, {"title": "New"}))
        self.assertEqual(j["event"]["title"], "New")
        self.assertEqual(j["event"]["description"], "keep me")
        self.assertEqual(j["event"]["starts_at"], ev["starts_at"])
        # status and org are not patchable
        j = call("PATCH", ev_path(self.org, ev), self.otok, {"status": "published", "org_id": "x", "id": "y"})
        self.assertIn(j.status, (200, 400), j)
        got = self.ok(call("GET", ev_path(self.org, ev), self.otok))
        self.assertEqual(got["event"]["status"], "draft")
        self.assertEqual(got["event"]["id"], ev["id"])
        # patching times re-validates
        self.err(call("PATCH", ev_path(self.org, ev), self.otok, {"starts_at_local": "2027-03-14T02:30"}), 400, "invalid_local_time")
        self.err(call("PATCH", ev_path(self.org, ev), self.otok, {"ends_at_local": "2020-01-01T00:00"}), 400, "validation_error")
        self.err(call("PATCH", ev_path(self.org, ev), self.otok, {"timezone": "Nope/Zone"}), 400, "validation_error")

    def test_detail_includes_ticket_types(self):
        ev = make_event(self.otok, self.org["id"])
        tt = make_tt(self.otok, self.org["id"], ev["id"])
        j = self.ok(call("GET", ev_path(self.org, ev), self.otok))
        self.assertEqual(j["event"]["id"], ev["id"])
        self.assertEqual([t["id"] for t in j["ticket_types"]], [tt["id"]])

    def test_publish_rules(self):
        ev = make_event(self.otok, self.org["id"])
        self.err(call("POST", ev_path(self.org, ev, "/publish"), self.otok), 409, "no_ticket_types")
        make_tt(self.otok, self.org["id"], ev["id"])
        j = self.ok(call("POST", ev_path(self.org, ev, "/publish"), self.otok))
        self.assertEqual(j["event"]["status"], "published")
        j = self.ok(call("POST", ev_path(self.org, ev, "/publish"), self.otok))
        self.assertEqual(j["event"]["status"], "published")

    def test_public_routes_show_only_published(self):
        draft = make_event(self.otok, self.org["id"])
        make_tt(self.otok, self.org["id"], draft["id"])
        self.err(call("GET", "/api/events/%s" % draft["id"]), 404, "not_found")
        pub = make_event(self.otok, self.org["id"], title="Public")
        tt = make_tt(self.otok, self.org["id"], pub["id"])
        publish(self.otok, self.org["id"], pub["id"])
        j = self.ok(call("GET", "/api/events/%s" % pub["id"]))
        self.assertEqual(j["event"]["id"], pub["id"])
        self.assertEqual(j["ticket_types"][0]["id"], tt["id"])
        ids = [e["id"] for e in items_of(call("GET", "/api/events?org=" + self.org["slug"]))]
        self.assertEqual(ids, [pub["id"]])
        self.assertEqual(items_of(call("GET", "/api/events?org=" + uniq("nope-"))), [])
        self.ok(call("GET", "/api/events"))
        # member list shows all statuses
        mine = [e["id"] for e in items_of(call("GET", ev_path(self.org), self.otok))]
        self.assertEqual(mine, [draft["id"], pub["id"]])
        self.err(call("GET", "/api/events/nope"), 404, "not_found")

    def test_cancelled_event_is_frozen_and_hidden(self):
        ev = make_event(self.otok, self.org["id"])
        tt = make_tt(self.otok, self.org["id"], ev["id"])
        publish(self.otok, self.org["id"], ev["id"])
        j = self.ok(call("POST", ev_path(self.org, ev, "/cancel"), self.otok))
        self.assertEqual(j["event"]["status"], "cancelled")
        self.err(call("GET", "/api/events/%s" % ev["id"]), 404, "not_found")
        self.err(call("PATCH", ev_path(self.org, ev), self.otok, {"title": "x"}), 409, "event_cancelled")
        self.err(call("POST", ev_path(self.org, ev, "/publish"), self.otok), 409, "event_cancelled")
        self.err(call("POST", ev_path(self.org, ev, "/cancel"), self.otok), 409, "event_cancelled")
        self.err(call("POST", ev_path(self.org, ev, "/ticket-types"), self.otok,
                      {"name": "VIP", "price_cents": 1, "quantity": 1}), 409, "event_cancelled")
        self.err(call("PATCH", ev_path(self.org, ev, "/ticket-types/" + tt["id"]), self.otok, {"name": "x"}), 409, "event_cancelled")
        # members still see it
        self.assertEqual(self.ok(call("GET", ev_path(self.org, ev), self.otok))["event"]["status"], "cancelled")

    def test_draft_can_be_cancelled(self):
        ev = make_event(self.otok, self.org["id"])
        self.assertEqual(self.ok(call("POST", ev_path(self.org, ev, "/cancel"), self.otok))["event"]["status"], "cancelled")

    def test_staff_can_edit_but_not_cancel_and_strangers_get_404(self):
        smail = email()
        _, stok = register(mail=smail)
        add_member(self.otok, self.org["id"], smail, "staff")
        ev = make_event(stok, self.org["id"])
        make_tt(stok, self.org["id"], ev["id"])
        self.ok(call("PATCH", ev_path(self.org, ev), stok, {"title": "by staff"}))
        self.ok(call("POST", ev_path(self.org, ev, "/publish"), stok))
        self.err(call("POST", ev_path(self.org, ev, "/cancel"), stok), 403, "forbidden")
        _, xtok = register()
        self.err(call("GET", ev_path(self.org, ev), xtok), 404, "not_found")
        self.err(call("PATCH", ev_path(self.org, ev), xtok, {"title": "x"}), 404, "not_found")
        self.err(call("POST", ev_path(self.org, ev, "/cancel"), xtok), 404, "not_found")
        self.err(call("POST", ev_path(self.org, ev, "/ticket-types"), xtok, {}), 404, "not_found")

    def test_event_of_another_org_is_404_through_my_org(self):
        _, tok2 = register()
        org2 = make_org(tok2)
        ev2 = make_event(tok2, org2["id"])
        tt2 = make_tt(tok2, org2["id"], ev2["id"])
        # I am an owner of self.org, and I name org2's event under my own org path
        self.err(call("GET", ev_path(self.org, ev2), self.otok), 404, "not_found")
        self.err(call("PATCH", ev_path(self.org, ev2), self.otok, {"title": "hijack"}), 404, "not_found")
        self.err(call("POST", ev_path(self.org, ev2, "/cancel"), self.otok), 404, "not_found")
        self.err(call("POST", ev_path(self.org, ev2, "/publish"), self.otok), 404, "not_found")
        self.err(call("POST", ev_path(self.org, ev2, "/ticket-types"), self.otok,
                      {"name": "VIP", "price_cents": 1, "quantity": 1}), 404, "not_found")
        mine = make_event(self.otok, self.org["id"])
        self.err(call("PATCH", ev_path(self.org, mine, "/ticket-types/" + tt2["id"]), self.otok, {"name": "x"}), 404, "not_found")
        self.assertEqual(self.ok(call("GET", "/api/orgs/%s/events/%s" % (org2["id"], ev2["id"]), tok2))["event"]["title"], "Show")

    def test_ticket_type_bounds_and_defaults(self):
        ev = make_event(self.otok, self.org["id"])
        p = ev_path(self.org, ev, "/ticket-types")
        j = self.ok(call("POST", p, self.otok, {"name": "GA", "price_cents": 0, "quantity": 1}), 201)["ticket_type"]
        self.assertEqual(j["max_per_order"], 10)
        self.assertEqual(j["remaining"], 1)
        self.assertEqual(j["price_cents"], 0)
        for bad in ({"name": "x", "price_cents": -1, "quantity": 1}, {"name": "x", "price_cents": 100_000_001, "quantity": 1},
                    {"name": "x", "price_cents": 1, "quantity": 0}, {"name": "x", "price_cents": 1, "quantity": 1_000_001},
                    {"name": "x", "price_cents": 1, "quantity": 1, "max_per_order": 0},
                    {"name": "x", "price_cents": 1, "quantity": 1, "max_per_order": 1001},
                    {"name": "x", "price_cents": 1.5, "quantity": 1}, {"name": "x", "price_cents": "100", "quantity": 1},
                    {"price_cents": 1, "quantity": 1}, {"name": "x", "price_cents": 1, "quantity": 1, "sales_start": "yesterday"}):
            self.err(call("POST", p, self.otok, bad), 400, "validation_error")
        for good in ({"name": "a", "price_cents": 100_000_000, "quantity": 1_000_000, "max_per_order": 1000},):
            self.ok(call("POST", p, self.otok, good), 201)

    def test_ticket_type_patch_and_quantity_below_sold(self):
        w = world(quantity=5)
        _, btok = register()
        r = order(btok, w["event"]["id"], [{"ticket_type_id": w["tt"]["id"], "quantity": 3}])
        self.assertEqual(r.status, 201, r)
        p = "/api/orgs/%s/events/%s/ticket-types/%s" % (w["org"]["id"], w["event"]["id"], w["tt"]["id"])
        self.err(call("PATCH", p, w["otok"], {"quantity": 2}), 409, "quantity_below_sold")
        j = self.ok(call("PATCH", p, w["otok"], {"quantity": 3}))["ticket_type"]
        self.assertEqual(j["remaining"], 0)
        j = self.ok(call("PATCH", p, w["otok"], {"name": "Renamed"}))["ticket_type"]
        self.assertEqual(j["name"], "Renamed")
        self.assertEqual(j["quantity"], 3)
        pub = self.ok(call("GET", "/api/events/%s" % w["event"]["id"]))
        self.assertEqual(pub["ticket_types"][0]["remaining"], 0)


if __name__ == "__main__":
    unittest.main()

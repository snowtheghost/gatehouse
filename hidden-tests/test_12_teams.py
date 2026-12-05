"""Addendum A: teams. Written by Wren by hand from docs/ADDENDUM-A.md alone, never from the code.

The tree used by most tests:

    Toronto (root)          Montreal (root)
      Music
      Sports

    lead_tor   lead of Toronto          covers and leads Toronto, Music, Sports
    lead_mus   lead of Music            covers and leads Music only
    mem_mus    member of Music          covers Music only, leads nothing
    mem_spo    member of Sports         covers Sports only
    free       org staff in no team     sees every event (rule 3)

Events: e_none (no team), e_tor, e_mus, e_spo, e_mtl. Each is published, with one paid order.
"""
import threading
import unittest
import uuid
from gh import three, Case, call, register, make_org, add_member, make_event, make_tt, publish, order, items_of, email, multipart, GOOD_CARD


def teams_path(org, tail=""):
    return "/api/orgs/%s/teams%s" % (org["id"], tail)


def make_team(tok, org, name, parent=None):
    body = {"name": name}
    if parent is not None:
        body["parent_team_id"] = parent
    r = call("POST", teams_path(org), tok, body)
    assert r.status == 201, r
    return r.json["team"]


def join(tok, org, team_id, user_id, role="member"):
    return call("POST", teams_path(org, "/%s/members" % team_id), tok, {"user_id": user_id, "role": role})


def staff(otok, org, name="Staff"):
    mail = email()
    user, tok = register(name, mail=mail)
    add_member(otok, org["id"], mail, "staff")
    return user, tok


def paid_event(otok, org, btok, team_id=None, price=1000):
    """A published event (in team_id, or none) with one paid order of one ticket. Returns a dict."""
    kw = {"team_id": team_id} if team_id is not None else {}
    ev = make_event(otok, org["id"], **kw)
    tt = make_tt(otok, org["id"], ev["id"], price_cents=price, quantity=50)
    publish(otok, org["id"], ev["id"])
    r = order(btok, ev["id"], [{"ticket_type_id": tt["id"], "quantity": 1}])
    assert r.status == 201, r
    p = call("POST", "/api/orders/%s/pay" % r.json["order"]["id"], btok, {"card_number": GOOD_CARD})
    assert p.status == 200, p
    return {"event": ev, "tt": tt, "order": p.json["order"], "tickets": p.json["tickets"]}


class Tree:
    """Built once per class that needs it."""

    def __init__(self):
        self.owner, self.otok = register("Owner")
        self.org = make_org(self.otok)
        o, org = self.otok, self.org
        self.toronto = make_team(o, org, "Toronto")
        self.music = make_team(o, org, "Music", self.toronto["id"])
        self.sports = make_team(o, org, "Sports", self.toronto["id"])
        self.montreal = make_team(o, org, "Montreal")
        self.lead_tor, self.lead_tor_tok = staff(o, org, "Lead Toronto")
        self.lead_mus, self.lead_mus_tok = staff(o, org, "Lead Music")
        self.mem_mus, self.mem_mus_tok = staff(o, org, "Member Music")
        self.mem_spo, self.mem_spo_tok = staff(o, org, "Member Sports")
        self.free, self.free_tok = staff(o, org, "Free Staff")
        for team, user, role in ((self.toronto, self.lead_tor, "lead"), (self.music, self.lead_mus, "lead"),
                                 (self.music, self.mem_mus, "member"), (self.sports, self.mem_spo, "member")):
            r = join(o, org, team["id"], user["id"], role)
            assert r.status == 201, r
        self.buyer, self.btok = register("Buyer")
        self.e_none = paid_event(o, org, self.btok, None, 100)
        self.e_tor = paid_event(o, org, self.btok, self.toronto["id"], 200)
        self.e_mus = paid_event(o, org, self.btok, self.music["id"], 400)
        self.e_spo = paid_event(o, org, self.btok, self.sports["id"], 800)
        self.e_mtl = paid_event(o, org, self.btok, self.montreal["id"], 1600)
        self.all = {"none": self.e_none, "tor": self.e_tor, "mus": self.e_mus, "spo": self.e_spo, "mtl": self.e_mtl}

    def ev(self, e, tail=""):
        return "/api/orgs/%s/events/%s%s" % (self.org["id"], e["event"]["id"], tail)


class TeamRoutes(Case):
    def test_create_list_and_shape(self):
        _, otok = register()
        org = make_org(otok)
        r = call("POST", teams_path(org), otok, {"name": "Toronto"})
        j = self.ok(r, 201)
        self.assertEqual(set(j), {"team"})
        root = j["team"]
        self.assertEqual(root["name"], "Toronto")
        self.assertIsNone(root["parent_team_id"])
        self.assertIsInstance(root["id"], str)
        child = self.ok(call("POST", teams_path(org), otok, {"name": "Music", "parent_team_id": root["id"]}), 201)["team"]
        self.assertEqual(child["parent_team_id"], root["id"])
        explicit = self.ok(call("POST", teams_path(org), otok, {"name": "Montreal", "parent_team_id": None}), 201)["team"]
        self.assertIsNone(explicit["parent_team_id"])
        _, stok = staff(otok, org)
        for tok in (otok, stok):  # any org member
            items = items_of(call("GET", teams_path(org), tok))
            self.assertEqual([t["id"] for t in items], [root["id"], child["id"], explicit["id"]])  # oldest first
            for t in items:
                self.assertTrue({"id", "name", "parent_team_id"} <= set(t), t)
        page = call("GET", teams_path(org, "?limit=2"), otok).json
        self.assertEqual(len(page["items"]), 2)
        self.assertIsInstance(page["next_cursor"], str)
        rest = call("GET", teams_path(org, "?limit=2&cursor=" + page["next_cursor"]), otok).json
        self.assertEqual([t["id"] for t in rest["items"]], [explicit["id"]])
        self.assertIsNone(rest["next_cursor"])
        self.err(call("GET", teams_path(org, "?limit=0"), otok), 400, "validation_error")
        self.err(call("GET", teams_path(org, "?cursor=nope"), otok), 400, "validation_error")

    def test_create_validation(self):
        _, otok = register()
        org = make_org(otok)
        for body in ({}, {"name": ""}, {"name": 5}, {"name": "x", "parent_team_id": 5}):
            self.err(call("POST", teams_path(org), otok, body), 400, "validation_error")
        self.err(call("POST", teams_path(org), otok, {"name": "x", "parent_team_id": "team_nope"}), 404, "not_found")
        _, otok2 = register()
        org2 = make_org(otok2)
        foreign = make_team(otok2, org2, "Theirs")
        self.err(call("POST", teams_path(org), otok, {"name": "x", "parent_team_id": foreign["id"]}), 404, "not_found")

    def test_auth_and_tenancy(self):
        _, otok = register()
        org = make_org(otok)
        team = make_team(otok, org, "T")
        _, stranger = register()
        _, otok2 = register()
        org2 = make_org(otok2)
        routes = [("POST", teams_path(org), {"name": "x"}), ("GET", teams_path(org), None),
                  ("PATCH", teams_path(org, "/" + team["id"]), {"name": "y"}), ("DELETE", teams_path(org, "/" + team["id"]), None),
                  ("GET", teams_path(org, "/%s/members" % team["id"]), None),
                  ("POST", teams_path(org, "/%s/members" % team["id"]), {"user_id": "usr_x", "role": "member"}),
                  ("DELETE", teams_path(org, "/%s/members/usr_x" % team["id"]), None)]
        for method, path, body in routes:
            self.err(call(method, path, None, body), 401, "unauthenticated")
            self.err(call(method, path, stranger, body), 404, "not_found")
            self.err(call(method, path, otok2, body), 404, "not_found")  # an owner of another org
        # a team of another org named under my org: 404, for the owner too
        for method, tail, body in (("PATCH", "/" + team["id"], {"name": "y"}), ("DELETE", "/" + team["id"], None),
                                   ("GET", "/%s/members" % team["id"], None),
                                   ("POST", "/%s/members" % team["id"], {"user_id": "usr_x", "role": "member"})):
            self.err(call(method, teams_path(org2, tail), otok2, body), 404, "not_found")
        self.assertEqual(call("GET", teams_path(org), otok).json["items"][0]["name"], "T")  # untouched

    def test_who_can_create(self):
        t = Tree()
        org = t.org
        # root teams: owners only
        for tok in (t.free_tok, t.mem_mus_tok, t.lead_tor_tok, t.lead_mus_tok):
            self.err(call("POST", teams_path(org), tok, {"name": "Root"}), 403, "forbidden")
        # the lead of a team, or of any of its ancestors, can create child teams under it
        self.ok(call("POST", teams_path(org), t.lead_tor_tok, {"name": "Under Toronto", "parent_team_id": t.toronto["id"]}), 201)
        self.ok(call("POST", teams_path(org), t.lead_tor_tok, {"name": "Under Music", "parent_team_id": t.music["id"]}), 201)
        self.ok(call("POST", teams_path(org), t.lead_mus_tok, {"name": "Under Music 2", "parent_team_id": t.music["id"]}), 201)
        # not upward, not sideways, not in another tree; members and staff in no team never
        self.err(call("POST", teams_path(org), t.lead_mus_tok, {"name": "x", "parent_team_id": t.toronto["id"]}), 403, "forbidden")
        self.err(call("POST", teams_path(org), t.lead_mus_tok, {"name": "x", "parent_team_id": t.sports["id"]}), 403, "forbidden")
        self.err(call("POST", teams_path(org), t.lead_tor_tok, {"name": "x", "parent_team_id": t.montreal["id"]}), 403, "forbidden")
        self.err(call("POST", teams_path(org), t.mem_mus_tok, {"name": "x", "parent_team_id": t.music["id"]}), 403, "forbidden")
        self.err(call("POST", teams_path(org), t.free_tok, {"name": "x", "parent_team_id": t.music["id"]}), 403, "forbidden")
        # 404 before 403: a parent that is not a team of this org, asked by someone who may not create anyway
        self.err(call("POST", teams_path(org), t.mem_mus_tok, {"name": "x", "parent_team_id": "team_nope"}), 404, "not_found")

    def test_patch_and_delete_are_owner_only(self):
        t = Tree()
        org = t.org
        for tok in (t.free_tok, t.mem_mus_tok, t.lead_mus_tok, t.lead_tor_tok):
            self.err(call("PATCH", teams_path(org, "/" + t.music["id"]), tok, {"name": "Renamed"}), 403, "forbidden")
            self.err(call("DELETE", teams_path(org, "/" + t.music["id"]), tok), 403, "forbidden")
            self.err(call("PATCH", teams_path(org, "/team_nope"), tok, {"name": "Renamed"}), 404, "not_found")  # 404 before 403
        j = self.ok(call("PATCH", teams_path(org, "/" + t.music["id"]), t.otok, {"name": "Jazz"}))
        self.assertEqual(j["team"]["name"], "Jazz")
        self.assertEqual(j["team"]["parent_team_id"], t.toronto["id"])  # only the field sent changes
        self.err(call("PATCH", teams_path(org, "/" + t.music["id"]), t.otok, {"name": ""}), 400, "validation_error")
        self.err(call("PATCH", teams_path(org, "/" + t.music["id"]), t.otok, {"parent_team_id": "team_nope"}), 404, "not_found")
        self.err(call("PATCH", teams_path(org, "/team_nope"), t.otok, {"name": "x"}), 404, "not_found")
        self.err(call("DELETE", teams_path(org, "/team_nope"), t.otok), 404, "not_found")

    def test_move_changes_what_people_cover(self):
        t = Tree()
        # Music moves from Toronto to Montreal: Toronto's lead stops covering its events
        self.assertEqual(call("GET", t.ev(t.e_mus), t.lead_tor_tok).status, 200)
        j = self.ok(call("PATCH", teams_path(t.org, "/" + t.music["id"]), t.otok, {"parent_team_id": t.montreal["id"]}))
        self.assertEqual(j["team"]["parent_team_id"], t.montreal["id"])
        self.err(call("GET", t.ev(t.e_mus), t.lead_tor_tok), 404, "not_found")
        self.assertEqual(call("GET", t.ev(t.e_mus), t.mem_mus_tok).status, 200)
        # and back to a root team
        j = self.ok(call("PATCH", teams_path(t.org, "/" + t.music["id"]), t.otok, {"parent_team_id": None}))
        self.assertIsNone(j["team"]["parent_team_id"])

    def test_depth_limit(self):
        _, otok = register()
        org = make_org(otok)
        chain = [make_team(otok, org, "L1")]
        for level in range(2, 6):
            chain.append(make_team(otok, org, "L%d" % level, chain[-1]["id"]))  # levels 2 to 5 are fine
        self.err(call("POST", teams_path(org), otok, {"name": "L6", "parent_team_id": chain[-1]["id"]}), 400, "team_too_deep")
        # moving: a two-level branch under level 4 would put its child at level 6
        a = make_team(otok, org, "A")
        b = make_team(otok, org, "B", a["id"])
        self.err(call("PATCH", teams_path(org, "/" + a["id"]), otok, {"parent_team_id": chain[3]["id"]}), 400, "team_too_deep")
        self.err(call("PATCH", teams_path(org, "/" + a["id"]), otok, {"parent_team_id": chain[4]["id"]}), 400, "team_too_deep")
        j = self.ok(call("PATCH", teams_path(org, "/" + a["id"]), otok, {"parent_team_id": chain[2]["id"]}))  # A at 4, B at 5
        self.assertEqual(j["team"]["parent_team_id"], chain[2]["id"])
        self.err(call("POST", teams_path(org), otok, {"name": "under B", "parent_team_id": b["id"]}), 400, "team_too_deep")
        self.assertEqual(len(items_of(call("GET", teams_path(org), otok))), 7)  # nothing was created by the refusals

    def test_cycles(self):
        _, otok = register()
        org = make_org(otok)
        a = make_team(otok, org, "A")
        b = make_team(otok, org, "B", a["id"])
        c = make_team(otok, org, "C", b["id"])
        self.err(call("PATCH", teams_path(org, "/" + a["id"]), otok, {"parent_team_id": a["id"]}), 400, "team_cycle")
        self.err(call("PATCH", teams_path(org, "/" + a["id"]), otok, {"parent_team_id": b["id"]}), 400, "team_cycle")
        self.err(call("PATCH", teams_path(org, "/" + a["id"]), otok, {"parent_team_id": c["id"]}), 400, "team_cycle")
        self.err(call("PATCH", teams_path(org, "/" + b["id"]), otok, {"parent_team_id": c["id"]}), 400, "team_cycle")
        got = {x["id"]: x["parent_team_id"] for x in items_of(call("GET", teams_path(org), otok))}
        self.assertEqual(got, {a["id"]: None, b["id"]: a["id"], c["id"]: b["id"]})

    def test_two_moves_at_once_never_make_a_cycle(self):
        _, otok = register()
        org = make_org(otok)
        for _ in range(6):
            a = make_team(otok, org, "A")
            b = make_team(otok, org, "B")
            res = []
            start = threading.Event()

            def move(team, parent):
                start.wait()
                res.append(call("PATCH", teams_path(org, "/" + team["id"]), otok, {"parent_team_id": parent["id"]}).status)

            ts = [threading.Thread(target=move, args=(a, b)), threading.Thread(target=move, args=(b, a))]
            [x.start() for x in ts]
            start.set()
            [x.join() for x in ts]
            self.assertEqual(sorted(res), [200, 400], res)
            got = {x["id"]: x["parent_team_id"] for x in items_of(call("GET", teams_path(org, "?limit=100"), otok))}
            self.assertFalse(got[a["id"]] == b["id"] and got[b["id"]] == a["id"])

    def test_delete(self):
        _, otok = register()
        org = make_org(otok)
        parent = make_team(otok, org, "P")
        child = make_team(otok, org, "C", parent["id"])
        self.err(call("DELETE", teams_path(org, "/" + parent["id"]), otok), 409, "team_not_empty")  # has a child team
        ev = make_event(otok, org["id"], team_id=child["id"])
        self.err(call("DELETE", teams_path(org, "/" + child["id"]), otok), 409, "team_not_empty")  # has an event
        r = call("POST", "/api/orgs/%s/events/%s/cancel" % (org["id"], ev["id"]), otok)
        self.assertEqual(r.status, 200, r)
        self.err(call("DELETE", teams_path(org, "/" + child["id"]), otok), 409, "team_not_empty")  # a cancelled event is still an event (D17)
        # an empty team with a member: deleting it removes the membership
        solo = make_team(otok, org, "Solo")
        user, stok = staff(otok, org)
        self.ok(join(otok, org, solo["id"], user["id"]), 201)
        self.err(call("GET", "/api/orgs/%s/events/%s" % (org["id"], ev["id"]), stok), 404, "not_found")  # in a team, does not cover
        r = call("DELETE", teams_path(org, "/" + solo["id"]), otok)
        self.assertEqual(r.status, 204, r)
        self.assertEqual(r.raw, b"")
        self.assertNotIn(solo["id"], [x["id"] for x in items_of(call("GET", teams_path(org), otok))])
        self.err(call("GET", teams_path(org, "/%s/members" % solo["id"]), otok), 404, "not_found")
        self.assertEqual(call("GET", "/api/orgs/%s/events/%s" % (org["id"], ev["id"]), stok).status, 200)  # in no team again: rule 3


class TeamMembers(Case):
    def test_add_list_and_shape(self):
        _, otok = register()
        org = make_org(otok)
        team = make_team(otok, org, "T")
        user, stok = staff(otok, org)
        r = join(otok, org, team["id"], user["id"], "lead")
        j = self.ok(r, 201)
        self.assertEqual(set(j), {"team_id", "user", "role"})
        self.assertEqual((j["team_id"], j["user"]["id"], j["role"]), (team["id"], user["id"], "lead"))
        self.assertNotIn("password", r.raw.decode().lower())
        self.assertNotIn("token", r.raw.decode().lower())
        other, other_tok = staff(otok, org)
        for tok in (otok, stok, other_tok):  # any org member, in the team or not
            items = items_of(call("GET", teams_path(org, "/%s/members" % team["id"]), tok))
            self.assertEqual([(m["user"]["id"], m["role"]) for m in items], [(user["id"], "lead")])
            self.assertEqual(set(items[0]), {"user", "role"})
        self.err(call("GET", teams_path(org, "/team_nope/members"), otok), 404, "not_found")

    def test_add_rules(self):
        _, otok = register()
        org = make_org(otok)
        team = make_team(otok, org, "T")
        user, _ = staff(otok, org)
        outsider, _ = register()
        self.err(join(otok, org, team["id"], outsider["id"]), 404, "not_found")  # rule 1: not an org member
        self.err(join(otok, org, team["id"], "usr_nope"), 404, "not_found")
        for body in ({}, {"user_id": user["id"]}, {"role": "member"}, {"user_id": user["id"], "role": "owner"},
                     {"user_id": user["id"], "role": "staff"}, {"user_id": 5, "role": "member"}):
            self.err(call("POST", teams_path(org, "/%s/members" % team["id"]), otok, body), 400, "validation_error")
        self.ok(join(otok, org, team["id"], user["id"], "member"), 201)
        self.err(join(otok, org, team["id"], user["id"], "member"), 409, "already_member")
        self.err(join(otok, org, team["id"], user["id"], "lead"), 409, "already_member")  # whatever the role
        self.err(join(otok, org, team["id"], user["id"], "boss"), 400, "validation_error")  # 400 before 409
        # several teams, one role in each
        second = make_team(otok, org, "Second")
        self.ok(join(otok, org, second["id"], user["id"], "lead"), 201)
        self.assertEqual(items_of(call("GET", teams_path(org, "/%s/members" % team["id"]), otok))[0]["role"], "member")
        self.assertEqual(items_of(call("GET", teams_path(org, "/%s/members" % second["id"]), otok))[0]["role"], "lead")
        # an owner can belong to a team
        owner_id = call("GET", "/api/me", otok).json["user"]["id"]
        self.ok(join(otok, org, team["id"], owner_id, "member"), 201)

    def test_remove_rules(self):
        _, otok = register()
        org = make_org(otok)
        team = make_team(otok, org, "T")
        user, _ = staff(otok, org)
        path = teams_path(org, "/%s/members/%s" % (team["id"], user["id"]))
        self.err(call("DELETE", path, otok), 404, "not_found")  # not in it
        self.ok(join(otok, org, team["id"], user["id"]), 201)
        r = call("DELETE", path, otok)
        self.assertEqual((r.status, r.raw), (204, b""))
        self.err(call("DELETE", path, otok), 404, "not_found")
        self.assertEqual(items_of(call("GET", teams_path(org, "/%s/members" % team["id"]), otok)), [])

    def test_what_a_lead_can_and_cannot_do(self):
        t = Tree()
        org = t.org
        members = lambda team: teams_path(org, "/%s/members" % team["id"])
        # a lead can add a user who is already in a team of the lead's subtree, as member or lead
        self.ok(join(t.lead_tor_tok, org, t.sports["id"], t.mem_mus["id"], "member"), 201)   # Music member into Sports
        self.ok(join(t.lead_tor_tok, org, t.toronto["id"], t.mem_spo["id"], "lead"), 201)    # Sports member up into Toronto, as lead
        # ... but not a user in no team (their first team), and not a user whose only teams are outside the subtree
        self.err(join(t.lead_tor_tok, org, t.music["id"], t.free["id"]), 403, "forbidden")
        mtl_user, _ = staff(t.otok, org)
        self.ok(join(t.otok, org, t.montreal["id"], mtl_user["id"]), 201)
        self.err(join(t.lead_tor_tok, org, t.music["id"], mtl_user["id"]), 403, "forbidden")
        # the subtree is the lead's own: Music's lead cannot add someone who is only in Sports
        only_sports, _ = staff(t.otok, org)
        self.ok(join(t.otok, org, t.sports["id"], only_sports["id"]), 201)
        self.err(join(t.lead_mus_tok, org, t.music["id"], only_sports["id"]), 403, "forbidden")
        # not upward, not sideways, not another tree
        self.err(join(t.lead_mus_tok, org, t.toronto["id"], t.mem_mus["id"]), 403, "forbidden")
        self.err(join(t.lead_mus_tok, org, t.sports["id"], t.mem_mus["id"]), 403, "forbidden")
        self.err(join(t.lead_tor_tok, org, t.montreal["id"], t.mem_mus["id"]), 403, "forbidden")
        # members and staff in no team cannot manage a team
        self.err(join(t.mem_mus_tok, org, t.music["id"], t.lead_tor["id"]), 403, "forbidden")
        self.err(join(t.free_tok, org, t.music["id"], t.mem_spo["id"]), 403, "forbidden")
        self.err(call("DELETE", members(t.music) + "/" + t.lead_mus["id"], t.mem_mus_tok), 403, "forbidden")
        self.err(call("DELETE", members(t.music) + "/" + t.lead_mus["id"], t.free_tok), 403, "forbidden")
        # 404 before 403: the user is not in the org at all, or the team is not this org's
        outsider, _ = register()
        self.err(join(t.lead_tor_tok, org, t.music["id"], outsider["id"]), 404, "not_found")
        self.err(join(t.mem_mus_tok, org, "team_nope", t.mem_spo["id"]), 404, "not_found")
        # removing: fine while the user keeps another team; 403 when it would be their last team
        r = call("DELETE", members(t.sports) + "/" + t.mem_mus["id"], t.lead_tor_tok)   # mem_mus is in Music and Sports
        self.assertEqual(r.status, 204, r)
        self.err(call("DELETE", members(t.music) + "/" + t.mem_mus["id"], t.lead_tor_tok), 403, "forbidden")   # the last one
        self.err(call("DELETE", members(t.music) + "/" + t.lead_mus["id"], t.lead_mus_tok), 403, "forbidden")  # a lead removing themselves
        self.err(call("DELETE", members(t.toronto) + "/" + t.lead_tor["id"], t.lead_tor_tok), 403, "forbidden")
        self.err(call("DELETE", members(t.music) + "/" + t.free["id"], t.lead_tor_tok), 404, "not_found")      # not in it
        # a lead can remove another lead inside the subtree when it is not that user's last team
        self.ok(join(t.lead_tor_tok, org, t.sports["id"], t.lead_mus["id"], "lead"), 201)
        r = call("DELETE", members(t.sports) + "/" + t.lead_mus["id"], t.lead_tor_tok)
        self.assertEqual(r.status, 204, r)
        # the owner can do both things a lead cannot
        self.ok(join(t.otok, org, t.music["id"], t.free["id"]), 201)                     # a first team
        r = call("DELETE", members(t.music) + "/" + t.mem_mus["id"], t.otok)            # a last team
        self.assertEqual(r.status, 204, r)

    def test_leaving_the_last_team_restores_full_access(self):
        t = Tree()
        self.err(call("GET", t.ev(t.e_mtl), t.mem_mus_tok), 404, "not_found")
        r = call("DELETE", teams_path(t.org, "/%s/members/%s" % (t.music["id"], t.mem_mus["id"])), t.otok)
        self.assertEqual(r.status, 204, r)
        for e in t.all.values():
            self.assertEqual(call("GET", t.ev(e), t.mem_mus_tok).status, 200)
        self.assertEqual(len(items_of(call("GET", "/api/orgs/%s/events" % t.org["id"], t.mem_mus_tok))), 5)

    def test_leaving_the_org_leaves_every_team(self):
        t = Tree()
        self.ok(join(t.otok, t.org, t.sports["id"], t.mem_mus["id"]), 201)
        r = call("DELETE", "/api/orgs/%s/members/%s" % (t.org["id"], t.mem_mus["id"]), t.otok)
        self.assertEqual(r.status, 204, r)
        for team in (t.music, t.sports):
            ids = [m["user"]["id"] for m in items_of(call("GET", teams_path(t.org, "/%s/members" % team["id"]), t.otok))]
            self.assertNotIn(t.mem_mus["id"], ids)
        self.err(call("GET", t.ev(t.e_mus), t.mem_mus_tok), 404, "not_found")  # no longer in the org at all
        # back in the org as plain staff: in no team, so rule 3 applies
        mail = call("GET", "/api/me", t.mem_mus_tok).json["user"]["email"]
        add_member(t.otok, t.org["id"], mail, "staff")
        self.assertEqual(call("GET", t.ev(t.e_mtl), t.mem_mus_tok).status, 200)
        self.err(join(t.lead_tor_tok, t.org, t.music["id"], t.mem_mus["id"]), 403, "forbidden")  # a first team again: owner only

    def test_first_and_last_team_rule_under_a_race(self):
        """A user in two teams of one subtree; two leads each remove them from one team at the same moment.
        Only an owner may remove a user from their last team, so at most one of the two can succeed."""
        _, otok = register()
        org = make_org(otok)
        root = make_team(otok, org, "Root")
        a = make_team(otok, org, "A", root["id"])
        b = make_team(otok, org, "B", root["id"])
        lead, ltok = staff(otok, org)
        self.ok(join(otok, org, root["id"], lead["id"], "lead"), 201)
        for _ in range(6):
            user, _ = staff(otok, org)
            self.ok(join(otok, org, a["id"], user["id"]), 201)
            self.ok(join(otok, org, b["id"], user["id"]), 201)
            res = []
            start = threading.Event()

            def remove(team):
                start.wait()
                res.append(call("DELETE", teams_path(org, "/%s/members/%s" % (team["id"], user["id"])), ltok).status)

            ts = [threading.Thread(target=remove, args=(x,)) for x in (a, b)]
            [x.start() for x in ts]
            start.set()
            [x.join() for x in ts]
            self.assertEqual(sorted(res), [204, 403], res)


ROUTES_INSIDE_AN_EVENT = [
    ("GET", "", None), ("PATCH", "", {"title": "Changed"}), ("POST", "/publish", None),
    ("POST", "/ticket-types", {"name": "New", "price_cents": 100, "quantity": 5}),
    ("PATCH", "/ticket-types/{tt}", {"name": "Renamed"}),
    ("POST", "/check-in", {"code": "{code}"}),
    ("GET", "/attendees", None), ("GET", "/attendees.csv", None),
]


class Visibility(Case):
    @classmethod
    def setUpClass(cls):
        cls.t = Tree()

    def sees(self, tok):
        """The set of event keys this token gets 200 for on the org event route."""
        t = self.t
        return {k for k, e in t.all.items() if call("GET", t.ev(e), tok).status == 200}

    def test_who_covers_what(self):
        t = self.t
        self.assertEqual(self.sees(t.otok), {"none", "tor", "mus", "spo", "mtl"})         # rule 2
        self.assertEqual(self.sees(t.free_tok), {"none", "tor", "mus", "spo", "mtl"})     # rule 3
        self.assertEqual(self.sees(t.lead_tor_tok), {"none", "tor", "mus", "spo"})        # the subtree, never sideways
        self.assertEqual(self.sees(t.lead_mus_tok), {"none", "mus"})                      # never up
        self.assertEqual(self.sees(t.mem_mus_tok), {"none", "mus"})                       # rule 6
        self.assertEqual(self.sees(t.mem_spo_tok), {"none", "spo"})                       # rule 7

    def test_owner_in_a_team_keeps_everything(self):
        t = Tree()
        self.ok(join(t.otok, t.org, t.music["id"], t.owner["id"], "member"), 201)
        for e in t.all.values():
            self.assertEqual(call("GET", t.ev(e), t.otok).status, 200)
        self.assertEqual(len(items_of(call("GET", "/api/orgs/%s/events" % t.org["id"], t.otok))), 5)
        self.assertEqual(call("GET", "/api/orgs/%s/ledger" % t.org["id"], t.otok).json["summary"]["gross_cents"], 3100)
        self.assertEqual(call("POST", teams_path(t.org), t.otok, {"name": "Another root"}).status, 201)

    def test_event_objects_carry_team_id(self):
        t = self.t
        self.assertIn("team_id", t.e_none["event"])
        self.assertIsNone(t.e_none["event"]["team_id"])
        self.assertEqual(t.e_mus["event"]["team_id"], t.music["id"])
        self.assertEqual(call("GET", t.ev(t.e_mus), t.otok).json["event"]["team_id"], t.music["id"])
        listed = {e["id"]: e for e in items_of(call("GET", "/api/orgs/%s/events" % t.org["id"], t.otok))}
        self.assertEqual(listed[t.e_tor["event"]["id"]]["team_id"], t.toronto["id"])
        self.assertIsNone(listed[t.e_none["event"]["id"]]["team_id"])
        pub = call("GET", "/api/events/" + t.e_mus["event"]["id"]).json["event"]
        self.assertEqual(pub["team_id"], t.music["id"])  # "returned on every event object"

    def test_hidden_events_are_404_on_every_route_inside_them(self):
        t = self.t
        for hidden_key in ("tor", "spo", "mtl"):
            e = t.all[hidden_key]
            for method, tail, body in ROUTES_INSIDE_AN_EVENT:
                tail = tail.replace("{tt}", e["tt"]["id"])
                if body and "code" in body:
                    body = {"code": e["tickets"][0]["code"]}
                r = call(method, t.ev(e, tail), t.mem_mus_tok, body)
                self.err(r, 404, "not_found")
            png = bytes.fromhex("89504e470d0a1a0a0000000d49484452000000010000000108060000001f15c489")
            raw, h = multipart("file", "c.png", png, "image/png")
            self.err(call("PUT", t.ev(e, "/cover"), t.mem_mus_tok, raw=raw, headers=h), 404, "not_found")
            raw, h = multipart("file", "a.csv", b"email,name,ticket_type\nx@example.com,X,General\n", "text/csv")
            self.err(call("POST", t.ev(e, "/attendees/import"), t.mem_mus_tok, raw=raw, headers=h), 404, "not_found")
            # the order of someone else, for an event I cannot see
            self.err(call("GET", "/api/orders/" + e["order"]["id"], t.mem_mus_tok), 404, "not_found")
            self.err(call("POST", "/api/orders/%s/pay" % e["order"]["id"], t.mem_mus_tok, {"card_number": GOOD_CARD}), 404, "not_found")
            self.err(call("POST", "/api/orders/%s/cancel" % e["order"]["id"], t.mem_mus_tok), 404, "not_found")
            # nothing changed
            after = call("GET", t.ev(e), t.otok).json
            self.assertEqual(after["event"]["title"], "Show")
            self.assertEqual(len(after["ticket_types"]), 1)
            self.assertEqual(after["ticket_types"][0]["name"], "General")
            self.assertIsNone(after["event"]["cover_url"])
            att = items_of(call("GET", t.ev(e, "/attendees"), t.otok))
            self.assertEqual([a["status"] for a in att], ["valid"])

    def test_covered_events_work_as_before(self):
        t = Tree()
        e = t.e_mus
        tok = t.mem_mus_tok
        self.assertEqual(call("PATCH", t.ev(e), tok, {"description": "by a team member"}).status, 200)
        self.assertEqual(call("POST", t.ev(e, "/ticket-types"), tok, {"name": "VIP", "price_cents": 5000, "quantity": 5}).status, 201)
        self.assertEqual(len(items_of(call("GET", t.ev(e, "/attendees"), tok))), 1)
        self.assertEqual(call("GET", t.ev(e, "/attendees.csv"), tok).status, 200)
        self.assertEqual(call("GET", "/api/orders/" + e["order"]["id"], tok).status, 200)
        self.assertEqual(call("POST", t.ev(e, "/check-in"), tok, {"code": e["tickets"][0]["code"]}).status, 200)
        # an order that isn't theirs, for an event they can see: 403, as in the base spec
        self.err(call("POST", "/api/orders/%s/cancel" % e["order"]["id"], tok), 403, "forbidden")
        # the event with no team is covered by everyone
        self.assertEqual(call("PATCH", t.ev(t.e_none), tok, {"description": "no team"}).status, 200)
        self.assertEqual(call("GET", "/api/orders/" + t.e_none["order"]["id"], tok).status, 200)
        # team staff still cannot do owner-only things on events they cover
        self.err(call("POST", t.ev(e, "/cancel"), tok), 403, "forbidden")
        self.err(call("POST", t.ev(t.e_tor, "/cancel"), tok), 404, "not_found")
        self.err(call("POST", t.ev(e, "/cancel"), t.lead_mus_tok), 403, "forbidden")  # leads don't gain event cancel

    def test_lists_are_filtered(self):
        t = self.t
        ids = lambda keys: sorted(t.all[k]["event"]["id"] for k in keys)
        orders = lambda keys: sorted(t.all[k]["order"]["id"] for k in keys)
        cases = ((t.otok, "none tor mus spo mtl"), (t.free_tok, "none tor mus spo mtl"), (t.lead_tor_tok, "none tor mus spo"),
                 (t.lead_mus_tok, "none mus"), (t.mem_mus_tok, "none mus"), (t.mem_spo_tok, "none spo"))
        for tok, keys in cases:
            keys = keys.split()
            got = items_of(call("GET", "/api/orgs/%s/events" % t.org["id"], tok))
            self.assertEqual(sorted(e["id"] for e in got), ids(keys))
            got = items_of(call("GET", "/api/orgs/%s/orders" % t.org["id"], tok))
            self.assertEqual(sorted(o["id"] for o in got), orders(keys))
        # paging a filtered list never leaks a hidden row and never comes up short
        page = call("GET", "/api/orgs/%s/events?limit=1" % t.org["id"], t.mem_mus_tok).json
        seen = [e["id"] for e in page["items"]]
        while page["next_cursor"]:
            page = call("GET", "/api/orgs/%s/events?limit=1&cursor=%s" % (t.org["id"], page["next_cursor"]), t.mem_mus_tok).json
            seen += [e["id"] for e in page["items"]]
        self.assertEqual(sorted(seen), ids(["none", "mus"]))

    def test_public_routes_and_buyers_are_untouched(self):
        t = self.t
        for e in t.all.values():
            self.assertEqual(call("GET", "/api/events/" + e["event"]["id"]).status, 200)
            self.assertEqual(call("GET", "/api/events/" + e["event"]["id"], t.mem_mus_tok).status, 200)
        pub = items_of(call("GET", "/api/events?org=%s" % t.org["slug"]))
        self.assertEqual(len(pub), 5)
        # the buyer is not an org member: their own orders and tickets are theirs
        self.assertEqual(len(items_of(call("GET", "/api/me/orders", t.btok))), 5)
        self.assertEqual(len(items_of(call("GET", "/api/me/tickets", t.btok))), 5)
        for e in t.all.values():
            self.assertEqual(call("GET", "/api/orders/" + e["order"]["id"], t.btok).status, 200)

    def test_team_staff_buying_into_an_event_they_cannot_see(self):
        t = Tree()
        e = t.e_mtl
        tok = t.mem_mus_tok
        r = order(tok, e["event"]["id"], [{"ticket_type_id": e["tt"]["id"], "quantity": 1}])
        self.assertEqual(r.status, 201, r)
        oid = r.json["order"]["id"]
        self.assertEqual(call("GET", "/api/orders/" + oid, tok).status, 200)   # their own order
        p = call("POST", "/api/orders/%s/pay" % oid, tok, {"card_number": GOOD_CARD})
        self.assertEqual(p.status, 200, p)
        self.assertIn(oid, [o["id"] for o in items_of(call("GET", "/api/me/orders", tok))])
        self.assertEqual(len(items_of(call("GET", "/api/me/tickets", tok))), 1)
        # still not visible to them as staff: the org's lists and the event stay hidden
        self.assertNotIn(oid, [o["id"] for o in items_of(call("GET", "/api/orgs/%s/orders" % t.org["id"], tok))])
        self.err(call("GET", t.ev(e), tok), 404, "not_found")
        self.err(call("GET", "/api/orders/" + e["order"]["id"], tok), 404, "not_found")  # someone else's order there
        r2 = order(tok, e["event"]["id"], [{"ticket_type_id": e["tt"]["id"], "quantity": 1}])
        self.assertEqual(call("POST", "/api/orders/%s/cancel" % r2.json["order"]["id"], tok).status, 200)


class EventTeam(Case):
    def test_team_id_must_be_a_team_of_this_org(self):
        t = Tree()
        _, otok2 = register()
        org2 = make_org(otok2)
        foreign = make_team(otok2, org2, "Theirs")
        body = {"title": "X", "description": "d", "timezone": "America/Toronto", "starts_at_local": "2027-06-01T19:00", "ends_at_local": "2027-06-01T22:00"}
        for bad in ("team_nope", foreign["id"]):
            for tok in (t.otok, t.free_tok, t.mem_mus_tok):
                self.err(call("POST", "/api/orgs/%s/events" % t.org["id"], tok, dict(body, team_id=bad)), 404, "not_found")
            self.err(call("PATCH", t.ev(t.e_mus), t.otok, {"team_id": bad}), 404, "not_found")
        self.err(call("POST", "/api/orgs/%s/events" % t.org["id"], t.otok, dict(body, team_id=5)), 400, "validation_error")
        self.assertEqual(call("GET", t.ev(t.e_mus), t.otok).json["event"]["team_id"], t.music["id"])

    def test_create_with_a_team(self):
        t = Tree()
        body = {"title": "X", "description": "d", "timezone": "America/Toronto", "starts_at_local": "2027-06-01T19:00", "ends_at_local": "2027-06-01T22:00"}
        post = lambda tok, team: call("POST", "/api/orgs/%s/events" % t.org["id"], tok, dict(body, team_id=team) if team != "omit" else body)
        # staff in teams: no team, or any team whose events they would cover
        r = post(t.mem_mus_tok, "omit")
        self.assertEqual(r.status, 201, r)
        self.assertIsNone(r.json["event"]["team_id"])
        self.assertIsNone(self.ok(post(t.mem_mus_tok, None), 201)["event"]["team_id"])
        self.assertEqual(self.ok(post(t.mem_mus_tok, t.music["id"]), 201)["event"]["team_id"], t.music["id"])
        self.assertEqual(self.ok(post(t.lead_tor_tok, t.sports["id"]), 201)["event"]["team_id"], t.sports["id"])
        for tok, team in ((t.mem_mus_tok, t.toronto), (t.mem_mus_tok, t.sports), (t.mem_mus_tok, t.montreal), (t.lead_tor_tok, t.montreal), (t.lead_mus_tok, t.toronto)):
            self.err(post(tok, team["id"]), 403, "forbidden")  # D13
        # staff in no team, and owners: any team of the org
        for team in (t.toronto, t.music, t.montreal):
            self.assertEqual(self.ok(post(t.free_tok, team["id"]), 201)["event"]["team_id"], team["id"])
        self.assertEqual(self.ok(post(t.otok, t.montreal["id"]), 201)["event"]["team_id"], t.montreal["id"])

    def test_moving_an_event(self):
        t = Tree()
        move = lambda tok, e, team: call("PATCH", t.ev(e), tok, {"team_id": team})
        # leading the current team AND the new team
        r = move(t.lead_tor_tok, t.e_mus, t.sports["id"])
        self.assertEqual(r.status, 200, r)
        self.assertEqual(r.json["event"]["team_id"], t.sports["id"])
        self.assertEqual(move(t.lead_tor_tok, t.e_mus, t.music["id"]).status, 200)
        self.assertEqual(move(t.lead_tor_tok, t.e_tor, t.music["id"]).status, 200)   # down the tree
        self.assertEqual(move(t.lead_tor_tok, t.e_tor, t.toronto["id"]).status, 200)
        # leads can't move an event to no team
        self.err(move(t.lead_tor_tok, t.e_mus, None), 403, "forbidden")
        # leading only one side
        self.err(move(t.lead_mus_tok, t.e_mus, t.toronto["id"]), 403, "forbidden")
        self.err(move(t.lead_mus_tok, t.e_mus, t.sports["id"]), 403, "forbidden")
        self.err(move(t.lead_tor_tok, t.e_mus, t.montreal["id"]), 403, "forbidden")
        # nobody leads an event with no team: only the owner can give it one (D14)
        self.err(move(t.lead_tor_tok, t.e_none, t.toronto["id"]), 403, "forbidden")
        # members, and staff in no team, can see the event but cannot move it
        self.err(move(t.mem_mus_tok, t.e_mus, None), 403, "forbidden")
        self.err(move(t.mem_mus_tok, t.e_none, t.music["id"]), 403, "forbidden")
        self.err(move(t.free_tok, t.e_mus, t.sports["id"]), 403, "forbidden")
        self.err(move(t.free_tok, t.e_mus, None), 403, "forbidden")
        # an event they can't see is 404, whatever they ask
        self.err(move(t.lead_mus_tok, t.e_tor, t.music["id"]), 404, "not_found")
        self.err(move(t.mem_mus_tok, t.e_mtl, t.music["id"]), 404, "not_found")
        # nothing moved in any refusal
        self.assertEqual(call("GET", t.ev(t.e_mus), t.otok).json["event"]["team_id"], t.music["id"])
        self.assertIsNone(call("GET", t.ev(t.e_none), t.otok).json["event"]["team_id"])
        # other fields are still editable by team staff, and a PATCH without team_id keeps the team
        r = call("PATCH", t.ev(t.e_mus), t.mem_mus_tok, {"title": "Still Music"})
        self.assertEqual((r.status, r.json["event"]["team_id"]), (200, t.music["id"]))
        # the owner moves anything anywhere, and to no team
        self.assertEqual(move(t.otok, t.e_mus, t.montreal["id"]).json["event"]["team_id"], t.montreal["id"])
        self.err(call("GET", t.ev(t.e_mus), t.mem_mus_tok), 404, "not_found")   # it left their subtree
        r = move(t.otok, t.e_mus, None)
        self.assertEqual(r.status, 200, r)
        self.assertIsNone(r.json["event"]["team_id"])
        self.assertEqual(call("GET", t.ev(t.e_mus), t.mem_mus_tok).status, 200)  # no team: covered by everyone
        self.assertEqual(move(t.otok, t.e_none, t.music["id"]).status, 200)

    def test_delete_team_racing_an_event_created_into_it(self):
        _, otok = register()
        org = make_org(otok)
        body = {"title": "X", "description": "d", "timezone": "America/Toronto", "starts_at_local": "2027-06-01T19:00", "ends_at_local": "2027-06-01T22:00"}
        for _ in range(8):
            team = make_team(otok, org, "Racy")
            res = {}
            start = threading.Event()

            def create():
                start.wait()
                res["create"] = call("POST", "/api/orgs/%s/events" % org["id"], otok, dict(body, team_id=team["id"]))

            def delete():
                start.wait()
                res["delete"] = call("DELETE", teams_path(org, "/" + team["id"]), otok)

            ts = [threading.Thread(target=create), threading.Thread(target=delete)]
            [x.start() for x in ts]
            start.set()
            [x.join() for x in ts]
            c, d = res["create"].status, res["delete"].status
            self.assertIn((c, d), ((201, 409), (404, 204)), (res["create"], res["delete"]))
            if c == 201:  # the event must not point at a team that is gone
                self.assertIn(team["id"], [x["id"] for x in items_of(call("GET", teams_path(org, "?limit=100"), otok))])


class Leads(Case):
    @classmethod
    def setUpClass(cls):
        cls.t = Tree()

    def refund(self, tok, e):
        t = self.t
        return call("POST", "/api/orgs/%s/orders/%s/refunds" % (t.org["id"], e["order"]["id"]), tok,
                    {"ticket_ids": [e["tickets"][0]["id"]]}, {"Idempotency-Key": str(uuid.uuid4())})

    def test_ledger_is_the_events_they_lead(self):
        t = self.t
        path = "/api/orgs/%s/ledger" % t.org["id"]
        own = call("GET", path, t.otok).json
        self.assertEqual(own["summary"]["gross_cents"], 100 + 200 + 400 + 800 + 1600)
        led = call("GET", path, t.lead_tor_tok)
        self.assertEqual(led.status, 200, led)
        self.assertEqual(sorted(x["order_id"] for x in led.json["items"]), sorted(e["order"]["id"] for e in (t.e_tor, t.e_mus, t.e_spo)))
        self.assertEqual(three(led.json["summary"]), {"gross_cents": 1400, "refunded_cents": 0, "net_cents": 1400})
        led = call("GET", path, t.lead_mus_tok).json
        self.assertEqual([x["order_id"] for x in led["items"]], [t.e_mus["order"]["id"]])   # not the no-team event: nobody leads it
        self.assertEqual(three(led["summary"]), {"gross_cents": 400, "refunded_cents": 0, "net_cents": 400})
        for tok in (t.mem_mus_tok, t.mem_spo_tok, t.free_tok):
            self.err(call("GET", path, tok), 403, "forbidden")

    def test_refunds_only_where_they_lead(self):
        t = Tree()
        self.t = t
        self.err(self.refund(t.mem_mus_tok, t.e_mus), 403, "forbidden")     # a member is not a lead
        self.err(self.refund(t.free_tok, t.e_mus), 403, "forbidden")        # staff in no team: as before
        self.err(self.refund(t.lead_mus_tok, t.e_none), 403, "forbidden")   # covers it, nobody leads it (D15)
        self.err(self.refund(t.lead_mus_tok, t.e_tor), 404, "not_found")    # can't see it
        self.err(self.refund(t.lead_tor_tok, t.e_mtl), 404, "not_found")
        self.assertEqual(call("GET", "/api/orgs/%s/ledger" % t.org["id"], t.otok).json["summary"]["refunded_cents"], 0)
        r = self.refund(t.lead_mus_tok, t.e_mus)
        self.assertEqual(r.status, 201, r)
        r = self.refund(t.lead_tor_tok, t.e_spo)                             # down the tree
        self.assertEqual(r.status, 201, r)
        self.assertEqual(call("GET", "/api/orders/" + t.e_mus["order"]["id"], t.btok).json["order"]["status"], "refunded")
        led = call("GET", "/api/orgs/%s/ledger" % t.org["id"], t.lead_mus_tok).json
        self.assertEqual(three(led["summary"]), {"gross_cents": 400, "refunded_cents": 400, "net_cents": 0})
        self.assertEqual(sorted(x["type"] for x in led["items"]), ["payment", "refund"])
        self.assertEqual(three(call("GET", "/api/orgs/%s/ledger" % t.org["id"], t.otok).json["summary"]), {"gross_cents": 3100, "refunded_cents": 1200, "net_cents": 1900})

    def test_webhooks_belong_to_the_lead(self):
        t = Tree()
        hooks = "/api/orgs/%s/webhooks" % t.org["id"]
        body = {"url": "https://93.184.216.34/hook", "events": ["order.paid"]}
        mine = call("POST", hooks, t.lead_mus_tok, body)
        self.assertEqual(mine.status, 201, mine)
        self.assertIsInstance(mine.json["secret"], str)
        owners = self.ok(call("POST", hooks, t.otok, body), 201)
        other = self.ok(call("POST", hooks, t.lead_tor_tok, body), 201)
        for tok in (t.mem_mus_tok, t.free_tok):
            self.err(call("POST", hooks, tok, body), 403, "forbidden")
            self.err(call("GET", hooks, tok), 403, "forbidden")
        self.assertEqual([w["id"] for w in items_of(call("GET", hooks, t.lead_mus_tok))], [mine.json["webhook"]["id"]])
        self.assertEqual([w["id"] for w in items_of(call("GET", hooks, t.lead_tor_tok))], [other["webhook"]["id"]])
        self.assertIn(owners["webhook"]["id"], [w["id"] for w in items_of(call("GET", hooks, t.otok))])
        self.assertNotIn("secret", call("GET", hooks, t.lead_mus_tok).raw.decode())
        # a lead cannot see, read the deliveries of, or delete anyone else's
        for wid in (owners["webhook"]["id"], other["webhook"]["id"]):
            self.err(call("GET", hooks + "/%s/deliveries" % wid, t.lead_mus_tok), 404, "not_found")
            self.err(call("DELETE", hooks + "/" + wid, t.lead_mus_tok), 404, "not_found")
        self.assertEqual(call("GET", hooks + "/%s/deliveries" % mine.json["webhook"]["id"], t.lead_mus_tok).status, 200)
        self.assertEqual(call("DELETE", hooks + "/" + mine.json["webhook"]["id"], t.lead_mus_tok).status, 204)
        self.assertEqual(items_of(call("GET", hooks, t.lead_mus_tok)), [])
        self.assertIn(owners["webhook"]["id"], [w["id"] for w in items_of(call("GET", hooks, t.otok))])
        self.assertEqual(call("DELETE", hooks + "/" + owners["webhook"]["id"], t.otok).status, 204)

    def test_a_former_lead_loses_the_lead_routes(self):
        t = Tree()
        hooks = "/api/orgs/%s/webhooks" % t.org["id"]
        self.ok(call("POST", hooks, t.lead_mus_tok, {"url": "https://93.184.216.34/hook", "events": ["order.paid"]}), 201)
        r = call("DELETE", teams_path(t.org, "/%s/members/%s" % (t.music["id"], t.lead_mus["id"])), t.otok)
        self.assertEqual(r.status, 204, r)
        # in no team now: full event access as plain staff (rule 3), and no lead powers (D16)
        self.assertEqual(call("GET", t.ev(t.e_mtl), t.lead_mus_tok).status, 200)
        self.err(call("GET", "/api/orgs/%s/ledger" % t.org["id"], t.lead_mus_tok), 403, "forbidden")
        self.err(call("GET", hooks, t.lead_mus_tok), 403, "forbidden")
        self.err(call("POST", "/api/orgs/%s/orders/%s/refunds" % (t.org["id"], t.e_mus["order"]["id"]), t.lead_mus_tok,
                      {"ticket_ids": [t.e_mus["tickets"][0]["id"]]}, {"Idempotency-Key": str(uuid.uuid4())}), 403, "forbidden")
        # a lead again: the webhook they kept is theirs again
        self.ok(join(t.otok, t.org, t.music["id"], t.lead_mus["id"], "lead"), 201)
        self.assertEqual(len(items_of(call("GET", hooks, t.lead_mus_tok))), 1)

    def test_a_member_who_is_lead_elsewhere(self):
        """One role in each team: lead of Sports, member of Music. Leads Sports only, covers both."""
        t = Tree()
        user, tok = staff(t.otok, t.org)
        self.ok(join(t.otok, t.org, t.sports["id"], user["id"], "lead"), 201)
        self.ok(join(t.otok, t.org, t.music["id"], user["id"], "member"), 201)
        self.assertEqual(call("GET", t.ev(t.e_mus), tok).status, 200)
        self.assertEqual(call("GET", t.ev(t.e_spo), tok).status, 200)
        self.err(call("GET", t.ev(t.e_tor), tok), 404, "not_found")
        led = call("GET", "/api/orgs/%s/ledger" % t.org["id"], tok).json
        self.assertEqual([x["order_id"] for x in led["items"]], [t.e_spo["order"]["id"]])
        self.err(call("POST", "/api/orgs/%s/orders/%s/refunds" % (t.org["id"], t.e_mus["order"]["id"]), tok,
                      {"ticket_ids": [t.e_mus["tickets"][0]["id"]]}, {"Idempotency-Key": str(uuid.uuid4())}), 403, "forbidden")
        self.err(call("PATCH", t.ev(t.e_spo), tok, {"team_id": t.music["id"]}), 403, "forbidden")  # leads only one side


if __name__ == "__main__":
    unittest.main()

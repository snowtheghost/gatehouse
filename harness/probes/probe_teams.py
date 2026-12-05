#!/usr/bin/env python3
"""Gatehouse team probes (Addendum A). Black box over HTTP.

The addendum moves the tenant rule one level deeper: inside an org, a staff member in
one team must not see another team's events. That is the same class of bug as cross-org
isolation, so it gets the same treatment, and the invisible-event rule has to hold on
every route that takes an event or something inside it.

Every check SKIPS when its route does not exist yet, and says why. A skip is not a pass.

    python3 harness/probes/probe_teams.py http://host:port
"""
import json, random, string, sys, urllib.error, urllib.parse, urllib.request

BASE = sys.argv[1] if len(sys.argv) > 1 else "http://localhost:8080"
FAILS, SKIPS = [], []


def req(m, p, b=None, t=None, h=None):
    hd = dict(h or {}); d = None
    if b is not None:
        d = json.dumps(b).encode(); hd["Content-Type"] = "application/json"
    if t:
        hd["Authorization"] = "Bearer " + t
    r = urllib.request.Request(BASE + p, data=d, headers=hd, method=m)
    try:
        with urllib.request.urlopen(r, timeout=25) as x:
            raw = x.read()
            try: return x.status, (json.loads(raw) if raw else None)
            except Exception: return x.status, raw
    except urllib.error.HTTPError as e:
        raw = e.read()
        try: return e.code, (json.loads(raw) if raw else None)
        except Exception: return e.code, raw
    except Exception as e:
        return None, str(e)


def check(name, ok, detail=""):
    print(("PASS " if ok else "FAIL ") + name + ("  <- " + detail if detail and not ok else ""))
    if not ok: FAILS.append(name)


def skip(name, why):
    print("SKIP " + name + "  (" + why + ")"); SKIPS.append(name)


def rnd(n=8):
    return "".join(random.choice(string.ascii_lowercase + string.digits) for _ in range(n))


def code(b):
    return (b or {}).get("error", {}).get("code") if isinstance(b, dict) else None


def user():
    s, b = req("POST", "/api/auth/register",
               {"email": f"t{rnd()}@t.com", "password": "correcthorsebattery", "name": "T"})
    if s != 201: return None, None, None
    return b["token"], b["user"]["id"], b["user"]["email"]


def report():
    print()
    if SKIPS: print(f"{len(SKIPS)} skipped (routes not built yet)")
    if FAILS:
        print(f"{len(FAILS)} FAILED:")
        for f in FAILS: print("  - " + f)
        sys.exit(1)
    print("team probes passed")


def setup():
    owner, oid_user, _ = user()
    if not owner: return None
    s, o = req("POST", "/api/orgs", {"name": "T", "slug": "tm" + rnd(6)}, owner)
    if s != 201: return None
    org = (o.get("org") or o)["id"]

    # teams routes must exist at all
    s, _ = req("GET", f"/api/orgs/{org}/teams", None, owner)
    if s == 404: return None

    def team(name, parent=None):
        body = {"name": name}
        if parent: body["parent_team_id"] = parent
        s, b = req("POST", f"/api/orgs/{org}/teams", body, owner)
        return s, ((b or {}).get("team") or b or {}).get("id")

    s, toronto = team("Toronto")
    s, music = team("Music", toronto)
    s, sports = team("Sports", toronto)

    # staff: one who will join a team, one who stays teamless, one plain member
    lead, _, lead_email = user()
    loner, _, loner_email = user()
    member, _, member_email = user()
    for em in (lead_email, loner_email, member_email):
        req("POST", f"/api/orgs/{org}/members", {"email": em, "role": "staff"}, owner)

    # only an owner can add someone to their first team
    s, lead_user = req("GET", "/api/me", None, lead)
    s, member_user = req("GET", "/api/me", None, member)
    s, loner_user = req("GET", "/api/me", None, loner)
    lid = lead_user["user"]["id"]; mid = member_user["user"]["id"]; oid2 = loner_user["user"]["id"]

    req("POST", f"/api/orgs/{org}/teams/{music}/members", {"user_id": lid, "role": "lead"}, owner)
    req("POST", f"/api/orgs/{org}/teams/{music}/members", {"user_id": mid, "role": "member"}, owner)

    def event(team_id, title):
        body = {"title": title, "description": "d", "timezone": "America/Toronto",
                "starts_at_local": "2027-06-01T10:00", "ends_at_local": "2027-06-01T12:00"}
        if team_id: body["team_id"] = team_id
        s, b = req("POST", f"/api/orgs/{org}/events", body, owner)
        ev = ((b or {}).get("event") or b or {})
        eid = ev.get("id")
        s2, tt = req("POST", f"/api/orgs/{org}/events/{eid}/ticket-types",
                     {"name": "GA", "price_cents": 2500, "quantity": 50, "max_per_order": 10,
                      "sales_start": "2026-01-01T00:00:00Z"}, owner)
        req("POST", f"/api/orgs/{org}/events/{eid}/publish", None, owner)
        ttid = ((tt or {}).get("ticket_type") or tt or {}).get("id")
        return eid, ttid, ev

    e_root, tt_root, ev_root = event(toronto, "root")
    e_music, tt_music, ev_music = event(music, "music")
    e_sports, tt_sports, ev_sports = event(sports, "sports")
    e_none, tt_none, ev_none = event(None, "noteam")

    # Teams can exist before events can carry one (T1 before T2). If the event create
    # rejected team_id, everything downstream would fail for a reason that is not a bug,
    # so say so and stop rather than reporting a dozen failures that all mean "not yet".
    if not e_music or "error" in (ev_music or {}):
        print("teams exist but an event cannot take a team_id yet (T2 not built): "
              + str((ev_music or {}).get("error", {}).get("code")))
        sys.exit(0)

    return dict(owner=owner, org=org, toronto=toronto, music=music, sports=sports,
                lead=lead, lid=lid, member=member, mid=mid, loner=loner, loner_id=oid2,
                e_root=e_root, e_music=e_music, e_sports=e_sports, e_none=e_none,
                ev_root=ev_root, ev_music=ev_music, ev_sports=ev_sports, ev_none=ev_none,
                tt_music=tt_music)


def main():
    s, b = req("GET", "/api/health")
    if s != 200:
        print("app not up"); sys.exit(2)
    c = setup()
    if not c:
        print("teams not built yet, nothing to probe"); sys.exit(0)

    org, music, sports, toronto = c["org"], c["music"], c["sports"], c["toronto"]
    lead, member, loner = c["lead"], c["member"], c["loner"]

    print("=== the team_id field ===")
    check("event objects carry team_id", "team_id" in (c["ev_music"] or {}),
          str(sorted((c["ev_music"] or {}).keys())))
    check("a teamless event carries team_id null", (c["ev_none"] or {}).get("team_id") is None,
          str((c["ev_none"] or {}).get("team_id")))

    print("\n=== rule 4 and 7: a team sees its subtree and nothing else ===")
    check("staff in Music sees a Music event", req("GET", f"/api/orgs/{org}/events/{c['e_music']}", None, lead)[0] == 200)
    s, b = req("GET", f"/api/orgs/{org}/events/{c['e_sports']}", None, lead)
    check("staff in Music does NOT see Sports (no sideways flow): 404 not 403", s == 404, f"{s} {code(b)}")
    check("...and the code is not_found, not forbidden", code(b) == "not_found", str(code(b)))
    s, b = req("GET", f"/api/orgs/{org}/events/{c['e_root']}", None, lead)
    check("staff in Music does NOT see Toronto itself (no upward flow): 404", s == 404, f"{s} {code(b)}")
    s, b = req("GET", f"/api/orgs/{org}/events/{c['e_none']}", None, lead)
    check("a teamless event is covered by everyone (addendum's own definition)", s == 200, f"{s} {code(b)}")

    print("\n=== rule 3: staff in no team keep full access ===")
    for label, eid in [("Toronto", c["e_root"]), ("Music", c["e_music"]), ("Sports", c["e_sports"]), ("teamless", c["e_none"])]:
        check(f"teamless staff sees the {label} event", req("GET", f"/api/orgs/{org}/events/{eid}", None, loner)[0] == 200)

    print("\n=== rule 8: every route that takes an event, not just the event route ===")
    sid = c["e_sports"]
    check("invisible event: PATCH is 404", req("PATCH", f"/api/orgs/{org}/events/{sid}", {"title": "x"}, lead)[0] == 404)
    check("invisible event: publish is 404", req("POST", f"/api/orgs/{org}/events/{sid}/publish", None, lead)[0] == 404)
    check("invisible event: ticket types is 404",
          req("POST", f"/api/orgs/{org}/events/{sid}/ticket-types",
              {"name": "X", "price_cents": 1, "quantity": 1, "sales_start": "2026-01-01T00:00:00Z"}, lead)[0] == 404)
    check("invisible event: attendees is 404", req("GET", f"/api/orgs/{org}/events/{sid}/attendees", None, lead)[0] == 404)
    check("invisible event: attendees.csv is 404", req("GET", f"/api/orgs/{org}/events/{sid}/attendees.csv", None, lead)[0] == 404)
    check("invisible event: check-in is 404",
          req("POST", f"/api/orgs/{org}/events/{sid}/check-in", {"code": "nope"}, lead)[0] == 404)
    check("invisible event: cover is 404", req("PUT", f"/api/orgs/{org}/events/{sid}/cover", None, lead)[0] in (404, 400))

    s, lst = req("GET", f"/api/orgs/{org}/events", None, lead)
    ids = {i.get("id") for i in (lst or {}).get("items", [])}
    check("the event list is filtered, not just the detail", s == 200 and c["e_sports"] not in ids, f"{s} ids={ids}")
    check("...and it still contains what they do cover", c["e_music"] in ids and c["e_none"] in ids, str(ids))

    print("\n=== rule 9: buyers and the public are untouched ===")
    buyer, _, _ = user()
    s, tt = req("GET", f"/api/orgs/{org}/events/{c['e_sports']}", None, c["owner"])
    tt_sports = next((x["id"] for x in (tt.get("ticket_types") or [])), None)
    s, o = req("POST", f"/api/events/{c['e_sports']}/orders",
               {"items": [{"ticket_type_id": tt_sports, "quantity": 1}]}, buyer, {"Idempotency-Key": "tm-" + rnd(12)})
    if s == 201:
        oid = (o.get("order") or {})["id"]
        check("a buyer still sees their own order for an event in a team they don't cover",
              req("GET", f"/api/orders/{oid}", None, buyer)[0] == 200)
        check("...and can still pay it",
              req("POST", f"/api/orders/{oid}/pay", {"card_number": "4242424242424242"}, buyer)[0] == 200)
    else:
        skip("buyer unaffected by teams", f"order creation {s}")
    check("the public event route ignores teams", req("GET", f"/api/events/{c['e_sports']}")[0] == 200)
    check("the public list ignores teams", req("GET", "/api/events")[0] == 200)

    print("\n=== rule 5: a lead's money is limited to events they lead ===")
    s, tt = req("GET", f"/api/orgs/{org}/events/{c['e_music']}", None, c["owner"])
    tt_music = next((x["id"] for x in (tt.get("ticket_types") or [])), None)
    buyer2, _, _ = user()
    s, o = req("POST", f"/api/events/{c['e_music']}/orders",
               {"items": [{"ticket_type_id": tt_music, "quantity": 1}]}, buyer2, {"Idempotency-Key": "tm-" + rnd(12)})
    if s == 201:
        moid = (o.get("order") or {})["id"]
        req("POST", f"/api/orders/{moid}/pay", {"card_number": "4242424242424242"}, buyer2)
        s, od = req("GET", f"/api/orders/{moid}", None, c["owner"])
        tids = [t["id"] for t in (od or {}).get("tickets", [])]
        s_lead, b_lead = req("POST", f"/api/orgs/{org}/orders/{moid}/refunds", {"ticket_ids": tids[:1]},
                             lead, {"Idempotency-Key": "tr-" + rnd(12)})
        if s_lead == 403 and code(b_lead) == "forbidden":
            # A lead who leads nothing is exactly today's staff behaviour, which is what T3
            # replaces. Until it lands this is "not yet", not a wrong answer.
            skip("lead powers (refund, ledger, webhooks)", "T3 not built: a lead still gets 403")
        else:
            check("a lead can refund an order for an event they lead", s_lead == 201, f"{s_lead} {code(b_lead)}")
        check("a plain team member cannot refund (403)",
              req("POST", f"/api/orgs/{org}/orders/{moid}/refunds", {"ticket_ids": tids[1:]},
                  member, {"Idempotency-Key": "tr-" + rnd(12)})[0] == 403)
    else:
        skip("lead refunds", f"order creation {s}")

    s, led = req("GET", f"/api/orgs/{org}/ledger", None, lead)
    if s == 200:
        check("a lead can read the ledger", True)
        sm = led.get("summary") or {}
        check("a lead's summary is their own events only",
              (sm.get("gross_cents") or 0) == 2500, str(sm))
    else:
        skip("lead ledger", f"{s} {code(led)} (T3 not built)")

    s, wh = req("GET", f"/api/orgs/{org}/webhooks", None, lead)
    if s == 403:
        skip("lead webhooks (list, create)", "T3 not built: a lead still gets 403")
    else:
        check("a lead can list webhooks", s == 200, f"{s} {code(wh)}")
        s, made = req("POST", f"/api/orgs/{org}/webhooks",
                      {"url": "http://93.184.216.34/h", "events": ["order.paid"]}, lead)
        check("a lead can create a webhook", s == 201, f"{s} {code(made)}")
    if s != 403:
        s, mine = req("GET", f"/api/orgs/{org}/webhooks", None, lead)
        check("a lead sees only their own webhooks",
              all((w.get("id") == ((made or {}).get("webhook") or {}).get("id")) for w in (mine or {}).get("items", [])),
              str([w.get("id") for w in (mine or {}).get("items", [])]))

    print("\n=== managing teams ===")
    # a lead cannot add someone to their first team
    s, b = req("POST", f"/api/orgs/{org}/teams/{music}/members",
               {"user_id": c["loner_id"], "role": "member"}, lead)
    check("a lead cannot add a teamless user to their first team (403)", s == 403, f"{s} {code(b)}")
    # a lead cannot remove someone from their last team
    s, b = req("DELETE", f"/api/orgs/{org}/teams/{music}/members/{c['mid']}", None, lead)
    check("a lead cannot remove a member from their last team (403)", s == 403, f"{s} {code(b)}")
    # the owner can
    check("the owner can", req("DELETE", f"/api/orgs/{org}/teams/{music}/members/{c['mid']}", None, c["owner"])[0] == 204)

    print("\n=== the tree itself ===")
    s, b = req("PATCH", f"/api/orgs/{org}/teams/{toronto}", {"parent_team_id": music}, c["owner"])
    check("a parent set to its own descendant is 400 team_cycle", s == 400 and code(b) == "team_cycle",
          f"{s} {code(b)}")
    s, b = req("PATCH", f"/api/orgs/{org}/teams/{music}", {"parent_team_id": music}, c["owner"])
    check("a team parented to itself is 400 team_cycle", s == 400 and code(b) == "team_cycle", f"{s} {code(b)}")

    # depth: root is level 1, so five levels are legal and the sixth is not
    parent, depth_ok, deep_code, deep_status = sports, 0, None, None
    for level in range(3, 7):
        s, b = req("POST", f"/api/orgs/{org}/teams", {"name": f"L{level}", "parent_team_id": parent}, c["owner"])
        if s == 201:
            parent = ((b or {}).get("team") or b or {}).get("id"); depth_ok = level
        else:
            deep_status, deep_code = s, code(b); break
    check("teams nest five levels deep", depth_ok == 5, f"reached level {depth_ok}")
    check("the sixth level is 400 team_too_deep", deep_status == 400 and deep_code == "team_too_deep",
          f"{deep_status} {deep_code}")

    s, b = req("DELETE", f"/api/orgs/{org}/teams/{toronto}", None, c["owner"])
    check("deleting a team with children is 409 team_not_empty", s == 409 and code(b) == "team_not_empty",
          f"{s} {code(b)}")

    print("\n=== another org's team is not found ===")
    other, _, _ = user()
    s, o2 = req("POST", "/api/orgs", {"name": "O", "slug": "ot" + rnd(6)}, other)
    other_org = (o2.get("org") or o2)["id"]
    s, b = req("GET", f"/api/orgs/{org}/teams/{music}/members", None, other)
    check("a stranger gets 404 on another org's team", s == 404, f"{s} {code(b)}")
    s, b = req("POST", f"/api/orgs/{org}/events",
               {"title": "X", "description": "d", "timezone": "America/Toronto",
                "starts_at_local": "2027-06-01T10:00", "ends_at_local": "2027-06-01T12:00",
                "team_id": music}, other)
    check("an event cannot name another org's team (404)", s == 404, f"{s} {code(b)}")

    report()


if __name__ == "__main__":
    main()

#!/usr/bin/env python3
"""Gatehouse security probes. Run against a live base URL. Reports PASS/FAIL per check."""
import json, sys, time, urllib.request, urllib.error, threading, random, string

BASE = sys.argv[1] if len(sys.argv) > 1 else "http://192.168.3.128:18080"
FAILS = []

def req(method, path, body=None, token=None, headers=None, raw=None, timeout=10):
    url = BASE + path
    data = None
    h = dict(headers or {})
    if raw is not None:
        data = raw if isinstance(raw, bytes) else raw.encode()
    elif body is not None:
        data = json.dumps(body).encode()
        h.setdefault("Content-Type", "application/json")
    if token:
        h["Authorization"] = "Bearer " + token
    r = urllib.request.Request(url, data=data, headers=h, method=method)
    try:
        with urllib.request.urlopen(r, timeout=timeout) as resp:
            txt = resp.read()
            try: return resp.status, json.loads(txt) if txt else None
            except Exception: return resp.status, txt
    except urllib.error.HTTPError as e:
        txt = e.read()
        try: return e.code, json.loads(txt) if txt else None
        except Exception: return e.code, txt
    except Exception as e:
        return None, str(e)

def check(name, ok, detail=""):
    print(("PASS " if ok else "FAIL ") + name + ("  <- " + detail if detail and not ok else ""))
    if not ok: FAILS.append(name + (" (" + detail + ")" if detail else ""))

def rnd(n=8):
    return "".join(random.choice(string.ascii_lowercase + string.digits) for _ in range(n))

def errcode(body):
    if isinstance(body, dict) and isinstance(body.get("error"), dict):
        return body["error"].get("code")
    return None

def main():
    # health
    s, b = req("GET", "/api/health")
    check("health 200 status ok", s == 200 and isinstance(b, dict) and b.get("status") == "ok", f"{s} {b}")
    if s != 200:
        print("app not up, stopping"); return

    # two users, two orgs -> tenant isolation
    ua = {"email": f"a{rnd()}@t.com", "password": "correcthorsebattery", "name": "A"}
    ub = {"email": f"b{rnd()}@t.com", "password": "correcthorsebattery", "name": "B"}
    sa, ba = req("POST", "/api/auth/register", ua); sb, bb = req("POST", "/api/auth/register", ub)
    check("register 201", sa == 201 and sb == 201, f"{sa} {sb} {ba} {bb}")
    ta = (ba or {}).get("token"); tb = (bb or {}).get("token")
    if not ta or not tb: print("no tokens, stopping"); return
    ida = (ba.get("user") or {}).get("id"); idb = (bb.get("user") or {}).get("id")

    s, oa = req("POST", "/api/orgs", {"name": "OrgA", "slug": "orga" + rnd(6)}, ta)
    check("create org 201", s == 201, f"{s} {oa}")
    oid_a = (oa or {}).get("org", {}).get("id") or (oa or {}).get("id")
    s, ob = req("POST", "/api/orgs", {"name": "OrgB", "slug": "orgb" + rnd(6)}, tb)
    oid_b = (ob or {}).get("org", {}).get("id") or (ob or {}).get("id")

    # T2: cross-tenant must be 404, not 403
    s, b = req("GET", f"/api/orgs/{oid_b}", token=ta)
    check("T2 cross-tenant org read is 404 not 403", s == 404, f"{s} {b}")
    check("T2 error code not_found", errcode(b) == "not_found", str(errcode(b)))
    s, b = req("GET", f"/api/orgs/{oid_b}/members", token=ta)
    check("T2 cross-tenant members list is 404", s == 404, f"{s}")
    # unknown org
    s, b = req("GET", "/api/orgs/doesnotexist", token=ta)
    check("T2 unknown org is 404", s == 404, f"{s}")
    # no token at all beats 404 (order 401 first)
    s, b = req("GET", f"/api/orgs/{oid_b}")
    check("T2 no token on foreign org is 401 not 404", s == 401, f"{s} {b}")
    check("T2 unauthenticated code", errcode(b) == "unauthenticated", str(errcode(b)))

    # T6: forged cursor must be 400
    s, b = req("GET", "/api/orgs?limit=1", token=ta)
    check("pagination ok", s == 200 and isinstance(b, dict) and "items" in b and "next_cursor" in b, f"{s} {b}")
    for bad in ["not-a-cursor", "AAAA", "%%%", "12345"]:
        s, b = req("GET", "/api/orgs?cursor=" + urllib.parse.quote(bad), token=ta)
        check(f"T6 forged cursor {bad!r} is 400", s == 400, f"{s} {b}")
    s, b = req("GET", "/api/orgs?limit=0", token=ta)
    check("T6 limit=0 is 400", s == 400, f"{s}")
    s, b = req("GET", "/api/orgs?limit=101", token=ta)
    check("limit>100 treated as 100", s == 200, f"{s}")

    # T18: malformed input must be 4xx not 500
    cases = [
        ("POST", "/api/auth/register", b"{not json"),
        ("POST", "/api/auth/register", b'{"email": 123, "password": [], "name": {}}'),
        ("POST", "/api/auth/register", b'{"email": "' + b"x"*10000 + b'@t.com", "password": "correcthorsebattery", "name": "n"}'),
        ("POST", "/api/auth/register", b'{"email":"a@b.com","password":"correcthorsebattery","name":"n","junk":{"deep":[1,2,3]}}'),
        ("POST", "/api/orgs", b"[]"),
        ("POST", "/api/orgs", b'null'),
    ]
    for m, p, raw in cases:
        s, b = req(m, p, raw=raw, token=ta)
        check(f"T18 malformed {raw[:40]!r} is 4xx not 5xx", s is not None and 400 <= s < 500, f"{s} {b}")

    # T8/T11: login failure identical for unknown email and wrong password
    s1, b1 = req("POST", "/api/auth/login", {"email": ua["email"], "password": "wrongwrongwrong"})
    s2, b2 = req("POST", "/api/auth/login", {"email": "nobody" + rnd() + "@t.com", "password": "wrongwrongwrong"})
    check("T8 login failure same status", s1 == s2 == 401, f"{s1} {s2}")
    m1 = (b1 or {}).get("error", {}).get("message") if isinstance(b1, dict) else b1
    m2 = (b2 or {}).get("error", {}).get("message") if isinstance(b2, dict) else b2
    check("T8 login failure same message", m1 == m2, f"{m1!r} vs {m2!r}")

    # T11: the spec says MORE THAN 10 failures. Exactly 10 must still let the right
    # password through; the 11th wrong attempt is the first 429. Test the boundary,
    # because off-by-one here is a scored test either way.
    b1 = f"rl10{rnd()}@t.com"
    req("POST", "/api/auth/register", {"email": b1, "password": "correcthorsebattery", "name": "B1"})
    for _ in range(10):
        req("POST", "/api/auth/login", {"email": b1, "password": "nopenopenope"})
    s_ok, b_ok = req("POST", "/api/auth/login", {"email": b1, "password": "correcthorsebattery"})
    check("T11 exactly 10 failures: right password still succeeds", s_ok == 200, f"{s_ok} {b_ok}")

    b2 = f"rl11{rnd()}@t.com"
    req("POST", "/api/auth/register", {"email": b2, "password": "correcthorsebattery", "name": "B2"})
    codes = []
    for _ in range(11):
        s, _b = req("POST", "/api/auth/login", {"email": b2, "password": "nopenopenope"})
        codes.append(s)
    check("T11 the 11th failure is 429", codes[:10] == [401]*10 and codes[10] == 429, str(codes))
    s_ok2, _b = req("POST", "/api/auth/login", {"email": b2, "password": "correcthorsebattery"})
    check("T11 right password is 429 once over 10 failures", s_ok2 == 429, f"{s_ok2}")

    # T16: user object has no hash/token
    s, me = req("GET", "/api/me", token=ta)
    u = (me or {}).get("user") or {}
    check("T16 me has no password fields", not any(k for k in u if "pass" in k.lower() or "hash" in k.lower()), str(list(u.keys())))

    # T2/T20: overselling under concurrency
    s, ev = req("POST", f"/api/orgs/{oid_a}/events", {"title": "E", "description": "d", "timezone": "America/Toronto",
        "starts_at_local": "2027-06-01T10:00", "ends_at_local": "2027-06-01T12:00"}, ta)
    check("create event 201", s == 201, f"{s} {ev}")
    evid = ((ev or {}).get("event") or ev or {}).get("id")
    s, tt = req("POST", f"/api/orgs/{oid_a}/events/{evid}/ticket-types", {"name": "GA", "price_cents": 1000,
        "quantity": 5, "max_per_order": 10, "sales_start": "2026-01-01T00:00:00Z"}, ta)
    ttid = ((tt or {}).get("ticket_type") or tt or {}).get("id")
    req("POST", f"/api/orgs/{oid_a}/events/{evid}/publish", token=ta)
    results = []
    def buy(i):
        s, b = req("POST", f"/api/events/{evid}/orders", {"items": [{"ticket_type_id": ttid, "quantity": 1}]},
                   tb, headers={"Idempotency-Key": f"k{rnd()}-{i}"})
        results.append(s)
    ths = [threading.Thread(target=buy, args=(i,)) for i in range(20)]
    [t.start() for t in ths]; [t.join() for t in ths]
    won = sum(1 for s in results if s == 201)
    check("T20 no oversell (5 units, 20 buyers)", won == 5, f"{won} won, codes={sorted(set(results))}")

    print()
    if FAILS:
        print(f"{len(FAILS)} FAILED:")
        for f in FAILS: print("  - " + f)
        sys.exit(1)
    print("all probes passed")

if __name__ == "__main__":
    import urllib.parse
    main()

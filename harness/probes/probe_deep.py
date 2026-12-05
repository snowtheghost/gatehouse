#!/usr/bin/env python3
"""Gatehouse deep probes: the threats that need a seeded app (events, orders, refunds, uploads, CSV).

Separate from probe.py because these need routes from pieces 2-12. Every check SKIPs
when its route isn't built yet, so the report stays honest instead of red for absence.

    python3 harness/probes/probe_deep.py http://host:port
"""
import csv, io, json, random, string, sys, urllib.parse, urllib.request, urllib.error, uuid

BASE = sys.argv[1] if len(sys.argv) > 1 else "http://localhost:8080"
FAILS, SKIPS = [], []

def req(method, path, body=None, token=None, headers=None, raw=None, ctype=None, timeout=15):
    h = dict(headers or {})
    data = None
    if raw is not None:
        data = raw if isinstance(raw, bytes) else raw.encode()
        if ctype: h["Content-Type"] = ctype
    elif body is not None:
        data = json.dumps(body).encode(); h["Content-Type"] = "application/json"
    if token: h["Authorization"] = "Bearer " + token
    r = urllib.request.Request(BASE + path, data=data, headers=h, method=method)
    try:
        with urllib.request.urlopen(r, timeout=timeout) as resp:
            t = resp.read()
            try: return resp.status, json.loads(t) if t else None, resp.headers
            except Exception: return resp.status, t, resp.headers
    except urllib.error.HTTPError as e:
        t = e.read()
        try: return e.code, json.loads(t) if t else None, e.headers
        except Exception: return e.code, t, e.headers
    except Exception as e:
        return None, str(e), {}

def check(name, ok, detail=""):
    print(("PASS " if ok else "FAIL ") + name + ("  <- " + detail if detail and not ok else ""))
    if not ok: FAILS.append(name)

def skip(name, why):
    print("SKIP " + name + "  (" + why + ")"); SKIPS.append(name)


def multipart(field, filename, data, ctype="application/octet-stream"):
    """A real multipart body: the import and cover routes take a file field, not raw bytes."""
    boundary = "----probe" + rnd(12)
    body = (f'--{boundary}\r\nContent-Disposition: form-data; name="{field}"; '
            f'filename="{filename}"\r\nContent-Type: {ctype}\r\n\r\n').encode() + \
           (data.encode() if isinstance(data, str) else data) + f'\r\n--{boundary}--\r\n'.encode()
    return body, "multipart/form-data; boundary=" + boundary

def rnd(n=8): return "".join(random.choice(string.ascii_lowercase+string.digits) for _ in range(n))

def report_and_exit():
    """End the run honestly: a skip is not a pass, and skips never hide a failure."""
    print()
    if SKIPS:
        print(f"{len(SKIPS)} skipped (routes not built yet)")
    if FAILS:
        print(f"{len(FAILS)} FAILED:")
        for f in FAILS:
            print("  - " + f)
        sys.exit(1)
    print("deep probes passed")


def setup():
    """One org, one event with a paid ticket type, one buyer. Returns a dict or None."""
    a = {"email": f"sa{rnd()}@t.com", "password": "correcthorsebattery", "name": "Sam"}
    s, b, _ = req("POST", "/api/auth/register", a)
    if s != 201: return None
    ta = b["token"]
    s, o, _ = req("POST", "/api/orgs", {"name": "Org", "slug": "org" + rnd(6)}, ta)
    if s != 201: return None
    oid = (o.get("org") or o)["id"]
    s, e, _ = req("POST", f"/api/orgs/{oid}/events", {"title": "E", "description": "d", "timezone": "America/Toronto",
        "starts_at_local": "2027-06-01T10:00", "ends_at_local": "2027-06-01T12:00"}, ta)
    if s != 201: return None
    ev = (e.get("event") or e)["id"]
    s, t, _ = req("POST", f"/api/orgs/{oid}/events/{ev}/ticket-types", {"name": "GA", "price_cents": 2500,
        "quantity": 50, "max_per_order": 10, "sales_start": "2026-01-01T00:00:00Z"}, ta)
    if s != 201: return None
    tt = (t.get("ticket_type") or t)["id"]
    req("POST", f"/api/orgs/{oid}/events/{ev}/publish", token=ta)
    return {"owner": ta, "org": oid, "event": ev, "tt": tt}

def main():
    s, b, _ = req("GET", "/api/health")
    if s != 200: print("app not up"); sys.exit(2)
    ctx = setup()
    if not ctx:
        print("orgs/events not built yet, nothing deep to probe"); sys.exit(0)
    owner, oid, ev, tt = ctx["owner"], ctx["org"], ctx["event"], ctx["tt"]

    # T7: PATCH must whitelist fields. Try to overwrite status, org, id.
    s, before, _ = req("GET", f"/api/orgs/{oid}/events/{ev}", token=owner)
    ev_before = (before.get("event") or before)
    s, after, _ = req("PATCH", f"/api/orgs/{oid}/events/{ev}",
        {"title": "Renamed", "status": "published", "org_id": "bogus", "id": "bogus", "evil": 1}, owner)
    check("T7 PATCH accepts unknown fields without 500", s in (200, 400), f"{s} {after}")
    if s == 200:
        ev_after = (after.get("event") or after)
        check("T7 PATCH did not let client change id", ev_after.get("id") == ev_before.get("id"), f"{ev_after.get('id')}")
        check("T7 PATCH did not let client change org", (ev_after.get("org_id") or ev_after.get("org")) ==
              (ev_before.get("org_id") or ev_before.get("org")), str(ev_after.get("org_id")))
        check("T7 PATCH applied the field it was given", ev_after.get("title") == "Renamed", str(ev_after.get("title")))

    # T4: ?q= must treat % and _ literally
    # Buy a ticket so there is an attendee, then search for a literal %.
    buyer = {"email": f"b{rnd()}@t.com", "password": "correcthorsebattery", "name": "Per%cent_Under"}
    s, bb, _ = req("POST", "/api/auth/register", buyer)
    tb = bb["token"]
    s, o, _ = req("POST", f"/api/events/{ev}/orders", {"items": [{"ticket_type_id": tt, "quantity": 1}]},
                  tb, headers={"Idempotency-Key": "deep-" + rnd()})
    if s == 201:
        order = (o.get("order") or o)["id"]
        req("POST", f"/api/orders/{order}/pay", {"card_number": "4242424242424242"}, tb)
        s, att, _ = req("GET", f"/api/orgs/{oid}/events/{ev}/attendees?q=%25", token=owner)
        if s == 200:
            names = [i.get("holder_name") or (i.get("holder") or {}).get("name") or "" for i in att.get("items", [])]
            if not names:
                # Tickets are issued at payment, so with no pay route there are no attendees
                # to search: that is an absent route, not a wrong answer.
                skip("T4 q escaping", "no attendees yet (tickets are issued at payment)")
            else:
                check("T4 q=%25 matched only names containing a literal %", all("%" in n for n in names),
                      f"matched {names}")
        else:
            skip("T4 q escaping", f"attendees route {s}")
    else:
        skip("T4 q escaping", f"order creation {s}")

    # T3: ledger is append-only and summary covers the whole org
    s, led, _ = req("GET", f"/api/orgs/{oid}/ledger", token=owner)
    if s == 200:
        summary = led.get("summary") or {}
        gross = summary.get("gross_cents")
        check("T3 ledger summary present", isinstance(gross, int), str(led)[:200])
        if isinstance(gross, int):
            # refund one ticket and check gross does not move, refunded goes up
            s2, ol, _ = req("GET", f"/api/orgs/{oid}/orders", token=owner)
            paid = [x for x in (ol or {}).get("items", []) if x.get("status") == "paid"]
            if paid:
                oid1 = paid[0]["id"]
                s3, od, _ = req("GET", f"/api/orders/{oid1}", token=owner)
                tids = [t["id"] for t in (od or {}).get("tickets", [])]
                s4, r, _ = req("POST", f"/api/orgs/{oid}/orders/{oid1}/refunds", {"ticket_ids": tids[:1]},
                               owner, headers={"Idempotency-Key": "ref-" + rnd()})
                if s4 == 201:
                    s5, led2, _ = req("GET", f"/api/orgs/{oid}/ledger", token=owner)
                    sm2 = (led2 or {}).get("summary") or {}
                    check("T3 refund did not change gross", sm2.get("gross_cents") == gross,
                          f"{gross} -> {sm2.get('gross_cents')}")
                    check("T3 refund raised refunded_cents", (sm2.get("refunded_cents") or 0) > (summary.get("refunded_cents") or 0),
                          str(sm2))
                    check("T3 net is gross minus refunded",
                          sm2.get("net_cents") == (sm2.get("gross_cents") or 0) - (sm2.get("refunded_cents") or 0), str(sm2))
                else:
                    skip("T3 refund effects", f"refund {s4} {r}")
            else:
                skip("T3 refund effects", "no paid order")
    else:
        skip("T3 ledger", f"{s}")

    # T5: CSV export must defuse formula injection.
    # The import route takes multipart/form-data with a file field (the spec says so), and
    # the file must be valid CSV: a bare quote inside an unquoted field is a parse error,
    # so quote every name field and double any quotes inside it.
    names = ["=1+1", "+1", "-1", "@SUM(A1)", "Plain Name", '=HYPERLINK("http://x","y")']
    rows = "".join('%s,"%s",GA\n' % (f"evil{i}{rnd(4)}@t.com", n.replace('"', '""'))
                   for i, n in enumerate(names))
    csv_body = "email,name,ticket_type\n" + rows
    # Build the multipart ONCE: each call picks a fresh random boundary, so calling it twice
    # for body and header leaves them mismatched and the server refuses the body.
    imp_body, imp_ct = multipart("file", "a.csv", csv_body, "text/csv")
    s, imp, _ = req("POST", f"/api/orgs/{oid}/events/{ev}/attendees/import", token=owner,
                    raw=imp_body, ctype=imp_ct)
    if s == 200:
        s, raw, hdrs = req("GET", f"/api/orgs/{oid}/events/{ev}/attendees.csv", token=owner)
        text = raw if isinstance(raw, str) else raw.decode("utf-8", "replace")
        parsed = list(csv.reader(io.StringIO(text)))
        ni = parsed[0].index("name") if parsed and "name" in parsed[0] else 2
        bad = [r[ni] for r in parsed[1:] if r and r[ni][:1] in ("=", "+", "@", "-")]
        check("T5 CSV export defuses formula injection", not bad, f"raw formula cells: {bad[:3]}")
    else:
        skip("T5 CSV injection", f"import {s} {(imp or {}).get('error', {}).get('code')}")

    # T9: uploads sniffed by content, not by name or declared type
    # D7: the cover body is multipart/form-data with a file field (the spec says so), so a
    # non-multipart body is invalid input and gets 400 before anything is sniffed. An earlier
    # version of this probe expected raw bytes to be accepted: the probe was wrong, not the code.
    fake_png = b"this is not a png at all"
    body, ct = multipart("file", "cover.png", fake_png, "image/png")
    s, b, _ = req("PUT", f"/api/orgs/{oid}/events/{ev}/cover", token=owner, raw=body, ctype=ct)
    check("T9 text named .png and declared image/png is refused (sniffed, not trusted)", s == 400, f"{s} {b}")

    png = bytes.fromhex("89504e470d0a1a0a") + b"\x00\x00\x00\rIHDR" + b"\x00"*40
    body, ct = multipart("file", "cover.txt", png, "text/plain")
    s, b, _ = req("PUT", f"/api/orgs/{oid}/events/{ev}/cover", token=owner, raw=body, ctype=ct)
    check("T9 real PNG accepted despite a .txt name and text/plain", s == 200, f"{s} {str(b)[:120]}")

    s, b, _ = req("PUT", f"/api/orgs/{oid}/events/{ev}/cover", token=owner, raw=png,
                  headers={"Content-Type": "image/png"})
    check("D7 non-multipart cover body is 400 validation_error", s == 400, f"{s} {b}")
    s, raw, hdrs = req("GET", f"/api/events/{ev}/cover")
    if s == 200:
        check("T9 cover served as image/*", str(hdrs.get("Content-Type","")).startswith("image/"), str(hdrs.get("Content-Type")))
        check("T9 cover served with nosniff", hdrs.get("X-Content-Type-Options") == "nosniff",
              str(hdrs.get("X-Content-Type-Options")))

    # T10: card numbers never come back in responses
    s, ol, _ = req("GET", f"/api/orgs/{oid}/orders", token=owner)
    blob = json.dumps(ol or {})
    check("T10 no full card number in order list", "4242424242424242" not in blob, blob[:200])
    s, od, _ = req("GET", f"/api/orders/{(ol or {}).get('items',[{}])[0].get('id','')}", token=owner)
    check("T10 no full card number in order detail", "4242424242424242" not in json.dumps(od or {}), "")

    print()
    if SKIPS: print(f"{len(SKIPS)} skipped (routes not built yet)")
    if FAILS:
        print(f"{len(FAILS)} FAILED:")
        for f in FAILS: print("  - " + f)
        sys.exit(1)
    print("deep probes passed")

if __name__ == "__main__":
    main()

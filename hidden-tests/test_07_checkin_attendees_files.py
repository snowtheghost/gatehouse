"""Check-in, attendee list, CSV import and export, cover images."""
import csv
import io
import struct
import unittest
import zlib
from gh import (Case, call, register, add_member, make_event, make_tt, publish, items_of, email, world, buy,
                multipart, make_org)


def ci(w, tok, code):
    return call("POST", "/api/orgs/%s/events/%s/check-in" % (w["org"]["id"], w["event"]["id"]), tok, {"code": code})


def ev(w, tail):
    return "/api/orgs/%s/events/%s%s" % (w["org"]["id"], w["event"]["id"], tail)


def png(extra=0):
    def chunk(kind, data):
        return struct.pack(">I", len(data)) + kind + data + struct.pack(">I", zlib.crc32(kind + data) & 0xFFFFFFFF)
    raw = b"\x00\xff\xff\xff"
    body = b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", 1, 1, 8, 2, 0, 0, 0)) + chunk(b"IDAT", zlib.compress(raw))
    if extra:
        body += chunk(b"tEXt", b"pad\x00" + b"x" * extra)
    return body + chunk(b"IEND", b"")


JPEG = b"\xff\xd8\xff\xe0\x00\x10JFIF\x00\x01\x01\x00\x00\x01\x00\x01\x00\x00\xff\xd9"


def upload_csv(w, tok, text, name="a.csv"):
    body, h = multipart("file", name, text if isinstance(text, bytes) else text.encode("utf-8"), "text/csv")
    return call("POST", ev(w, "/attendees/import"), tok, raw=body, headers=h)


class CheckIn(Case):
    def test_check_in_once(self):
        w = world()
        buyer, btok = register("Bea Buyer")
        _, tickets = buy(btok, w, 2)
        j = self.ok(ci(w, w["otok"], tickets[0]["code"]))
        self.assertEqual(j["ticket"]["status"], "checked_in")
        self.assertTrue(j["ticket"]["checked_in_at"].endswith("Z"))
        self.assertEqual(j["ticket"]["id"], tickets[0]["id"])
        self.err(ci(w, w["otok"], tickets[0]["code"]), 409, "already_checked_in")
        self.err(ci(w, w["otok"], "no-such-code"), 404, "not_found")
        self.err(ci(w, w["otok"], ""), 400)
        self.err(call("POST", ev(w, "/check-in"), w["otok"], {}), 400, "validation_error")

    def test_wrong_event_and_roles(self):
        w = world()
        other_ev = make_event(w["otok"], w["org"]["id"], title="Other")
        make_tt(w["otok"], w["org"]["id"], other_ev["id"])
        publish(w["otok"], w["org"]["id"], other_ev["id"])
        _, btok = register()
        _, tickets = buy(btok, w, 1)
        r = call("POST", "/api/orgs/%s/events/%s/check-in" % (w["org"]["id"], other_ev["id"]), w["otok"], {"code": tickets[0]["code"]})
        self.err(r, 404, "not_found")
        smail = email()
        _, stok = register(mail=smail)
        add_member(w["otok"], w["org"]["id"], smail, "staff")
        self.err(ci(w, btok, tickets[0]["code"]), 404, "not_found")  # the buyer is not a member
        self.ok(ci(w, stok, tickets[0]["code"]))  # staff can

    def test_void_ticket(self):
        w = world()
        _, btok = register()
        o, tickets = buy(btok, w, 1)
        r = call("POST", "/api/orgs/%s/orders/%s/refunds" % (w["org"]["id"], o["id"]), w["otok"],
                 {"ticket_ids": [tickets[0]["id"]]}, {"Idempotency-Key": "r1"})
        self.assertEqual(r.status, 201, r)
        self.err(ci(w, w["otok"], tickets[0]["code"]), 409, "ticket_void")


class Attendees(Case):
    def test_list_and_search(self):
        w = world(quantity=20)
        a, atok = register("Ann 100%_real")
        b, btok = register("Bob Plain")
        buy(atok, w, 1)
        buy(btok, w, 2)
        allp = items_of(call("GET", ev(w, "/attendees"), w["otok"]))
        self.assertEqual(len(allp), 3)
        self.assertIn("status", allp[0])
        hits = items_of(call("GET", ev(w, "/attendees?q=ANN"), w["otok"]))
        self.assertEqual(len(hits), 1)
        hits = items_of(call("GET", ev(w, "/attendees?q=" + b["email"][2:9].upper()), w["otok"]))
        self.assertEqual(len(hits), 2)
        # % and _ are literal
        self.assertEqual(len(items_of(call("GET", ev(w, "/attendees?q=%25"), w["otok"]))), 1)
        self.assertEqual(len(items_of(call("GET", ev(w, "/attendees?q=_"), w["otok"]))), 1)  # only Ann's name has an underscore
        self.assertEqual(len(items_of(call("GET", ev(w, "/attendees?q=100%25_r"), w["otok"]))), 1)
        self.assertEqual(len(items_of(call("GET", ev(w, "/attendees?q=zzzznope"), w["otok"]))), 0)
        _, xtok = register()
        self.err(call("GET", ev(w, "/attendees"), xtok), 404, "not_found")


class CsvImport(Case):
    def test_import_valid_and_invalid_rows(self):
        w = world(quantity=5)
        text = "email,name,ticket_type\n" \
               "a@example.com,Ann,General\n" \
               "not-an-email,Bad,General\n" \
               "b@example.com,Bob,Nope\n" \
               "c@example.com,Cy,General\n"
        j = self.ok(upload_csv(w, w["otok"], text))
        self.assertEqual(j["imported"], 2)
        self.assertEqual(sorted(e["row"] for e in j["errors"]), [2, 3])
        for e in j["errors"]:
            self.assertIsInstance(e["reason"], str)
        people = items_of(call("GET", ev(w, "/attendees"), w["otok"]))
        self.assertEqual(sorted(p.get("holder_email") or p.get("email") for p in people), ["a@example.com", "c@example.com"])
        pub = call("GET", "/api/events/%s" % w["event"]["id"]).json
        self.assertEqual(pub["ticket_types"][0]["remaining"], 3)
        led = self.ok(call("GET", "/api/orgs/%s/ledger" % w["org"]["id"], w["otok"]))
        self.assertEqual(led["items"], [])
        self.assertEqual(items_of(call("GET", "/api/orgs/%s/orders" % w["org"]["id"], w["otok"])), [])

    def test_import_over_remaining_is_all_or_nothing(self):
        w = world(quantity=2)
        text = "email,name,ticket_type\n" + "".join("p%d@example.com,P,General\n" % i for i in range(3))
        self.err(upload_csv(w, w["otok"], text), 409, "sold_out")
        self.assertEqual(items_of(call("GET", ev(w, "/attendees"), w["otok"])), [])

    def test_import_limits(self):
        w = world(quantity=5000)
        rows = "email,name,ticket_type\n" + "".join("p%d@example.com,P,General\n" % i for i in range(1001))
        self.err(upload_csv(w, w["otok"], rows), 413, "payload_too_large")
        ok_rows = "email,name,ticket_type\n" + "".join("p%d@example.com,P,General\n" % i for i in range(1000))
        self.assertEqual(self.ok(upload_csv(w, w["otok"], ok_rows))["imported"], 1000)
        big = "email,name,ticket_type\n" + "a@example.com," + "x" * 1_100_000 + ",General\n"
        self.err(upload_csv(w, w["otok"], big), 413, "payload_too_large")

    def test_import_bad_requests_and_roles(self):
        w = world()
        self.err(call("POST", ev(w, "/attendees/import"), w["otok"], {"file": "x"}), 400)
        self.err(upload_csv(w, w["otok"], "wrong,header\n1,2\n"), 400, "validation_error")
        _, xtok = register()
        self.err(upload_csv(w, xtok, "email,name,ticket_type\n"), 404, "not_found")
        j = self.ok(upload_csv(w, w["otok"], "email,name,ticket_type\n"))
        self.assertEqual((j["imported"], j["errors"]), (0, []))


class CsvExport(Case):
    def test_a_formula_behind_leading_whitespace_is_still_made_safe(self):
        """Found by the judge pass at 3:25: a cell that starts with a space and then '=' slipped past the guard."""
        w = world(quantity=10, price_cents=0, name=' =HYPERLINK("http://evil.example/","x")')
        _, atok = register("\t =1+1")
        buy(atok, w, 1)
        r = call("GET", ev(w, "/attendees.csv"), w["otok"])
        self.assertEqual(r.status, 200, r)
        rows = list(csv.reader(io.StringIO(r.raw.decode("utf-8"))))
        self.assertEqual(len(rows), 2)
        for cell in rows[1]:
            self.assertFalse(cell.lstrip(" \t\r\n")[:1] in ("=", "+", "-", "@"), "formula cell: %r" % cell)

    def test_export_columns_statuses_and_formula_safety(self):
        w = world(quantity=10)
        evil = '=HYPERLINK("http://evil","x")'
        a, atok = register(evil)
        _, tickets = buy(atok, w, 2)
        ci(w, w["otok"], tickets[0]["code"])
        upload_csv(w, w["otok"], 'email,name,ticket_type\nz@example.com,"+cmd|\' /C calc\'!A0",General\nq@example.com,"@SUM(1)",General\nm@example.com,"-2+3",General\n')
        r = call("GET", ev(w, "/attendees.csv"), w["otok"])
        self.assertEqual(r.status, 200, r)
        self.assertIn("text/csv", r.headers.get("Content-Type", ""))
        rows = list(csv.reader(io.StringIO(r.raw.decode("utf-8"))))
        # the base columns; addendum B adds "seat" after ticket_type, which test_16 checks
        self.assertEqual([c for c in rows[0] if c != "seat"], ["ticket_id", "email", "name", "ticket_type", "status", "checked_in_at"])
        st, at = rows[0].index("status"), rows[0].index("checked_in_at")
        self.assertEqual(len(rows), 6)
        for row in rows[1:]:
            for cell in row:
                self.assertFalse(cell[:1] in ("=", "+", "-", "@", "\t", "\r"), "formula cell: %r" % cell)
        statuses = sorted(row[st] for row in rows[1:])
        self.assertEqual(statuses.count("checked_in"), 1)
        checked = [row for row in rows[1:] if row[st] == "checked_in"][0]
        self.assertTrue(checked[at].endswith("Z"))
        self.assertNotIn(tickets[0]["code"], r.raw.decode("utf-8"))
        _, xtok = register()
        self.err(call("GET", ev(w, "/attendees.csv"), xtok), 404, "not_found")


class Cover(Case):
    def put(self, w, tok, content, name="c.png", ctype="image/png"):
        body, h = multipart("file", name, content, ctype)
        return call("PUT", ev(w, "/cover"), tok, raw=body, headers=h)

    def test_png_and_jpeg_by_content_not_name(self):
        w = world()
        j = self.ok(self.put(w, w["otok"], png(), "notes.txt", "text/plain"))
        self.assertIsInstance(j["cover_url"], str)
        r = call("GET", "/api/events/%s/cover" % w["event"]["id"])
        self.assertEqual(r.status, 200)
        self.assertEqual(r.headers.get("Content-Type"), "image/png")
        self.assertEqual(r.raw, png())
        self.ok(self.put(w, w["otok"], JPEG, "x.png", "image/png"))
        r = call("GET", "/api/events/%s/cover" % w["event"]["id"])
        self.assertEqual(r.headers.get("Content-Type"), "image/jpeg")
        self.assertEqual(r.raw, JPEG)
        self.assertIsInstance(call("GET", "/api/events/%s" % w["event"]["id"]).json["event"]["cover_url"], str)

    def test_rejects_other_content(self):
        w = world()
        for content, name, ctype in ((b"GIF89a" + b"\x00" * 20, "c.png", "image/png"),
                                     (b"<svg xmlns='http://www.w3.org/2000/svg'><script>alert(1)</script></svg>", "c.png", "image/png"),
                                     (b"<html><script>alert(1)</script></html>", "c.jpg", "image/jpeg"),
                                     (b"", "c.png", "image/png")):
            self.err(self.put(w, w["otok"], content, name, ctype), 400, "unsupported_media_type")

    def test_size_limit(self):
        w = world()
        self.err(self.put(w, w["otok"], png(extra=5_300_000)), 413, "payload_too_large")

    def test_body_must_be_multipart_with_a_file_field(self):
        # D7: the route takes multipart/form-data with a `file` field; anything else is invalid input
        w = world()
        r = call("PUT", ev(w, "/cover"), w["otok"], raw=png(), headers={"Content-Type": "image/png"})
        self.err(r, 400, "validation_error")
        r = call("PUT", ev(w, "/cover"), w["otok"], raw=png(), headers={"Content-Type": "application/octet-stream"})
        self.err(r, 400, "validation_error")
        r = call("PUT", ev(w, "/cover"), w["otok"], {"file": "x"})
        self.err(r, 400, "validation_error")
        body, h = multipart("picture", "c.png", png(), "image/png")   # multipart, but no `file` field
        self.err(call("PUT", ev(w, "/cover"), w["otok"], raw=body, headers=h), 400, "validation_error")
        self.err(call("GET", "/api/events/%s/cover" % w["event"]["id"]), 404, "not_found")  # nothing was stored

    def test_cover_visibility_and_roles(self):
        owner, otok = register()
        org = make_org(otok)
        draft = make_event(otok, org["id"])
        w = {"org": org, "event": draft}
        self.ok(self.put(w, otok, png()))
        self.err(call("GET", "/api/events/%s/cover" % draft["id"]), 404, "not_found")
        _, xtok = register()
        self.err(self.put(w, xtok, png()), 404, "not_found")
        pub = world()
        self.err(call("GET", "/api/events/%s/cover" % pub["event"]["id"]), 404, "not_found")  # no cover yet


if __name__ == "__main__":
    unittest.main()

"""Orgs and members: slugs, roles, tenant isolation, last owner."""
import threading
import unittest
from gh import Case, call, register, make_org, add_member, items_of, uniq, email


class Orgs(Case):
    def test_create_makes_creator_owner(self):
        user, tok = register()
        slug = uniq("org-")
        j = self.ok(call("POST", "/api/orgs", tok, {"name": "Acme", "slug": slug}), 201)
        org = j["org"]
        self.assertEqual(org["slug"], slug)
        self.assertEqual(org["name"], "Acme")
        mine = items_of(call("GET", "/api/orgs", tok))
        self.assertEqual(len(mine), 1)
        self.assertEqual(mine[0].get("role"), "owner")
        members = items_of(call("GET", "/api/orgs/%s/members" % org["id"], tok))
        self.assertEqual([(m["user"]["id"], m["role"]) for m in members], [(user["id"], "owner")])
        self.assertEqual(self.ok(call("GET", "/api/orgs/%s" % org["id"], tok))["org"]["id"], org["id"])

    def test_slug_rules(self):
        _, tok = register()
        for bad in ("ab", "x" * 41, "Has-Upper", "under_score", "space here", "", "é-accent"):
            self.err(call("POST", "/api/orgs", tok, {"name": "n", "slug": bad}), 400, "validation_error")
        for good in ("abc", "a" * 40, "a-1-b"):
            r = call("POST", "/api/orgs", tok, {"name": "n", "slug": good + uniq("")[:0]})
            self.assertIn(r.status, (201, 409), r)  # 409 only if another run took it

    def test_duplicate_slug_is_409(self):
        _, tok = register()
        org = make_org(tok)
        _, tok2 = register()
        self.err(call("POST", "/api/orgs", tok2, {"name": "n", "slug": org["slug"]}), 409, "slug_taken")

    def test_non_member_gets_404_everywhere(self):
        _, otok = register()
        org = make_org(otok)
        _, stranger = register()
        oid = org["id"]
        for method, path, body in (
            ("GET", "/api/orgs/%s" % oid, None),
            ("GET", "/api/orgs/%s/members" % oid, None),
            ("POST", "/api/orgs/%s/members" % oid, {"email": "x@example.com", "role": "staff"}),
            ("PATCH", "/api/orgs/%s/members/whoever" % oid, {"role": "staff"}),
            ("DELETE", "/api/orgs/%s/members/whoever" % oid, None),
            ("GET", "/api/orgs/%s/events" % oid, None),
            ("POST", "/api/orgs/%s/events" % oid, {}),
            ("GET", "/api/orgs/%s/orders" % oid, None),
            ("GET", "/api/orgs/%s/ledger" % oid, None),
            ("GET", "/api/orgs/%s/webhooks" % oid, None),
            ("POST", "/api/orgs/%s/webhooks" % oid, {}),
        ):
            self.err(call(method, path, stranger, body), 404, "not_found")
        self.assertEqual(items_of(call("GET", "/api/orgs", stranger)), [])

    def test_unknown_org_is_404(self):
        _, tok = register()
        self.err(call("GET", "/api/orgs/nope", tok), 404, "not_found")

    def test_add_member_rules(self):
        _, otok = register()
        org = make_org(otok)
        mail = email()
        user, utok = register(mail=mail)
        j = add_member(otok, org["id"], mail.upper(), "staff")
        self.assertEqual(j["user"]["id"], user["id"])
        self.assertEqual(j["role"], "staff")
        self.err(call("POST", "/api/orgs/%s/members" % org["id"], otok, {"email": mail, "role": "owner"}), 409, "already_member")
        self.err(call("POST", "/api/orgs/%s/members" % org["id"], otok, {"email": email(), "role": "staff"}), 404, "not_found")
        # an invalid role with a registered, not-yet-member email is 400 (an unknown email would be 404 first: D8)
        newcomer = email()
        register(mail=newcomer)
        self.err(call("POST", "/api/orgs/%s/members" % org["id"], otok, {"email": newcomer, "role": "admin"}), 400, "validation_error")
        # the new member now sees the org with their role
        mine = items_of(call("GET", "/api/orgs", utok))
        self.assertEqual(mine[0].get("role"), "staff")

    def test_unknown_email_404_comes_before_invalid_role_400(self):
        # D8. Spec: "return the first that applies in this order: 401, 404, 403, 400, then 409"
        _, tok = register()
        org = make_org(tok)
        p = "/api/orgs/%s/members" % org["id"]
        self.err(call("POST", p, tok, {"email": email(), "role": "king"}), 404, "not_found")
        self.err(call("POST", p, tok, {"email": email(), "role": 7}), 404, "not_found")
        # one problem at a time still answers as before
        self.err(call("POST", p, tok, {"email": "not-an-email", "role": "staff"}), 400, "validation_error")
        self.err(call("POST", p, tok, {"role": "staff"}), 400, "validation_error")
        mail = email()
        register(mail=mail)
        self.err(call("POST", p, tok, {"email": mail, "role": "king"}), 400, "validation_error")
        add_member(tok, org["id"], mail, "staff")
        self.err(call("POST", p, tok, {"email": mail, "role": "king"}), 400, "validation_error")   # 400 before 409
        self.err(call("POST", p, tok, {"email": mail, "role": "owner"}), 409, "already_member")

    def test_staff_cannot_manage_members_403(self):
        _, otok = register()
        org = make_org(otok)
        smail = email()
        staff, stok = register(mail=smail)
        add_member(otok, org["id"], smail, "staff")
        other_mail = email()
        other, _ = register(mail=other_mail)
        self.err(call("POST", "/api/orgs/%s/members" % org["id"], stok, {"email": other_mail, "role": "staff"}), 403, "forbidden")
        self.err(call("PATCH", "/api/orgs/%s/members/%s" % (org["id"], staff["id"]), stok, {"role": "owner"}), 403, "forbidden")
        self.err(call("DELETE", "/api/orgs/%s/members/%s" % (org["id"], staff["id"]), stok), 403, "forbidden")
        # staff CAN view org and members
        self.ok(call("GET", "/api/orgs/%s" % org["id"], stok))
        self.assertEqual(len(items_of(call("GET", "/api/orgs/%s/members" % org["id"], stok))), 2)
        # 403 beats 400: a forbidden member with an invalid body still gets 403
        self.err(call("POST", "/api/orgs/%s/members" % org["id"], stok, {"nope": 1}), 403, "forbidden")

    def test_patch_delete_non_member_404(self):
        _, otok = register()
        org = make_org(otok)
        stranger, _ = register()
        self.err(call("PATCH", "/api/orgs/%s/members/%s" % (org["id"], stranger["id"]), otok, {"role": "staff"}), 404, "not_found")
        self.err(call("DELETE", "/api/orgs/%s/members/%s" % (org["id"], stranger["id"]), otok), 404, "not_found")

    def test_change_role_and_remove(self):
        owner, otok = register()
        org = make_org(otok)
        smail = email()
        staff, stok = register(mail=smail)
        add_member(otok, org["id"], smail, "staff")
        j = self.ok(call("PATCH", "/api/orgs/%s/members/%s" % (org["id"], staff["id"]), otok, {"role": "owner"}))
        self.assertEqual(j["role"], "owner")
        self.assertEqual(j["user"]["id"], staff["id"])
        self.err(call("PATCH", "/api/orgs/%s/members/%s" % (org["id"], staff["id"]), otok, {"role": "boss"}), 400, "validation_error")
        r = call("DELETE", "/api/orgs/%s/members/%s" % (org["id"], staff["id"]), otok)
        self.assertEqual(r.status, 204, r)
        self.err(call("GET", "/api/orgs/%s" % org["id"], stok), 404, "not_found")

    def test_last_owner_cannot_leave_or_demote(self):
        owner, otok = register()
        org = make_org(otok)
        self.err(call("DELETE", "/api/orgs/%s/members/%s" % (org["id"], owner["id"]), otok), 409, "last_owner")
        self.err(call("PATCH", "/api/orgs/%s/members/%s" % (org["id"], owner["id"]), otok, {"role": "staff"}), 409, "last_owner")

    def test_two_owners_demoting_each_other_leaves_one(self):
        for _ in range(5):
            a, atok = register()
            org = make_org(atok)
            bmail = email()
            b, btok = register(mail=bmail)
            add_member(atok, org["id"], bmail, "owner")
            out = {}

            def demote(tok, target, key):
                out[key] = call("PATCH", "/api/orgs/%s/members/%s" % (org["id"], target["id"]), tok, {"role": "staff"})

            t1 = threading.Thread(target=demote, args=(atok, b, "a"))
            t2 = threading.Thread(target=demote, args=(btok, a, "b"))
            t1.start(); t2.start(); t1.join(); t2.join()
            statuses = sorted(r.status for r in out.values())
            self.assertNotEqual(statuses, [200, 200], "both demotions succeeded: no owner left")
            # whoever is still a member can list; there must be at least one owner
            listing = call("GET", "/api/orgs/%s/members" % org["id"], atok)
            roles = [m["role"] for m in items_of(listing)]
            self.assertGreaterEqual(roles.count("owner"), 1, roles)


if __name__ == "__main__":
    unittest.main()

"""Auth: register, login, logout, me, password rules, rate limit."""
import unittest
from gh import Case, call, register, email, PASSWORD


class Auth(Case):
    def test_register_returns_user_and_token(self):
        mail = email()
        r = call("POST", "/api/auth/register", body={"email": mail, "password": PASSWORD, "name": "Ada"})
        j = self.ok(r, 201)
        self.assertEqual(j["user"]["email"].lower(), mail.lower())
        self.assertEqual(j["user"]["name"], "Ada")
        self.assertIsInstance(j["user"]["id"], str)
        self.assertIsInstance(j["token"], str)
        me = self.ok(call("GET", "/api/me", j["token"]))
        self.assertEqual(me["user"]["id"], j["user"]["id"])

    def test_user_objects_never_leak_secrets(self):
        r = call("POST", "/api/auth/register", body={"email": email(), "password": PASSWORD, "name": "Ada"})
        user = r.json["user"]
        text = repr(user).lower()
        for bad in ("password", "hash", "token"):
            self.assertNotIn(bad, text)
        self.assertNotIn(PASSWORD, r.raw.decode())

    def test_duplicate_email_is_409_case_insensitive(self):
        mail = email()
        register(mail=mail)
        r = call("POST", "/api/auth/register", body={"email": mail.upper(), "password": PASSWORD, "name": "B"})
        self.err(r, 409, "email_taken")

    def test_password_length_bounds(self):
        for pw, want in (("x" * 9, 400), ("x" * 10, 201), ("x" * 1024, 201), ("x" * 1025, 400)):
            r = call("POST", "/api/auth/register", body={"email": email(), "password": pw, "name": "B"})
            self.assertEqual(r.status, want, (len(pw), r))
            if want == 400:
                self.assertEqual(r.json["error"]["code"], "validation_error")

    def test_long_password_is_not_truncated(self):
        # bcrypt would treat these two as the same password (first 72 bytes equal)
        mail = email()
        a = "a" * 100 + "X"
        b = "a" * 100 + "Y"
        register(mail=mail, password=a)
        self.err(call("POST", "/api/auth/login", body={"email": mail, "password": b}), 401, "unauthenticated")
        self.ok(call("POST", "/api/auth/login", body={"email": mail, "password": a}))

    def test_register_validation(self):
        for body in ({}, {"email": "not-an-email", "password": PASSWORD, "name": "n"},
                     {"email": email(), "name": "n"}, {"email": email(), "password": PASSWORD}):
            self.err(call("POST", "/api/auth/register", body=body), 400, "validation_error")

    def test_login_ok_and_case_insensitive(self):
        mail = email()
        user, _ = register(mail=mail)
        j = self.ok(call("POST", "/api/auth/login", body={"email": mail.upper(), "password": PASSWORD}))
        self.assertEqual(j["user"]["id"], user["id"])
        self.ok(call("GET", "/api/me", j["token"]))

    def test_login_failure_is_same_for_unknown_and_wrong(self):
        mail = email()
        register(mail=mail)
        wrong = call("POST", "/api/auth/login", body={"email": mail, "password": "wrong-password-1"})
        unknown = call("POST", "/api/auth/login", body={"email": email(), "password": "wrong-password-1"})
        self.err(wrong, 401, "unauthenticated")
        self.err(unknown, 401, "unauthenticated")
        self.assertEqual(wrong.json["error"]["message"], unknown.json["error"]["message"])

    def test_logout_kills_only_that_token(self):
        mail = email()
        _, t1 = register(mail=mail)
        t2 = call("POST", "/api/auth/login", body={"email": mail, "password": PASSWORD}).json["token"]
        self.assertNotEqual(t1, t2)
        r = call("POST", "/api/auth/logout", t1)
        self.assertEqual(r.status, 204, r)
        self.err(call("GET", "/api/me", t1), 401, "unauthenticated")
        self.ok(call("GET", "/api/me", t2))

    def test_logout_needs_auth(self):
        self.err(call("POST", "/api/auth/logout"), 401, "unauthenticated")

    def test_ten_failures_are_not_more_than_ten(self):
        # "More than 10 failed logins ... returns 429": exactly 10 failures do not lock the account
        mail = email()
        register(mail=mail)
        for i in range(10):
            self.err(call("POST", "/api/auth/login", body={"email": mail, "password": "wrong-password-1"}), 401, "unauthenticated")
        self.ok(call("POST", "/api/auth/login", body={"email": mail, "password": PASSWORD}))

    def test_rate_limit_after_more_than_10_failures_even_with_right_password(self):
        mail = email()
        register(mail=mail)
        for i in range(10):
            self.err(call("POST", "/api/auth/login", body={"email": mail, "password": "wrong-password-1"}), 401, "unauthenticated")
        # the 11th failure is the one that makes it "more than 10"
        self.err(call("POST", "/api/auth/login", body={"email": mail, "password": "wrong-password-1"}), 429, "rate_limited")
        self.err(call("POST", "/api/auth/login", body={"email": mail, "password": "wrong-password-1"}), 429, "rate_limited")
        self.err(call("POST", "/api/auth/login", body={"email": mail, "password": PASSWORD}), 429, "rate_limited")
        # another email is not affected
        other = email()
        register(mail=other)
        self.ok(call("POST", "/api/auth/login", body={"email": other, "password": PASSWORD}))

    def test_rate_limit_is_case_insensitive_on_email(self):
        mail = email()
        register(mail=mail)
        for i in range(12):
            call("POST", "/api/auth/login", body={"email": mail.upper() if i % 2 else mail, "password": "wrong-password-1"})
        self.err(call("POST", "/api/auth/login", body={"email": mail, "password": PASSWORD}), 429, "rate_limited")


if __name__ == "__main__":
    unittest.main()

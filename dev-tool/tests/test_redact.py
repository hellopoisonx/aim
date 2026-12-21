import unittest

from testsdk.redact import (
    REDACTED,
    Redactor,
    ensure_redacted_text,
    is_sensitive_key,
    redact,
    redact_headers,
    redact_string,
    redact_url,
)


class RedactTests(unittest.TestCase):
    def test_sensitive_keys(self):
        for key in (
            "password",
            "old_password",
            "accessToken",
            "refresh_token",
            "set-cookie",
            "Authorization",
            "phone_number",
            "mobile",
            "client_secret",
            "apiKey",
        ):
            self.assertTrue(is_sensitive_key(key), key)
        for key in ("username", "conversation_id", "content", "message_id"):
            self.assertFalse(is_sensitive_key(key), key)

    def test_redact_recursive_and_non_mutating(self):
        original = {
            "email": "alice@example.com",
            "password": "p@ssword",
            "nested": {
                "access_token": "token-123",
                "phone": "13800138000",
                "message": "call me 13900139000",
            },
            "items": [{"refresh_token": "r-1"}, "Bearer abc.def-123"],
        }
        redacted = redact(original)
        self.assertEqual(original["password"], "p@ssword")
        self.assertEqual(redacted["email"], "alice@example.com")
        self.assertEqual(redacted["password"], REDACTED)
        self.assertEqual(redacted["nested"]["access_token"], REDACTED)
        self.assertEqual(redacted["nested"]["phone"], REDACTED)
        self.assertEqual(redacted["nested"]["message"], f"call me {REDACTED}")
        self.assertEqual(redacted["items"][0]["refresh_token"], REDACTED)
        self.assertEqual(redacted["items"][1], f"Bearer {REDACTED}")

    def test_redact_string_patterns(self):
        self.assertEqual(
            redact_string("Authorization: Bearer sk-abc_123"),
            f"Authorization: Bearer {REDACTED}",
        )
        self.assertEqual(redact_string("Basic dXNlcjpwYXNz"), f"Basic {REDACTED}")
        self.assertEqual(redact_string("phone 13800138000 ok"), f"phone {REDACTED} ok")
        self.assertEqual(
            redact_string("order 1380013800012345"), "order 1380013800012345"
        )
        self.assertEqual(redact_string("id 13912345678"), f"id {REDACTED}")

    def test_redact_url_query(self):
        masked = redact_url(
            "http://127.0.0.1:8888/api/x?token=abc&ok=1&phone=13800138000#frag"
        )
        self.assertNotIn("abc", masked)
        self.assertNotIn("13800138000", masked)
        self.assertIn("ok=1", masked)
        self.assertIn(REDACTED, masked)
        self.assertTrue(masked.endswith("#frag"))
        self.assertEqual(redact_url(""), "")
        self.assertEqual(
            redact_url("http://example.com/13800138000?x=1"),
            f"http://example.com/{REDACTED}?x=1",
        )

    def test_redact_headers(self):
        masked = redact_headers(
            {
                "Authorization": "Bearer secret",
                "Cookie": "sid=abc",
                "Content-Type": "application/json",
                "X-Phone": "13800138000",
            }
        )
        self.assertEqual(masked["Authorization"], REDACTED)
        self.assertEqual(masked["Cookie"], REDACTED)
        self.assertEqual(masked["Content-Type"], "application/json")
        self.assertEqual(masked["X-Phone"], REDACTED)
        self.assertEqual(redact_headers(None), {})

    def test_truncation_limits(self):
        redactor = Redactor(max_str=10, max_items=2, max_depth=2)
        self.assertIn("truncated", redactor.redact("x" * 30))
        long_list = redactor.redact([1, 2, 3, 4])
        self.assertEqual(long_list[:2], [1, 2])
        self.assertIn("more items", long_list[-1])
        long_dict = redactor.redact({"a": 1, "b": 2, "c": 3})
        self.assertIn("__truncated__", long_dict)
        deep = redactor.redact({"a": {"b": {"c": 1}}})
        self.assertEqual(deep["a"]["b"], "<MAX_DEPTH>")
        self.assertEqual(redactor.redact(b"bytes"), "bytes")
        self.assertIsNone(redactor.redact(None))
        self.assertEqual(redactor.redact(True), True)
        self.assertEqual(redactor.redact(12), 12)

    def test_ensure_redacted_text_explicit_secret(self):
        text = "error password=top-secret phone 13800138000"
        masked = ensure_redacted_text(text, ["top-secret"])
        self.assertNotIn("top-secret", masked)
        self.assertNotIn("13800138000", masked)
        self.assertIn(REDACTED, masked)

    def test_redactor_secret_registry(self):
        redactor = Redactor()
        redactor.add_secret("short")
        redactor.add_secret("long-secret-value")
        redactor.add_secrets_from(
            {
                "Authorization": "Bearer header-token-123",
                "Cookie": "sid=cookie-secret; theme=dark",
                "password": "body-password",
            }
        )
        redactor.add_url_secrets("http://x/api?token=url-secret-token&ok=1")
        masked = redactor.redact(
            "error short long-secret-value header-token-123 cookie-secret "
            "body-password url-secret-token 13800138000 theme=dark"
        )
        for secret in (
            "long-secret-value",
            "header-token-123",
            "cookie-secret",
            "body-password",
            "url-secret-token",
            "13800138000",
        ):
            self.assertNotIn(secret, masked)
        self.assertIn("short", masked)
        self.assertIn("dark", masked)
        self.assertNotIn(
            "url-secret-token", redactor.url("http://x/api?token=url-secret-token")
        )


if __name__ == "__main__":
    unittest.main()

import assert from "node:assert/strict";
import { createHash, createHmac } from "node:crypto";
import { test } from "node:test";
import {
  SignaturePrefix,
  hashWebhookSecret,
  parseWebhookEvent,
  verifySignature,
  verifySignatureWithSecretHash,
} from "./index.ts";
import { hmacSha256, sha256, toHex } from "./sha256.ts";

test("sha256 and hmac match known vectors and node:crypto", () => {
  assert.equal(toHex(sha256(new TextEncoder().encode("abc"))), "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad");
  assert.equal(
    toHex(sha256(new Uint8Array())),
    "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
  );
  // RFC 4231 test case 2
  assert.equal(
    toHex(hmacSha256(new TextEncoder().encode("Jefe"), new TextEncoder().encode("what do ya want for nothing?"))),
    "5bdcc146bf60754e6a042426089575c75a003f089d2739839dec58b964ec3843",
  );
  const key = new TextEncoder().encode("密钥-secret");
  const msg = new TextEncoder().encode("body-内容");
  assert.equal(toHex(hmacSha256(key, msg)), createHmac("sha256", key).update(msg).digest("hex"));
  assert.equal(hashWebhookSecret("plaintext-secret"), createHash("sha256").update("plaintext-secret").digest("hex"));
});

test("sign, verify and hash", () => {
  const secret = "plaintext-secret";
  const body = `{"event_id":"message.created:1"}`;
  const hash = hashWebhookSecret(secret);
  const sig = SignaturePrefix + createHmac("sha256", hash).update(body).digest("hex");

  assert.equal(verifySignature(secret, body, sig), true);
  assert.equal(verifySignatureWithSecretHash(hash, new TextEncoder().encode(body), sig), true);
  assert.equal(verifySignature("wrong", body, sig), false);
  assert.equal(verifySignature(secret, "changed", sig), false);
  assert.equal(verifySignatureWithSecretHash("", body, sig), false);
  assert.equal(verifySignature(secret, body, sig.replace("sha256=", "")), false);
});

test("parse webhook event", () => {
  const body = `{"event_id":"message.created:1","type":"message.created","app_id":"7","conversation_id":"55","cursor":{"created_at":1700000000000,"message_id":"1"}}`;
  const ev = parseWebhookEvent(body);
  assert.equal(ev.event_id, "message.created:1");
  assert.equal(ev.app_id, "7");
  assert.equal(ev.conversation_id, "55");
  assert.equal(ev.cursor.message_id, "1");
  assert.equal(ev.cursor.created_at, 1700000000000);
  assert.throws(() => parseWebhookEvent("{}"), /event_id is required/);
  assert.throws(() => parseWebhookEvent(`{"event_id":"x"}`), /webhook type is required/);
});

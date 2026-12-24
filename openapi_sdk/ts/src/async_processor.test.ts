import assert from "node:assert/strict";
import { createHmac } from "node:crypto";
import { test } from "node:test";
import {
  AsyncProcessor,
  MemoryDeduper,
  SignaturePrefix,
  hashWebhookSecret,
  type WebhookEvent,
} from "./index.ts";

function sign(secret: string, body: string): string {
  return SignaturePrefix + createHmac("sha256", hashWebhookSecret(secret)).update(body).digest("hex");
}

function eventBody(id: string, appID = "7"): string {
  return `{"event_id":"${id}","type":"message.created","app_id":"${appID}"}`;
}

test("verifies and processes webhook", async () => {
  const secret = "test-secret";
  const body = eventBody("message.created:1");
  const events: WebhookEvent[] = [];
  const p = new AsyncProcessor(secret, (event) => {
    events.push(event);
  });
  p.start();

  const res = await p.handle(body, sign(secret, body));
  assert.equal(res.status, 202);

  await p.shutdown();
  assert.equal(events.length, 1);
  assert.equal(events[0].app_id, "7");
});

test("rejects invalid signature and invalid event", async () => {
  const secret = "test-secret";
  const body = eventBody("message.created:1");
  const p = new AsyncProcessor(secret, () => {});
  assert.equal((await p.handle(body, "sha256=bad")).status, 401);
  assert.equal((await p.handle(body)).status, 401);
  assert.equal((await p.handle("{}", sign(secret, "{}"))).status, 400);
  await p.shutdown();
});

test("dedupes by event id and supports fetch handler and secret rotation", async () => {
  const secret = "old-secret";
  let calls = 0;
  const p = new AsyncProcessor(secret, () => {
    calls++;
  });
  const body = eventBody("message.created:dup");
  assert.equal((await p.handle(body, sign(secret, body))).status, 202);
  assert.equal((await p.handle(body, sign(secret, body))).status, 200);

  p.updateSecret("new-secret");
  const body2 = eventBody("message.created:rotated");
  const req = new Request("http://example.test/hook", {
    method: "POST",
    body: body2,
    headers: { "X-AIM-Signature": sign("old-secret", body2) },
  });
  assert.equal((await p.fetchHandler(req)).status, 401);
  assert.equal((await p.handle(body2, sign("new-secret", body2))).status, 202);

  await p.shutdown();
  assert.equal(calls, 2);
});

test("retries then reports failure", async () => {
  const secret = "s";
  const seenAttempts = [0, 0];
  const failures: unknown[] = [];
  const p = new AsyncProcessor(
    secret,
    (event) => {
      const idx = event.app_id === "fail" ? 0 : 1;
      seenAttempts[idx]++;
      if (event.app_id === "fail") throw new Error("boom");
    },
    {
      maxRetries: 2,
      backoff: () => 0,
      failureHandler: (_event, err) => {
        failures.push(err);
      },
    },
  );
  const failBody = eventBody("e1", "fail");
  const okBody = eventBody("e2", "ok");
  await p.handle(failBody, sign(secret, failBody));
  await p.handle(okBody, sign(secret, okBody));
  await p.shutdown();

  assert.equal(seenAttempts[0], 3);
  assert.equal(seenAttempts[1], 1);
  assert.equal(failures.length, 1);
  assert.equal((failures[0] as Error).message, "boom");
});

test("returns queue full and drains queued events on shutdown", async () => {
  const secret = "s";
  const gate = Promise.withResolvers<void>();
  const entered = Promise.withResolvers<void>();
  let first = true;
  const events: string[] = [];
  const p = new AsyncProcessor(
    secret,
    async (event) => {
      if (first) {
        first = false;
        entered.resolve();
        await gate.promise;
      }
      events.push(event.event_id);
    },
    { workers: 1, queueSize: 1, backoff: () => 0 },
  );

  const b1 = eventBody("e1");
  const b2 = eventBody("e2");
  const b3 = eventBody("e3");
  assert.equal((await p.handle(b1, sign(secret, b1))).status, 202);
  await entered.promise;
  assert.equal((await p.handle(b2, sign(secret, b2))).status, 202);
  assert.equal((await p.handle(b3, sign(secret, b3))).status, 503);

  gate.resolve();
  await p.shutdown();
  assert.deepEqual(events, ["e1", "e2"]);
});

test("drains queued events with retries and rejects new work while shutting down", async () => {
  const secret = "s";
  let attempts = 0;
  const events: string[] = [];
  const p = new AsyncProcessor(
    secret,
    (event) => {
      attempts++;
      if (attempts < 2) throw new Error("retry me");
      events.push(event.event_id);
    },
    { workers: 1, maxRetries: 2, backoff: () => 0 },
  );
  const body = eventBody("e1");
  assert.equal((await p.handle(body, sign(secret, body))).status, 202);
  await p.shutdown();
  assert.deepEqual(events, ["e1"]);

  const late = eventBody("e2");
  assert.equal((await p.handle(late, sign(secret, late))).status, 503);
});

test("memory deduper prunes expired entries", (t) => {
  t.mock.timers.enable({ apis: ["Date"], now: 0 });
  const d = new MemoryDeduper(20);
  assert.equal(d.seen("e1"), false);
  d.markSeen("e1");
  assert.equal(d.seen("e1"), true);
  t.mock.timers.tick(30);
  assert.equal(d.seen("e1"), false);
});

import assert from "node:assert/strict";
import { createServer } from "node:http";
import type { AddressInfo } from "node:net";
import { test } from "node:test";
import { APIError, asAPIError, isCode, newClient, newManagementClient } from "./index.ts";

async function withServer(
  handler: (req: { auth?: string; url: string; method?: string; body: string }) => { status?: number; body: string },
  fn: (baseURL: string) => Promise<void>,
): Promise<void> {
  const server = createServer((req, res) => {
    let body = "";
    req.on("data", (chunk) => (body += chunk));
    req.on("end", () => {
      const out = handler({
        auth: req.headers.authorization,
        url: req.url ?? "",
        method: req.method,
        body,
      });
      res.writeHead(out.status ?? 200, { "Content-Type": "application/json" });
      res.end(out.body);
    });
  });
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  const { port } = server.address() as AddressInfo;
  try {
    await fn(`http://127.0.0.1:${port}`);
  } finally {
    await new Promise<void>((resolve) => server.close(() => resolve()));
  }
}

test("runtime and management auth schemes and base path", async () => {
  let gotAuth = "";
  let gotPath = "";
  await withServer(
    (req) => {
      gotAuth = req.auth ?? "";
      gotPath = req.url;
      if (req.url === "/api/openapi/v2/me") {
        return { body: `{"code":0,"msg":"ok","body":{"app":{"app_id":"1","kind":"service","scopes":["message.send"]}}}` };
      }
      return { body: `{"code":0,"msg":"ok","body":{"app":{"app_id":"9","kind":"bot","status":"active"}}}` };
    },
    async (baseURL) => {
      const client = newClient(baseURL, "aim_oa_test");
      const me = await client.getMe();
      assert.equal(gotAuth, "OpenAPI aim_oa_test");
      assert.equal(gotPath, "/api/openapi/v2/me");
      assert.equal(me.app.kind, "service");

      const mgmt = newManagementClient(baseURL, "jwt-token");
      const app = await mgmt.createApp({ kind: "bot", name: "demo" });
      assert.equal(gotAuth, "Bearer jwt-token");
      assert.equal(gotPath, "/api/openapi/v2/apps");
      assert.equal(app.app.kind, "bot");
    },
  );
});

test("api error envelope and helpers", async () => {
  await withServer(
    () => ({ status: 401, body: `{"code":40121,"msg":"credential revoked"}` }),
    async (baseURL) => {
      const client = newClient(baseURL, "aim_oa_x");
      await assert.rejects(
        () => client.getMe(),
        (err: unknown) => {
          assert.ok(err instanceof APIError);
          assert.equal(err.statusCode, 401);
          assert.equal(err.code, 40121);
          assert.equal(err.message, "aim bot api error: status=401 code=40121 msg=credential revoked");
          assert.equal(isCode(err, 40121), true);
          assert.equal(asAPIError(err), err);
          return true;
        },
      );
    },
  );
});

test("history query params, escaped ids and JSON bodies", async () => {
  const seen: Array<{ url: string; method?: string; body: string }> = [];
  await withServer(
    (req) => {
      seen.push({ url: req.url, method: req.method, body: req.body });
      return { body: `{"code":0,"msg":"ok","body":{"app":{"app_id":"1"}}}` };
    },
    async (baseURL) => {
      const client = newManagementClient(baseURL, "jwt");
      await client.getConversationHistory("c 1", { cursorCreatedAt: 1700, cursorId: "m2", limit: 20 });
      await client.getConversationHistory("c1");
      await client.getConversationMessages("c 1", { cursorId: "m2", direction: "forward", limit: 20 });
      await client.installApp("app/1", "conv 2");
      await client.markRead("c1", { last_read_message_id: "m9" });
      await client.setPolicies("a1", [{ resource: "message", action: "send", effect: "allow" }]);
      await client.createApp({ name: "default-kind" });

      assert.equal(seen[0].url, "/api/openapi/v2/conversations/c%201/history?cursor_created_at=1700&cursor_id=m2&limit=20");
      assert.equal(seen[1].url, "/api/openapi/v2/conversations/c1/history");
      assert.equal(seen[2].url, "/api/openapi/v2/conversations/c%201/messages?cursor_id=m2&direction=forward&limit=20");
      assert.equal(seen[3].url, "/api/openapi/v2/apps/app%2F1/installations");
      assert.deepEqual(JSON.parse(seen[3].body), { conversation_id: "conv 2" });
      assert.deepEqual(JSON.parse(seen[4].body), { last_read_message_id: "m9" });
      assert.deepEqual(JSON.parse(seen[5].body), {
        rules: [{ resource: "message", action: "send", effect: "allow" }],
      });
      assert.equal(JSON.parse(seen[6].body).kind, "service");
    },
  );
});

test("rejects empty baseURL or token", () => {
  assert.throws(() => newClient("", "tok"), /baseURL is required/);
  assert.throws(() => newClient("http://x", " "), /token is required/);
  assert.throws(() => newClient("not-a-url", "tok"), /parse baseURL/);
});

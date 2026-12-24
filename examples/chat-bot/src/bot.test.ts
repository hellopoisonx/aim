import assert from "node:assert/strict";
import { createHmac } from "node:crypto";
import { test } from "node:test";
import { setTimeout as delay } from "node:timers/promises";
import { BACKGROUND_CONTEXT } from "@earendil-works/chord/context";
import { createModels } from "@earendil-works/pi-ai/models";
import { fauxAssistantMessage, fauxProvider } from "@earendil-works/pi-ai/providers/faux";
import { MemoryStorage } from "@earendil-works/pi-durable";
import { hashWebhookSecret, newClient } from "aim-openapi-sdk";
import { createChatBot } from "./bot.ts";

test("replies to a group message through a durable task", async () => {
  const faux = fauxProvider();
  const models = createModels();
  models.setProvider(faux.provider);
  faux.setResponses([fauxAssistantMessage("Paris.")]);

  const sent = Promise.withResolvers<Record<string, unknown>>();
  const client = newClient("http://aim.test", "aim_oa_test", {
    fetch: async (input, init) => {
      const request = new Request(input, init);
      assert.equal(request.method, "POST");
      assert.equal(request.url, "http://aim.test/api/openapi/v2/messages");
      const payload = (await request.json()) as Record<string, unknown>;
      sent.resolve(payload);
      return Response.json({
        code: 0,
        msg: "ok",
        body: { message_id: "42", client_msg_id: payload.client_msg_id, accepted_at: 1 },
      });
    },
  });

  const secret = "whsec_test";
  const bot = await createChatBot({
    client,
    models,
    webhookSecret: secret,
    storage: new MemoryStorage(),
    model: { provider: "faux", modelId: "faux-1" },
  });

  try {
    const body = JSON.stringify({
      event_id: "message.created:200",
      type: "message.created",
      app_id: "10",
      created_at: 1_700_000_000_000,
      conversation_id: "100",
      message: {
        message_id: "200",
        sender_id: "300",
        message_type: "text",
        content: "What is the capital of France?",
        timestamp: 1_700_000_000_000,
      },
    });
    const signature = `sha256=${createHmac("sha256", hashWebhookSecret(secret)).update(body).digest("hex")}`;
    const response = await bot.handleWebhook(body, signature);
    assert.equal(response.status, 202);

    const payload = await Promise.race([
      sent.promise,
      delay(5000).then(() => {
        throw new Error("timed out waiting for reply");
      }),
    ]);
    assert.deepEqual(payload, {
      conversation_id: "100",
      message_type: "text",
      content: "Paris.",
      client_msg_id: "reply:200",
    });

    const duplicate = await bot.handleWebhook(body, signature);
    assert.equal(duplicate.status, 202);
  } finally {
    await bot.harness.close(BACKGROUND_CONTEXT);
  }
});

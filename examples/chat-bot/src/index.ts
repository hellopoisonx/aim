import { createServer } from "node:http";
import { BACKGROUND_CONTEXT } from "@earendil-works/chord/context";
import { createModels } from "@earendil-works/pi-ai/models";
import { openaiProvider } from "@earendil-works/pi-ai/providers/openai";
import { opencodeGoProvider } from "@earendil-works/pi-ai/providers/opencode-go";
import { openNodeSqliteStorage } from "@earendil-works/pi-durable/storage/sqlite/node";
import { newClient } from "aim-openapi-sdk";
import { createChatBot } from "./bot.ts";

function requiredEnv(name: string): string {
  const value = process.env[name]?.trim();
  if (!value) throw new Error(`${name} is required`);
  return value;
}

async function main() {
  const aimURL = process.env.AIM_OPENAPI_URL?.trim() || "http://127.0.0.1:8890";
  const credential = requiredEnv("AIM_OPENAPI_CREDENTIAL");
  const webhookSecret = requiredEnv("AIM_WEBHOOK_SECRET");
  const providerID = process.env.LLM_PROVIDER?.trim() || "openai";
  const modelID =
    process.env.OPENAI_MODEL?.trim() || (providerID === "opencode-go" ? "deepseek-v4.1-flash" : "gpt-6-sol");
  const baseUrl = process.env.OPENAI_BASE_URL?.trim();
  const dbPath = process.env.BOT_DB_PATH?.trim() || "./chat-bot.sqlite";
  const port = Number(process.env.PORT || 3000);

  const models = createModels();
  if (providerID === "opencode-go") {
    models.setProvider(opencodeGoProvider());
  } else {
    const openai = openaiProvider();
    models.setProvider(
      baseUrl
        ? {
            ...openai,
            baseUrl,
            getModels: () => openai.getModels().map((model) => ({ ...model, baseUrl })),
          }
        : openai,
    );
  }

  const storage = await openNodeSqliteStorage(dbPath);
  const { harness, handleWebhook } = await createChatBot({
    client: newClient(aimURL, credential),
    models,
    webhookSecret,
    storage,
    model: { provider: providerID, modelId: modelID },
  });

  const server = createServer(async (req, res) => {
    try {
      const url = new URL(req.url ?? "/", "http://localhost");
      if (req.method !== "POST" || url.pathname !== "/webhook") {
        res.writeHead(404);
        res.end();
        return;
      }

      const chunks: Buffer[] = [];
      for await (const chunk of req) chunks.push(Buffer.from(chunk));
      const signature = req.headers["x-aim-signature"];
      const result = await handleWebhook(
        Buffer.concat(chunks),
        Array.isArray(signature) ? signature[0] : signature ?? null,
      );
      res.writeHead(result.status, { "content-type": "text/plain" });
      res.end(result.body);
    } catch (err) {
      console.error("[chat-bot] request failed:", err);
      if (!res.headersSent) res.writeHead(500);
      res.end();
    }
  });
  server.listen(port, () => console.log(`[chat-bot] webhook listening on :${port}/webhook`));

  harness.closed.then((end) => {
    if (end.kind === "failed") {
      console.error("[chat-bot] pi-durable session failed:", end.error);
      process.exit(1);
    }
  });

  let closing = false;
  async function shutdown() {
    if (closing) return;
    closing = true;
    const closed = Promise.withResolvers<void>();
    server.close(() => closed.resolve());
    await closed.promise;
    await harness.close(BACKGROUND_CONTEXT);
  }

  for (const signal of ["SIGINT", "SIGTERM"] as const) {
    process.on(signal, () => {
      shutdown().finally(() => process.exit(0));
    });
  }
}

main().catch((err) => {
  console.error("[chat-bot] startup failed:", err);
  process.exit(1);
});

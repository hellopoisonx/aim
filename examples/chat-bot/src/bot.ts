import { BACKGROUND_CONTEXT } from "@earendil-works/chord/context";
import type { Models } from "@earendil-works/pi-ai";
import {
  AssistantEntry,
  configure,
  createRegistry,
  defineDoc,
  defineExtension,
  defineTask,
  GenerationTask,
  Harness,
  hook,
  hookTask,
  section,
  type Conversation,
  type ConversationId,
  type ModelRef,
  type Storage,
} from "@earendil-works/pi-durable";
import { parseWebhookEvent, verifySignature, type Client, type WebhookEvent } from "aim-openapi-sdk";

const context = BACKGROUND_CONTEXT;
const INBOUND_KIND = "aim.message";
const MAX_SEND_ATTEMPTS = 5;

const ImConversations = defineDoc<{ ids: Record<string, number> }>({
  kind: "aim.chat-bot.conversations",
  version: 1,
  scope: "session",
  initial: () => ({ ids: {} }),
  checkpointWhen: () => false,
});

type InboundMessage = {
  conversationId: string;
  messageId: string;
};

type ReplyInput = {
  conversationId: string;
  messageId: string;
  text: string;
};

export interface CreateChatBotOptions {
  client: Client;
  models: Models;
  webhookSecret: string;
  storage: Storage;
  model: ModelRef;
}

export async function createChatBot(options: CreateChatBotOptions) {
  const { client, models, webhookSecret, model } = options;

  const DeliverReply = defineTask<ReplyInput, { phase: "send"; attempt: number }, { messageId: string }>({
    name: "aim.deliver-reply",
    version: 1,
    initial: () => ({ phase: "send", attempt: 0 }),
    phases: {
      send: async (task, runtime, ctx) => {
        try {
          const result = await client.sendMessage({
            conversation_id: task.input.conversationId,
            message_type: "text",
            content: task.input.text,
            client_msg_id: `reply:${task.input.messageId}`,
          });
          await runtime.commit(
            () => ({
              status: "terminal",
              outcome: { status: "completed", result: { messageId: result.message_id } },
            }),
            ctx,
          );
        } catch (err) {
          const attempt = task.state.checkpoint.attempt;
          if (attempt + 1 >= MAX_SEND_ATTEMPTS) throw err;
          await runtime.sleepUntil(
            runtime.now() + 1000 * 2 ** attempt,
            { phase: "send", attempt: attempt + 1 },
            ctx,
          );
        }
      },
    },
    abort: async (_task, runtime, ctx) =>
      runtime.commit(() => ({ status: "terminal", outcome: { status: "aborted" } }), ctx),
  });

  const ChatBridge = defineExtension({
    name: "aim-chat-bot",
    sections: [
      section("role", () => "You are a helpful group chat bot. Answer the latest user message concisely.", {
        tag: false,
      }),
    ],
    tasks: [DeliverReply],
    hooks: [
      hook(GenerationTask, {
        afterRun: async (run, api, ctx) => {
          const answer = await api.entry(AssistantEntry, run.answer, ctx);
          const message = answer?.model?.[0];
          const text =
            message?.role === "assistant"
              ? message.content.flatMap((part) => (part.type === "text" ? [part.text] : [])).join("").trim()
              : "";
          if (text === "") return;

          const page = await api.entries(
            { minEntryId: run.first, maxEntryId: run.last, order: "ascending" },
            1000,
            undefined,
            ctx,
          );
          const inbound = page.items.findLast((entry) => entry.kind === INBOUND_KIND);
          const data = inbound?.data as InboundMessage | undefined;
          if (!data) return;

          return {
            tasks: [
              hookTask(DeliverReply, {
                conversationId: data.conversationId,
                messageId: data.messageId,
                text,
              }),
            ],
          };
        },
      }),
    ],
  });

  const registry = createRegistry();
  registry.install(ChatBridge);

  const harness = await Harness.open(
    options.storage,
    {
      models,
      registry,
      onReport: (report) => console.error("[chat-bot] pi-durable report:", report.kind, report.error),
    },
    context,
  );
  harness.resume();

  async function conversationFor(imConversationId: string): Promise<Conversation> {
    const mapped = (await harness.snapshot(ImConversations, context))?.ids[imConversationId];
    if (mapped !== undefined) {
      const existing = await harness.conversation(mapped as ConversationId, context);
      if (existing) {
        const current = (await existing.agent(context)).model;
        if (current?.provider !== model.provider || current.modelId !== model.modelId) {
          await existing.configure({ model }, context);
        }
        return existing;
      }
    }

    const id = await harness.commit(async (tx) => {
      const doc = await tx.doc(ImConversations);
      const existingId = doc.ids[imConversationId];
      if (existingId !== undefined && (await tx.conversation(existingId as ConversationId))) {
        return existingId as ConversationId;
      }

      const created = await tx.createConversation({ ownership: { kind: "ownerless" } });
      await configure(tx, created.id, { model });
      doc.ids[imConversationId] = created.id;
      return created.id;
    }, context);

    const created = await harness.conversation(id, context);
    if (!created) throw new Error(`conversation ${id} not found after create`);
    return created;
  }

  async function handleMessage(event: WebhookEvent): Promise<void> {
    if (event.type !== "message.created") return;
    const message = event.message;
    if (message.sender_app_id === event.app_id) return;
    if (message.message_type !== "text" || message.content.trim() === "") return;

    const conversation = await conversationFor(event.conversation_id);
    // requestId makes redelivered webhooks idempotent across process restarts.
    await conversation.submit(
      {
        type: "input",
        content: message.content,
        requestId: event.event_id,
        entry: {
          kind: INBOUND_KIND,
          data: {
            conversationId: event.conversation_id,
            messageId: message.message_id,
          } satisfies InboundMessage,
        },
      },
      context,
    );
  }

  async function handleWebhook(
    rawBody: Uint8Array | string,
    signatureHeader: string | null,
  ): Promise<{ status: number; body: string }> {
    if (!verifySignature(webhookSecret, rawBody, signatureHeader ?? "")) {
      return { status: 401, body: "invalid signature\n" };
    }

    let event: WebhookEvent;
    try {
      event = parseWebhookEvent(rawBody);
    } catch {
      return { status: 400, body: "invalid event\n" };
    }

    try {
      await handleMessage(event);
    } catch (err) {
      console.error(`[chat-bot] failed to handle webhook ${event.event_id}:`, err);
      return { status: 500, body: "internal error\n" };
    }
    return { status: 202, body: "" };
  }

  return { harness, handleWebhook };
}

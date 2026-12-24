// Port of openapi_sdk/webhook.go and app/shared/openapiwebhook/webhook.go.

import { hmacSha256, sha256, toHex } from "./sha256.ts";

export const SignaturePrefix = "sha256=";

export const EventMessageCreated = "message.created";

export interface WebhookMessage {
  message_id: string;
  sender_app_id?: string;
  sender_id?: string;
  message_type: string;
  content: string;
  client_msg_id?: string;
  mentions?: string[];
  timestamp: number;
}

export interface WebhookEvent {
  event_id: string;
  type: string;
  app_id: string;
  created_at: number;
  conversation_id: string;
  conversation_type?: string;
  message: WebhookMessage;
}

export function hashWebhookSecret(plaintext: string): string {
  return toHex(sha256(new TextEncoder().encode(plaintext)));
}

// sign returns the lowercase hex HMAC-SHA256 of body keyed by secretHash.
function sign(secretHash: string, body: Uint8Array): string {
  return toHex(hmacSha256(new TextEncoder().encode(secretHash), body));
}

function constantTimeEqual(a: string, b: string): boolean {
  if (a.length !== b.length) return false;
  let diff = 0;
  for (let i = 0; i < a.length; i++) diff |= a.charCodeAt(i) ^ b.charCodeAt(i);
  return diff === 0;
}

export function verifySignatureWithSecretHash(
  secretHash: string,
  body: Uint8Array | string,
  signatureHeader: string,
): boolean {
  if (secretHash === "" || !signatureHeader.startsWith(SignaturePrefix)) return false;
  const got = signatureHeader.slice(SignaturePrefix.length);
  const bytes = typeof body === "string" ? new TextEncoder().encode(body) : body;
  return constantTimeEqual(got, sign(secretHash, bytes));
}

export function verifySignature(
  plaintextSecret: string,
  body: Uint8Array | string,
  signatureHeader: string,
): boolean {
  if (plaintextSecret === "") return false;
  return verifySignatureWithSecretHash(hashWebhookSecret(plaintextSecret), body, signatureHeader);
}

export function parseWebhookEvent(rawBody: Uint8Array | string): WebhookEvent {
  const text = typeof rawBody === "string" ? rawBody : new TextDecoder().decode(rawBody);
  const event = JSON.parse(text) as WebhookEvent;
  if (!event.event_id) throw new Error("webhook event_id is required");
  if (!event.type) throw new Error("webhook type is required");
  return event;
}

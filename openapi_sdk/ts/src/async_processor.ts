// TypeScript port of openapi_sdk/async_processor.go.

import { parseWebhookEvent, verifySignature, type WebhookEvent } from "./webhook.ts";

export interface MessageHandler {
  handleMessage(event: WebhookEvent): Promise<void> | void;
}

export type MessageHandlerFunc = (event: WebhookEvent) => Promise<void> | void;

export interface Deduper {
  seen(eventID: string): boolean | Promise<boolean>;
  markSeen(eventID: string): void | Promise<void>;
}

export type FailureHandler = (event: WebhookEvent, err: unknown) => void | Promise<void>;

export interface ProcessorOptions {
  deduper?: Deduper;
  queueSize?: number;
  workers?: number;
  maxRetries?: number;
  backoff?: (attempt: number) => number;
  failureHandler?: FailureHandler;
  queueFullStatus?: number;
}

export interface HandleResult {
  status: number;
  body: string;
}

function defaultProcessorBackoff(attempt: number): number {
  if (attempt <= 0) return 0;
  let d = 1000;
  for (let i = 1; i < attempt; i++) {
    d *= 2;
    if (d > 30_000) return 30_000;
  }
  return d;
}

export class MemoryDeduper implements Deduper {
  private ttl: number;
  private items = new Map<string, number>();

  constructor(ttlMs = 10 * 60_000) {
    this.ttl = ttlMs > 0 ? ttlMs : 10 * 60_000;
  }

  seen(eventID: string): boolean {
    this.prune();
    return this.items.has(eventID);
  }

  markSeen(eventID: string): void {
    this.prune();
    this.items.set(eventID, Date.now() + this.ttl);
  }

  private prune(): void {
    const now = Date.now();
    for (const [eventID, expiresAt] of this.items) {
      if (now > expiresAt) this.items.delete(eventID);
    }
  }
}

export class AsyncProcessor {
  private secret: string;
  private handler: MessageHandler;
  private deduper: Deduper;
  private queueSize: number;
  private workerCount: number;
  private maxRetries: number;
  private backoff: (attempt: number) => number;
  private onFailure?: FailureHandler;
  private queueFullCode: number;

  private queue: WebhookEvent[] = [];
  private waiters: Array<(event: WebhookEvent | undefined) => void> = [];
  private shutdownWaiters: Array<() => void> = [];
  private started = false;
  private shuttingDown = false;
  private workerPromises: Promise<void>[] = [];

  constructor(secret: string, handler: MessageHandler | MessageHandlerFunc, options: ProcessorOptions = {}) {
    if (secret === "") throw new Error("plaintextSecret is required");
    if (handler == null) throw new Error("handler is required");

    this.secret = secret;
    this.handler = typeof handler === "function" ? { handleMessage: handler } : handler;
    this.deduper = options.deduper ?? new MemoryDeduper();
    this.queueSize = options.queueSize && options.queueSize > 0 ? options.queueSize : 128;
    this.workerCount = options.workers && options.workers > 0 ? options.workers : 4;
    this.maxRetries = options.maxRetries !== undefined && options.maxRetries >= 0 ? options.maxRetries : 3;
    this.backoff = options.backoff ?? defaultProcessorBackoff;
    this.onFailure = options.failureHandler;
    this.queueFullCode =
      options.queueFullStatus !== undefined && options.queueFullStatus >= 400
        ? options.queueFullStatus
        : 503;
  }

  start(): void {
    if (this.started) return;
    this.started = true;
    for (let i = 0; i < this.workerCount; i++) {
      this.workerPromises.push(this.worker());
    }
  }

  // handle is the framework-agnostic ServeHTTP core: verify, parse, dedupe, enqueue.
  async handle(rawBody: Uint8Array | string, signatureHeader?: string | null): Promise<HandleResult> {
    this.start();

    if (!verifySignature(this.secret, rawBody, signatureHeader ?? "")) {
      return { status: 401, body: "invalid signature\n" };
    }

    let event: WebhookEvent;
    try {
      event = parseWebhookEvent(rawBody);
    } catch {
      return { status: 400, body: "invalid event\n" };
    }

    let seen: boolean;
    try {
      seen = await this.deduper.seen(event.event_id);
    } catch {
      return { status: 500, body: "dedupe error\n" };
    }
    if (seen) return { status: 200, body: "" };

    if (this.shuttingDown) return { status: 503, body: "processor shutting down\n" };
    if (this.queue.length >= this.queueSize) return { status: this.queueFullCode, body: "queue full\n" };

    const waiter = this.waiters.shift();
    if (waiter) waiter(event);
    else this.queue.push(event);

    try {
      await this.deduper.markSeen(event.event_id);
    } catch {
      return { status: 500, body: "dedupe error\n" };
    }
    return { status: 202, body: "" };
  }

  // fetchHandler adapts the processor to the Web Fetch Request/Response API.
  async fetchHandler(req: Request): Promise<Response> {
    const raw = new Uint8Array(await req.arrayBuffer());
    const res = await this.handle(raw, req.headers.get("X-AIM-Signature"));
    return new Response(res.body === "" ? null : res.body, { status: res.status });
  }

  async shutdown(signal?: AbortSignal): Promise<void> {
    this.markShutdown();

    const drained = Promise.all(this.workerPromises).then(() => undefined);
    if (!signal) return drained;
    if (signal.aborted) throw signal.reason ?? new Error("shutdown aborted");

    const { promise, resolve, reject } = Promise.withResolvers<void>();
    const onAbort = () => reject(signal.reason ?? new Error("shutdown aborted"));
    signal.addEventListener("abort", onAbort, { once: true });
    drained.then(() => {
      signal.removeEventListener("abort", onAbort);
      resolve();
    }, (err) => {
      signal.removeEventListener("abort", onAbort);
      reject(err);
    });
    return promise;
  }

  // updateSecret swaps the verification secret safely while requests are in flight.
  updateSecret(newSecret: string): void {
    if (newSecret === "") return;
    this.secret = newSecret;
  }

  private markShutdown(): void {
    if (this.shuttingDown) return;
    this.shuttingDown = true;
    for (const waiter of this.waiters.splice(0)) waiter(undefined);
    for (const waiter of this.shutdownWaiters.splice(0)) waiter();
  }

  private next(): Promise<WebhookEvent | undefined> {
    if (this.shuttingDown) return Promise.resolve(undefined);
    if (this.queue.length > 0) return Promise.resolve(this.queue.shift());
    const { promise, resolve } = Promise.withResolvers<WebhookEvent | undefined>();
    this.waiters.push(resolve);
    return promise;
  }

  private async worker(): Promise<void> {
    while (true) {
      const event = await this.next();
      if (event === undefined) break;
      await this.run(event, false);
    }
    await this.drain();
  }

  // drain delivers every event that made it into the queue before shutdown.
  private async drain(): Promise<void> {
    while (true) {
      const event = this.queue.shift();
      if (event === undefined) return;
      await this.run(event, true);
    }
  }

  private async run(event: WebhookEvent, draining: boolean): Promise<void> {
    let lastErr: unknown;
    let failed = false;
    for (let attempt = 0; attempt <= this.maxRetries; attempt++) {
      if (attempt > 0) {
        const delay = this.backoff(attempt);
        if (draining) {
          if (delay > 0) {
            const { promise, resolve } = Promise.withResolvers<void>();
            setTimeout(resolve, delay);
            await promise;
          }
        } else if (!(await this.sleepUnlessShutdown(delay))) {
          return;
        }
      }
      try {
        await this.handler.handleMessage(event);
        return;
      } catch (err) {
        lastErr = err;
        failed = true;
      }
    }
    if (this.onFailure && failed) {
      try {
        await this.onFailure(event, lastErr);
      } catch {
        // failure handler errors are not retried, same as the Go SDK
      }
    }
  }

  private sleepUnlessShutdown(ms: number): Promise<boolean> {
    if (this.shuttingDown || ms <= 0) return Promise.resolve(!this.shuttingDown);
    const { promise, resolve } = Promise.withResolvers<boolean>();
    let settled = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const onShutdown = () => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      resolve(false);
    };
    this.shutdownWaiters.push(onShutdown);
    timer = setTimeout(() => {
      if (settled) return;
      settled = true;
      const idx = this.shutdownWaiters.indexOf(onShutdown);
      if (idx >= 0) this.shutdownWaiters.splice(idx, 1);
      resolve(true);
    }, Math.max(0, ms));
    return promise;
  }
}

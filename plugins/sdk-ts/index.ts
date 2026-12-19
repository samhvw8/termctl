export interface InboundEvent {
  channel: string;
  thread?: string;
  userId?: string;
  userName?: string;
  text: string;
  eventId?: string;
  meta?: Record<string, string>;
}

export interface OutboundSend {
  outboxId: string;
  adapter: string;
  channel: string;
  thread?: string;
  text: string;
  replyTo?: string;
  meta?: Record<string, string>;
}

export interface HTTPWebhookRequest {
  id: string;
  method: string;
  path: string;
  query?: string;
  headers: Record<string, string>;
  body: string;
}

export interface HTTPWebhookResponse {
  status?: number;
  headers?: Record<string, string>;
  body?: string;
}

export class RetryableError extends Error {
  retryAfter: number;
  constructor(message: string, retryAfter = 2) {
    super(message);
    this.retryAfter = retryAfter;
  }
}

export interface PluginContext {
  adapter: string;
  emitInbound(ev: InboundEvent): void;
  log(message: string): void;
}

export interface StdioPluginDef {
  name: string;
  onStart?: (ctx: PluginContext) => Promise<void> | void;
  onSend: (msg: OutboundSend, ctx: PluginContext) => Promise<void> | void;
  onWebhook?: (req: HTTPWebhookRequest, ctx: PluginContext) => Promise<HTTPWebhookResponse> | HTTPWebhookResponse;
}

interface RawFrame {
  type: string;
  id?: string;
  outbox_id?: string;
  adapter?: string;
  channel?: string;
  thread?: string;
  user_id?: string;
  user_name?: string;
  text?: string;
  event_id?: string;
  reply_to?: string;
  meta?: Record<string, string>;
  retry_after?: number;
  error?: string;
  method?: string;
  path?: string;
  query?: string;
  headers?: Record<string, string>;
  body?: string;
  status?: number;
}

function writeFrame(frame: RawFrame) {
  process.stdout.write(JSON.stringify(frame) + "\n");
}

/**
 * Runs a Shape 1 (stdio NDJSON) channel plugin inside a supervised termctl bridge.
 */
export async function defineChannelPlugin(def: StdioPluginDef): Promise<void> {
  const ctx: PluginContext = {
    adapter: def.name,
    emitInbound(ev) {
      writeFrame({
        type: "inbound",
        adapter: def.name,
        channel: ev.channel,
        thread: ev.thread,
        user_id: ev.userId,
        user_name: ev.userName,
        text: ev.text,
        event_id: ev.eventId,
        meta: ev.meta,
      });
    },
    log(message) {
      writeFrame({ type: "log", adapter: def.name, text: message });
    },
  };

  writeFrame({ type: "ready", adapter: def.name });
  if (def.onStart) {
    Promise.resolve(def.onStart(ctx)).catch((err) => {
      ctx.log(`onStart error: ${err instanceof Error ? err.message : String(err)}`);
    });
  }

  const decoder = new TextDecoder();
  let buf = "";
  const reader = Bun.stdin.stream().getReader();
  while (true) {
    const { value, done } = await reader.read();
    if (done) break;
    buf += decoder.decode(value, { stream: true });
    let nl = buf.indexOf("\n");
    while (nl >= 0) {
      const line = buf.slice(0, nl).trim();
      buf = buf.slice(nl + 1);
      nl = buf.indexOf("\n");
      if (!line) continue;
      let frame: RawFrame;
      try {
        frame = JSON.parse(line) as RawFrame;
      } catch {
        continue;
      }
      if (frame.type === "send" && frame.outbox_id) {
        const msg: OutboundSend = {
          outboxId: frame.outbox_id,
          adapter: frame.adapter || def.name,
          channel: frame.channel || "",
          thread: frame.thread,
          text: frame.text || "",
          replyTo: frame.reply_to,
          meta: frame.meta,
        };
        Promise.resolve(def.onSend(msg, ctx)).then(
          () => writeFrame({ type: "ack", outbox_id: msg.outboxId }),
          (err) => {
            const retryAfter = err instanceof RetryableError ? err.retryAfter : 2;
            writeFrame({
              type: "nack",
              outbox_id: msg.outboxId,
              error: err instanceof Error ? err.message : String(err),
              retry_after: retryAfter,
            });
          }
        );
      } else if (frame.type === "http" && frame.id) {
        if (!def.onWebhook) {
          writeFrame({ type: "http_res", id: frame.id, status: 404, body: '{"error":"webhook unsupported"}' });
          continue;
        }
        const req: HTTPWebhookRequest = {
          id: frame.id,
          method: frame.method || "POST",
          path: frame.path || "/",
          query: frame.query,
          headers: frame.headers || {},
          body: frame.body || "",
        };
        Promise.resolve(def.onWebhook(req, ctx)).then(
          (res) =>
            writeFrame({
              type: "http_res",
              id: frame.id,
              status: res.status ?? 200,
              headers: res.headers,
              body: res.body ?? "",
            }),
          (err) =>
            writeFrame({
              type: "http_res",
              id: frame.id,
              status: 500,
              body: JSON.stringify({ error: err instanceof Error ? err.message : String(err) }),
            })
        );
      }
    }
  }
}

export interface HTTPConnectorOpts {
  baseUrl: string;
  token?: string;
  adapter: string;
  onSend: (msg: OutboundSend) => Promise<void> | void;
  signal?: AbortSignal;
}

/**
 * Connects a remote or standalone Bun/TS plugin over Shape 2 (HTTP + SSE API on `harness-ops serve`).
 */
export function connectHTTPChannel(opts: HTTPConnectorOpts) {
  const base = opts.baseUrl.replace(/\/+$/, "");
  const headers: Record<string, string> = { "Content-Type": "application/json" };
  if (opts.token) {
    headers["Authorization"] = `Bearer ${opts.token}`;
  }
  const ac = new AbortController();
  if (opts.signal) {
    opts.signal.addEventListener("abort", () => ac.abort(), { once: true });
  }

  let draining = false;
  async function drainOutbox() {
    if (draining || ac.signal.aborted) return;
    draining = true;
    try {
      while (!ac.signal.aborted) {
        const claimRes = await fetch(`${base}/api/channels/outbox/claim`, {
          method: "POST",
          headers,
          body: JSON.stringify({ adapter: opts.adapter, pid: process.pid, lease_sec: 120 }),
          signal: ac.signal,
        });
        if (!claimRes.ok) break;
        const data = (await claimRes.json()) as { item?: RawFrame & { id?: string; chan_id?: string; external_chat?: string; external_thread?: string; claim_seq?: number } };
        const it = data.item;
        if (!it || !it.id) break;
        const claimSeq = it.claim_seq ?? 0;
        try {
          await opts.onSend({
            outboxId: it.id,
            adapter: it.adapter || opts.adapter,
            channel: it.external_chat || "",
            thread: it.external_thread,
            text: it.text || "",
            replyTo: it.reply_to,
            meta: it.meta,
          });
          await fetch(`${base}/api/channels/outbox/${encodeURIComponent(it.id)}/ack`, {
            method: "POST",
            headers,
            body: JSON.stringify({ claim_seq: claimSeq }),
            signal: ac.signal,
          });
        } catch (err) {
          const retryAfter = err instanceof RetryableError ? err.retryAfter : 2;
          await fetch(`${base}/api/channels/outbox/${encodeURIComponent(it.id)}/nack`, {
            method: "POST",
            headers,
            body: JSON.stringify({
              claim_seq: claimSeq,
              error: err instanceof Error ? err.message : String(err),
              retry_after: retryAfter,
            }),
            signal: ac.signal,
          });
        }
      }
    } finally {
      draining = false;
    }
  }

  // Subscribe to SSE outbox events.
  (async () => {
    const streamHeaders: Record<string, string> = {};
    if (opts.token) streamHeaders["Authorization"] = `Bearer ${opts.token}`;
    while (!ac.signal.aborted) {
      try {
        const resp = await fetch(
          `${base}/api/channels/outbox/stream?adapter=${encodeURIComponent(opts.adapter)}`,
          { headers: streamHeaders, signal: ac.signal }
        );
        if (!resp.ok || !resp.body) {
          await Bun.sleep(1000);
          continue;
        }
        const reader = resp.body.getReader();
        const dec = new TextDecoder();
        let buf = "";
        while (!ac.signal.aborted) {
          const { value, done } = await reader.read();
          if (done) break;
          buf += dec.decode(value, { stream: true });
          if (buf.includes("event: outbox") || buf.includes("event: ready")) {
            buf = "";
            await drainOutbox();
          }
        }
      } catch {
        if (!ac.signal.aborted) await Bun.sleep(1000);
      }
    }
  })();

  return {
    async sendInbound(ev: InboundEvent) {
      const resp = await fetch(`${base}/api/channels/inbound`, {
        method: "POST",
        headers,
        body: JSON.stringify({
          adapter: opts.adapter,
          channel: ev.channel,
          thread: ev.thread,
          user_id: ev.userId,
          user_name: ev.userName,
          text: ev.text,
          event_id: ev.eventId,
          meta: ev.meta,
        }),
        signal: ac.signal,
      });
      if (!resp.ok) {
        throw new Error(`inbound failed: HTTP ${resp.status}`);
      }
      return resp.json();
    },
    drainOutbox,
    close() {
      ac.abort();
    },
  };
}

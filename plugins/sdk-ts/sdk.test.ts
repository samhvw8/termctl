import { describe, expect, test } from "bun:test";
import { mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { connectHTTPChannel } from "./index.ts";

describe("sdk-ts channel SDK", () => {
  test("Shape 1 stdio plugin (chan-echo-ts) handles webhook + inbound + send ack", async () => {
    const dir = mkdtempSync(join(tmpdir(), "termctl-bun-sdk-"));
    const sentLog = join(dir, "sent.ndjson");
    try {
      const proc = Bun.spawn(["bun", "run", join(import.meta.dir, "../chan-echo-ts/index.ts")], {
        stdin: "pipe",
        stdout: "pipe",
        env: { ...process.env, ECHO_SENT_LOG: sentLog, TERMCTL_PLUGIN_NAME: "echo-ts" },
      });

      const reader = proc.stdout.getReader();
      const dec = new TextDecoder();
      let buf = "";
      async function nextFrame(): Promise<Record<string, unknown>> {
        while (true) {
          const nl = buf.indexOf("\n");
          if (nl >= 0) {
            const line = buf.slice(0, nl).trim();
            buf = buf.slice(nl + 1);
            if (line) return JSON.parse(line);
          }
          const { value, done } = await reader.read();
          if (done) throw new Error("eof");
          buf += dec.decode(value, { stream: true });
        }
      }

      const ready = await nextFrame();
      expect(ready.type).toBe("ready");

      proc.stdin.write(
        JSON.stringify({
          type: "http",
          id: "wh1",
          method: "POST",
          headers: {},
          body: JSON.stringify({ channel: "c9", user_id: "u9", text: "hello bun" }),
        }) + "\n"
      );
      proc.stdin.write(
        JSON.stringify({
          type: "send",
          outbox_id: "o99",
          adapter: "echo-ts",
          channel: "c9",
          text: "reply from agent",
        }) + "\n"
      );

      const frames: Record<string, unknown>[] = [];
      for (let i = 0; i < 3; i++) {
        frames.push(await nextFrame());
      }
      expect(frames.some((f) => f.type === "inbound" && f.text === "hello bun")).toBe(true);
      expect(frames.some((f) => f.type === "http_res" && f.id === "wh1" && f.status === 200)).toBe(true);
      expect(frames.some((f) => f.type === "ack" && f.outbox_id === "o99")).toBe(true);

      proc.stdin.end();
      await proc.exited;
      expect(readFileSync(sentLog, "utf8")).toContain("reply from agent");
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  });

  test("Shape 2 HTTP + SSE connector streams, claims, and acks outbound replies", async () => {
    let ackedId = "";
    const srv = Bun.serve({
      port: 0,
      hostname: "127.0.0.1",
      fetch(req) {
        const url = new URL(req.url);
        if (url.pathname === "/api/channels/inbound") {
          return Response.json({ thread: { id: "chan:bun-1" }, deduplicated: false });
        }
        if (url.pathname === "/api/channels/outbox/stream") {
          return new Response("event: ready\ndata: {}\n\nevent: outbox\ndata: {}\n\n", {
            headers: { "Content-Type": "text/event-stream" },
          });
        }
        if (url.pathname === "/api/channels/outbox/claim") {
          if (ackedId) return Response.json({ item: null });
          return Response.json({
            item: { id: "o-sse-1", adapter: "echo-ts", external_chat: "C1", text: "sse reply", claim_seq: 7 },
          });
        }
        if (url.pathname === "/api/channels/outbox/o-sse-1/ack") {
          return req.json().then((body: { claim_seq?: number }) => {
            if (body.claim_seq !== 7) {
              return Response.json({ error: "missing claim_seq" }, { status: 409 });
            }
            ackedId = "o-sse-1";
            return Response.json({ item: { id: "o-sse-1", status: "sent" } });
          });
        }
        return new Response("not found", { status: 404 });
      },
    });

    const delivered: string[] = [];
    const client = connectHTTPChannel({
      baseUrl: `http://127.0.0.1:${srv.port}`,
      token: "test-tok",
      adapter: "echo-ts",
      onSend(msg) {
        delivered.push(msg.text);
      },
    });

    try {
      const inRes = await client.sendInbound({ channel: "C1", userId: "U1", text: "ping" });
      expect((inRes as { thread: { id: string } }).thread.id).toBe("chan:bun-1");

      for (let i = 0; i < 40 && !ackedId; i++) {
        await Bun.sleep(25);
      }
      expect(delivered).toEqual(["sse reply"]);
      expect(ackedId).toBe("o-sse-1");
    } finally {
      client.close();
      srv.stop(true);
    }
  });
});

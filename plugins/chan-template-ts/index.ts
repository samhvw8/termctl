#!/usr/bin/env bun
// Starter template for adding Slack, Lark, Discord, or custom chat plugins in ~35 lines.
import { defineChannelPlugin, RetryableError } from "../sdk-ts/index.ts";

const webhookReplyUrl = process.env.CUSTOM_REPLY_WEBHOOK_URL || "";

await defineChannelPlugin({
  name: process.env.TERMCTL_PLUGIN_NAME || "custom",
  async onStart(ctx) {
    ctx.log("custom Bun plugin started");
  },
  async onWebhook(req, ctx) {
    const event = JSON.parse(req.body || "{}") as Record<string, string>;
    ctx.emitInbound({
      channel: event.channel || "default",
      thread: event.thread,
      userId: event.user_id || "",
      userName: event.user_name,
      text: event.text || "",
      eventId: event.event_id,
    });
    return { status: 200, body: '{"ok":true}' };
  },
  async onSend(msg) {
    if (!webhookReplyUrl) throw new Error("CUSTOM_REPLY_WEBHOOK_URL is required");
    const resp = await fetch(webhookReplyUrl, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ channel: msg.channel, thread: msg.thread, text: msg.text }),
    });
    if (resp.status === 429) {
      throw new RetryableError("rate limited", Number(resp.headers.get("retry-after") || "3"));
    }
    if (!resp.ok) {
      throw new Error(`HTTP ${resp.status}`);
    }
  },
});

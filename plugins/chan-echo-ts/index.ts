#!/usr/bin/env bun
import { appendFileSync } from "node:fs";
import { defineChannelPlugin } from "../sdk-ts/index.ts";

await defineChannelPlugin({
  name: process.env.TERMCTL_PLUGIN_NAME || "echo-ts",
  async onWebhook(req, ctx) {
    const payload = JSON.parse(req.body || "{}") as {
      channel?: string;
      thread?: string;
      user_id?: string;
      user_name?: string;
      text?: string;
      event_id?: string;
    };
    if (payload.channel && payload.text) {
      ctx.emitInbound({
        channel: payload.channel,
        thread: payload.thread,
        userId: payload.user_id || "ts-user",
        userName: payload.user_name || "TSUser",
        text: payload.text,
        eventId: payload.event_id,
      });
    }
    return { status: 200, body: JSON.stringify({ ok: true }) };
  },
  async onSend(msg) {
    const logPath = process.env.ECHO_SENT_LOG;
    if (logPath) {
      appendFileSync(logPath, JSON.stringify(msg) + "\n");
    }
  },
});

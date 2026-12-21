import net from "net";
import { Buffer } from "buffer";

export function parseEndpoint(urlStr) {
  if (!urlStr || typeof urlStr !== "string") return null;
  const m = urlStr.trim().match(/^http:\/\/(\[[^\]]+\]|[^/:]+):(\d+)(\/.*)?$/i);
  if (!m) return null;
  const host = m[1].replace(/^\[|\]$/g, "");
  const port = Number(m[2]);
  if (!port || port < 1 || port > 65535) return null;
  const low = host.toLowerCase();
  if (low !== "127.0.0.1" && low !== "localhost" && low !== "::1") return null;
  const pathPrefix = (m[3] || "").replace(/\/+$/, "");
  return { host, port, pathPrefix };
}

function decodeChunked(buf) {
  let out = "";
  let pos = 0;
  for (;;) {
    const crlf = buf.indexOf("\r\n", pos);
    if (crlf === -1) break;
    const sizeHex = buf.slice(pos, crlf).split(";")[0].trim();
    const size = parseInt(sizeHex, 16);
    if (Number.isNaN(size)) break;
    const dataStart = crlf + 2;
    if (size === 0) {
      if (buf.length < dataStart + 2) break;
      return { decoded: out, rest: "", done: true };
    }
    if (buf.length < dataStart + size + 2) break;
    out += buf.slice(dataStart, dataStart + size);
    pos = dataStart + size + 2;
  }
  return { decoded: out, rest: buf.slice(pos), done: false };
}

function parseFrames(buffer, onEvent) {
  let rest = buffer;
  for (;;) {
    const sep = rest.indexOf("\n\n");
    if (sep === -1) break;
    const block = rest.slice(0, sep);
    rest = rest.slice(sep + 2);
    if (!block) continue;
    let eventName = "message";
    const dataLines = [];
    for (const rawLine of block.split("\n")) {
      if (!rawLine || rawLine.startsWith(":")) continue;
      if (rawLine.startsWith("event:")) {
        eventName = rawLine.slice(6).trim() || "message";
      } else if (rawLine.startsWith("data:")) {
        dataLines.push(rawLine.slice(5).replace(/^ /, ""));
      }
    }
    if (dataLines.length > 0 && onEvent) {
      onEvent(eventName, dataLines.join("\n"));
    }
  }
  return rest;
}

/**
 * Opens a streaming SSE connection over HTTP/1.0 using Herdr's `net.connect`.
 * Returns `{ close(), done }` where `done` resolves when the stream ends or errors.
 */
export function openSSE({ host, port, path, token, onEvent, onOpen, onError }) {
  let closed = false;
  let sock = null;

  const close = () => {
    closed = true;
    if (sock) {
      try {
        sock.close();
      } catch (_) {}
      sock = null;
    }
  };

  const done = (async () => {
    try {
      sock = await net.connect(host, port);
      if (closed) {
        close();
        return;
      }
      let req =
        `GET ${path} HTTP/1.0\r\n` +
        `Host: ${host}:${port}\r\n` +
        `Accept: text/event-stream\r\n` +
        `Cache-Control: no-cache\r\n`;
      if (token) {
        req += `Authorization: Bearer ${token}\r\n`;
      }
      req += `Connection: close\r\n\r\n`;
      await sock.write(req);

      let headerParsed = false;
      let isChunked = false;
      let rawBuf = "";
      let sseBuf = "";

      while (!closed && sock) {
        const chunk = await sock.read(8192);
        if (chunk === null) break;
        const text = Buffer.from(chunk).toString("utf8").replace(/\r\n/g, "\n");
        if (!headerParsed) {
          rawBuf += text;
          const idx = rawBuf.indexOf("\n\n");
          if (idx === -1) continue;
          const head = rawBuf.slice(0, idx);
          const body = rawBuf.slice(idx + 2);
          rawBuf = "";
          headerParsed = true;

          const lines = head.split("\n");
          const statusMatch = (lines[0] || "").match(/^HTTP\/\d\.\d\s+(\d+)/);
          const status = statusMatch ? Number(statusMatch[1]) : 0;
          if (status !== 200) {
            throw new Error(`SSE HTTP ${status || "error"}`);
          }
          for (const h of lines.slice(1)) {
            if (/^transfer-encoding:\s*chunked/i.test(h.trim())) {
              isChunked = true;
            }
          }
          if (onOpen) onOpen();
          if (body) {
            if (isChunked) {
              const r = decodeChunked(body.replace(/\n/g, "\r\n"));
              rawBuf = r.rest;
              sseBuf = parseFrames(sseBuf + r.decoded.replace(/\r\n/g, "\n"), onEvent);
              if (r.done) break;
            } else {
              sseBuf = parseFrames(sseBuf + body, onEvent);
            }
          }
        } else if (isChunked) {
          const r = decodeChunked(rawBuf + text.replace(/\n/g, "\r\n"));
          rawBuf = r.rest;
          sseBuf = parseFrames(sseBuf + r.decoded.replace(/\r\n/g, "\n"), onEvent);
          if (r.done) break;
        } else {
          sseBuf = parseFrames(sseBuf + text, onEvent);
        }
      }
    } catch (e) {
      if (!closed && onError) {
        onError(e);
      }
    } finally {
      close();
    }
  })();

  return { close, done };
}

import { normalizeMessageContent, type proto } from "@whiskeysockets/baileys";
import type { InboundMessage } from "./socket.js";

// Addressing of inbound messages. Baileys 7 addresses many chats by LID ("<lid>@lid") and puts
// the phone-number JID, when it knows it, in remoteJidAlt (direct chats) or participantAlt
// (groups). The phone-number JID is preferred so a chat filter given as a phone number matches;
// without one the LID is kept, which can still be replied to.

export interface MessageKeyLike {
  remoteJid?: string | null;
  remoteJidAlt?: string | null;
  participant?: string | null;
  participantAlt?: string | null;
}

const PN_RE = /^\d+(:\d+)?@s\.whatsapp\.net$/;

/** A phone-number JID without its device part ("316...:3@s.whatsapp.net" -> "316...@s.whatsapp.net"). */
function pn(jid: string | null | undefined): string | null {
  return jid && PN_RE.test(jid) ? jid.replace(/:\d+@/, "@") : null;
}

function isLid(jid: string): boolean {
  return jid.endsWith("@lid");
}

/** The chat and sender of a message, or null when it has no chat. */
export function addressOf(key: MessageKeyLike): { chat: string; sender: string } | null {
  const remote = key.remoteJid;
  if (!remote) {
    return null;
  }
  const group = remote.endsWith("@g.us");
  const chat = isLid(remote) ? (pn(key.remoteJidAlt) ?? remote) : remote;
  let sender = key.participant || remote;
  if (isLid(sender)) {
    sender = pn(group ? key.participantAlt : key.remoteJidAlt) ?? sender;
  }
  return { chat, sender };
}

/** The part of a Baileys message the bridge reads. */
export interface UpsertedMessageLike {
  key: MessageKeyLike & { id?: string | null; fromMe?: boolean | null };
  messageTimestamp?: number | { toString(): string } | null;
  message?: proto.IMessage | null;
  pushName?: string | null;
}

export const MAX_SENDER_NAME = 100;

/** The sender's self-chosen name, without control characters and capped; undefined when empty. */
function cleanName(raw: string | null | undefined): string | undefined {
  // eslint-disable-next-line no-control-regex
  const name = (raw ?? "").replace(/[\u0000-\u001f\u007f]+/g, " ").replace(/\s+/g, " ").trim().slice(0, MAX_SENDER_NAME).trim();
  return name || undefined;
}

/**
 * How old a message from the offline queue ("append") may be and still be buffered. Offline
 * delivery covers restarts and reconnects; anything older is a history replay, not news.
 */
export const MAX_APPEND_AGE_SECONDS = 3 * 24 * 60 * 60;

/**
 * Turns one upserted message into an inbound message, or null when it is not one the bridge
 * keeps. Live messages arrive as "notify"; messages delivered while the bridge was offline or
 * reconnecting arrive as "append" (Baileys has already acknowledged them, so WhatsApp never
 * sends them again) and are kept when they have a recent timestamp. Text wrapped in
 * disappearing, view-once or edited messages is unwrapped.
 */
export function toInbound(m: UpsertedMessageLike, type: "notify" | "append", nowSeconds: number): InboundMessage | null {
  if (type !== "notify" && type !== "append") {
    return null;
  }
  const addr = addressOf(m.key);
  let content = normalizeMessageContent(m.message ?? undefined);
  // An edit arrives as protocolMessage{type: MESSAGE_EDIT, key: original, editedMessage: new content}.
  let editOf: string | undefined;
  const proto = content?.protocolMessage;
  if (proto && proto.type === MESSAGE_EDIT && proto.editedMessage) {
    editOf = proto.key?.id ?? undefined;
    content = normalizeMessageContent(proto.editedMessage);
  }
  const raw = content?.conversation ?? content?.extendedTextMessage?.text;
  const text = raw ? capText(raw) : raw;
  if (m.key.fromMe || !addr || addr.chat === "status@broadcast" || !m.key.id || !text) {
    return null;
  }
  const ts = Number(m.messageTimestamp ?? 0);
  if (type === "append" && (!Number.isFinite(ts) || ts <= 0 || nowSeconds - ts > MAX_APPEND_AGE_SECONDS)) {
    return null;
  }
  const senderName = cleanName(m.pushName);
  return {
    id: m.key.id,
    chat: addr.chat,
    sender: addr.sender,
    ...(senderName ? { senderName } : {}),
    timestamp: Number.isFinite(ts) && ts > 0 ? ts : nowSeconds,
    text,
    ...(editOf ? { editOf } : {}),
  };
}

/** proto.Message.ProtocolMessage.Type.MESSAGE_EDIT */
const MESSAGE_EDIT = 14;

/** Inbound texts are capped like outbound ones (UTF-16 units, as WhatsApp counts). */
export const MAX_INBOUND_TEXT = 4096;
const TRUNCATED = " [truncated]";

/** Caps untrusted text, never splitting a surrogate pair, and marks the cut. */
function capText(text: string): string {
  if (text.length <= MAX_INBOUND_TEXT) {
    return text;
  }
  let end = MAX_INBOUND_TEXT;
  const last = text.charCodeAt(end - 1);
  if (last >= 0xd800 && last <= 0xdbff) {
    end -= 1;
  }
  return text.slice(0, end) + TRUNCATED;
}

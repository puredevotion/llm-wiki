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
  let sender = key.participant ?? remote;
  if (isLid(sender)) {
    sender = pn(group ? key.participantAlt : key.remoteJidAlt) ?? sender;
  }
  return { chat, sender };
}

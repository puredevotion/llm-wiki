// A parked call in words: what it would do, to whom, and the text it would send. The raw JSON stays
// available for audit; this is what the owner reads before deciding.

export interface ApprovalField {
  label: string;
  value: string;
  /** Long or multi-line text, shown in its own wrapped block. */
  block?: boolean;
}

export interface ApprovalView {
  title: string;
  fields: ApprovalField[];
}

// Spaces and invisible characters an agent could use to push the real value out of sight
// (for example a recipient behind a padded display name) are shown as \uXXXX escapes.
const HIDDEN_CHARS =
  /[\u0080-\u00a0\u00ad\u1680\u180e\u2000-\u200f\u2028-\u202f\u205f-\u206f\u3000\ufeff]/g;

export function escapeHidden(text: string): string {
  return text.replace(HIDDEN_CHARS, (c) => `\\u${c.charCodeAt(0).toString(16).padStart(4, "0")}`);
}

const isRecord = (v: unknown): v is Record<string, unknown> =>
  typeof v === "object" && v !== null && !Array.isArray(v);

/** A value as one line of text; "" when there is nothing to show. */
function flatten(v: unknown): string {
  if (v === null || v === undefined) return "";
  if (typeof v === "string") return v;
  if (typeof v === "number" || typeof v === "bigint") return String(v);
  if (typeof v === "boolean") return v ? "yes" : "no";
  if (Array.isArray(v)) {
    return v
      .map(flatten)
      .filter((s) => s !== "")
      .join(", ");
  }
  if (isRecord(v)) {
    return Object.entries(v)
      .map(([k, x]) => [k, flatten(x)] as const)
      .filter(([, s]) => s !== "")
      .map(([k, s]) => `${k}: ${s}`)
      .join(", ");
  }
  return "";
}

const humanise = (key: string): string => {
  const words = key.replace(/[_-]+/g, " ").trim();
  return words === "" ? key : words.charAt(0).toUpperCase() + words.slice(1);
};

const MULTILINE = /\n/;
const LONG = 80;

function make(label: string, raw: unknown, block?: boolean): ApprovalField | undefined {
  const value = escapeHidden(flatten(raw));
  if (value === "") return undefined;
  return block || MULTILINE.test(value) || value.length > LONG
    ? { label, value, block: true }
    : { label, value };
}

/** Pick known keys in order, then list every other key so nothing the agent sent stays hidden. */
function collect(
  args: Record<string, unknown>,
  known: readonly (readonly [key: string, label: string, block?: boolean])[],
): ApprovalField[] {
  const out: ApprovalField[] = [];
  const used = new Set<string>(["action"]);
  for (const [key, label, block] of known) {
    used.add(key);
    const f = make(label, args[key], block);
    if (f) out.push(f);
  }
  for (const [key, v] of Object.entries(args)) {
    if (used.has(key)) continue;
    const f = make(humanise(key), v);
    if (f) out.push(f);
  }
  return out;
}

const CALENDAR_FIELDS = [
  ["summary", "Title"],
  ["start", "Starts"],
  ["end", "Ends"],
  ["location", "Location"],
  ["description", "Description", true],
  ["event_id", "Event"],
] as const;

export function describeApproval(capability: string, args: unknown): ApprovalView {
  const a = isRecord(args) ? args : {};
  switch (capability) {
    case "whatsapp.send":
      return {
        title: "Send a WhatsApp message",
        fields: collect(a, [
          ["to", "To"],
          ["text", "Message", true],
        ]),
      };
    case "signal.send":
      return {
        title: "Send a Signal message",
        fields: collect(a, [
          ["recipients", "To"],
          ["text", "Message", true],
        ]),
      };
    case "gmail.send":
      return {
        title: "Send an email",
        fields: collect(a, [
          ["to", "To"],
          ["cc", "Cc"],
          ["subject", "Subject"],
          ["body", "Message", true],
        ]),
      };
    case "calendar.write":
      return {
        title: a["action"] === "update" ? "Change a calendar event" : "Create a calendar event",
        fields: collect(a, CALENDAR_FIELDS),
      };
    case "calendar.delete":
      return { title: "Delete a calendar event", fields: collect(a, CALENDAR_FIELDS) };
    default:
      return { title: capability, fields: collect(a, []) };
  }
}

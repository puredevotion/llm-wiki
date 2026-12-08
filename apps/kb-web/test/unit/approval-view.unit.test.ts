// The readable form of a parked call: what it does, to whom, and the words that would be sent.
import { describe, expect, it } from "vitest";
import { describeApproval } from "../../src/lib/approvalView";

const field = (v: ReturnType<typeof describeApproval>, label: string) =>
  v.fields.find((f) => f.label === label);

describe("describeApproval", () => {
  it("reads a WhatsApp message as a recipient and a quoted text", () => {
    const v = describeApproval("whatsapp.send", {
      action: "send",
      to: "+31638325884",
      text: "Hoi\nTot straks",
    });
    expect(v.title).toBe("Send a WhatsApp message");
    expect(field(v, "To")).toEqual({ label: "To", value: "+31638325884" });
    expect(field(v, "Message")).toEqual({
      label: "Message",
      value: "Hoi\nTot straks",
      block: true,
    });
  });

  it("reads a Signal message with every recipient", () => {
    const v = describeApproval("signal.send", {
      action: "send",
      recipients: ["+31600000001", "+31600000002"],
      text: "x",
    });
    expect(v.title).toBe("Send a Signal message");
    expect(field(v, "To")?.value).toBe("+31600000001, +31600000002");
    expect(field(v, "Message")?.block).toBe(true);
  });

  it("reads an email with to, cc, subject and body", () => {
    const v = describeApproval("gmail.send", {
      action: "send",
      to: ["a@x.nl", "b@x.nl"],
      cc: "c@x.nl",
      subject: "Hi",
      body: "Line",
    });
    expect(v.title).toBe("Send an email");
    expect(field(v, "To")?.value).toBe("a@x.nl, b@x.nl");
    expect(field(v, "Cc")?.value).toBe("c@x.nl");
    expect(field(v, "Subject")?.value).toBe("Hi");
    expect(field(v, "Message")).toEqual({ label: "Message", value: "Line", block: true });
  });

  it("reads calendar changes by action", () => {
    const upd = describeApproval("calendar.write", {
      action: "update",
      event_id: "e1",
      summary: "Standup",
      start: "2026-12-09T10:00:00Z",
    });
    expect(upd.title).toBe("Change a calendar event");
    expect(field(upd, "Title")?.value).toBe("Standup");
    expect(field(upd, "Starts")?.value).toBe("2026-12-09T10:00:00Z");
    expect(field(upd, "Event")?.value).toBe("e1");
    const del = describeApproval("calendar.delete", { action: "delete", event_id: "e9" });
    expect(del.title).toBe("Delete a calendar event");
    expect(field(del, "Event")?.value).toBe("e9");
  });

  it("falls back to a labelled list for any other tool, flattening nested values", () => {
    const v = describeApproval("kb.ingest:write", {
      project_name: "Wiki",
      tags: ["a", "b"],
      nested: { deep: 1, ok: true },
      none: null,
    });
    expect(v.title).toBe("kb.ingest:write");
    expect(v.fields).toEqual([
      { label: "Project name", value: "Wiki" },
      { label: "Tags", value: "a, b" },
      { label: "Nested", value: "deep: 1, ok: yes" },
    ]);
  });

  it("makes hidden characters visible in every value", () => {
    const v = describeApproval("whatsapp.send", { to: "+316  999", text: "a​b" });
    expect(field(v, "To")?.value).toBe("+316\\u2003\\u00a0999");
    expect(field(v, "Message")?.value).toBe("a\\u200bb");
  });

  it("copes with missing or odd arguments", () => {
    expect(describeApproval("whatsapp.send", undefined).fields).toEqual([]);
    expect(describeApproval("whatsapp.send", "nope").fields).toEqual([]);
    expect(describeApproval("signal.send", { recipients: 5 }).fields).toEqual([
      { label: "To", value: "5" },
    ]);
    expect(describeApproval("x", { a: undefined, b: [] }).fields).toEqual([]);
  });
});

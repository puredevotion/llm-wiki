# ADR 0009: Contact discovery and a message store for WhatsApp and Signal

## Status

Accepted. Implemented on `feat/contact-discovery`, pending merge.

## Context

The owner wants every person who writes on WhatsApp or Signal to become a person in
the knowledge base, grouped in circles (Werk, Vrienden, Studiegenoten, Jachtmeesters
(JM)), and wants the recent messages kept so they can be analysed and replied to.
Neither bridge offers history: a linked device only sees messages that arrive after it
is linked. Signal's receive endpoint also deletes what it returns, so two readers
would starve each other.

## Decision

1. **One poller reads the bridges.** `ContactPoller` (interval
   `KBASE_CONTACTS_POLL_SECONDS`, default 120, `0` turns it, the contact discovery and
   the message store off) reads WhatsApp by a non-consuming `since` cursor and drains
   Signal every 10 seconds. It is the only reader of the Signal bridge. A drained
   Signal message that cannot be stored is kept and retried, never dropped (bounded at
   1000 in memory).
2. **Messages are stored.** Table `messages` (migration 000015), unique per
   `(channel, external_id)`, so storing twice is harmless and an edit replaces the
   text. Per message: channel, external id, chat id (and name when known), sender
   number/JID, the matched person id, direction (`in`/`out`), sent and received time,
   text, reply-to id, and whether there was an attachment and its type. **No media
   bytes.** The text is cut at 4000 runes. The newest `KBASE_MESSAGES_MAX` messages
   (default 25000, both channels together, ordered by send time) are kept; pruning runs
   in the same transaction as every insert. An FTS5 index (`messages_fts`, stemmed,
   kept in step by triggers) makes the text searchable; deleting a message removes it
   from the index.
3. **What the bridges do not give us stays empty:** WhatsApp messages carry no chat
   name, quoted id or attachment flag; Signal gives no message id (the sender and the
   send time in milliseconds stand in), no chat name and no attachment flag. There is
   no backfill: only messages from the moment the poller runs.
4. **People.** Every author with a phone number becomes an actor `actor_tel_<digits>`
   (one person per number on every channel), `kind=person`, metadata `number`,
   `sources`, `first_seen`, `circle: ""`. The owner's own number, groups, broadcasts and
   ids without a number (WhatsApp LID, Signal UUID) are skipped and counted. A better
   name never gets overwritten by a bare number. People created earlier by name have
   no number and are not matched: they may get a second entry (merge by hand). Circles
   are teams; new contacts have no circle until the owner names one (`add_member`).
5. **Reading.** `kb.whatsapp` and `kb.signal` `messages` read the store (`since`,
   `chat`, `query`, `limit`; Signal also `wait_seconds`) and keep the untrusted notice.
   Reading no longer consumes Signal messages. Without `since` the newest `limit`
   messages come back, oldest first among them; with `since` the oldest come first and
   `more`/`next_since` page on (messages at that instant can come twice). Human-only REST:
   `GET /api/v1/messages?channel&chat&sender&from&to&q&limit` and
   `DELETE /api/v1/messages?channel|chat|sender` (a purge needs one of those; there is
   no delete-everything).
6. **Sent messages are recorded** as `direction=out` after a successful send through
   either tool.
7. **Message text is untrusted data.** It is never logged, only stored and returned
   with the untrusted flag and notice, and never acted on; only an instruction in this
   chat counts (and one from the owner's own number, see the agent rules).

## Consequences

- The database now holds private conversations (up to 25000 messages) on the kbase
  persistent volume (`kbase-data`), unencrypted at rest like the rest of the database
  (only connector secrets are sealed). Whoever can read that volume or the human token
  can read them. Purge a person or chat with the DELETE endpoint; shrinking
  `KBASE_MESSAGES_MAX` prunes on the next insert; `KBASE_CONTACTS_POLL_SECONDS=0` stops
  collection (stored messages stay until pruned or deleted).
- With the poller off, the tools fall back to reading the bridges directly (Signal
  consuming), as before.

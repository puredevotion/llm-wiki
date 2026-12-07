# Home Assistant two-way sync

Tasks sync with Home Assistant todo lists and timeline events with calendars (ADR 0004). Code:
`services/hasync.go` (tasks, pure `Reconcile`), `services/hasync_calendar.go`, client in
`clients/homeassistant` (REST todo and calendar, minimal websocket for calendar update/delete).

## What syncs

- Only flagged items. A task carries `ha_list` (for example `todo.house_tasks`; set with
  `kb.manage_task`). A timeline event carries `metadata.ha_calendar` (for example
  `calendar.house_duties`). Flag when the owner says so, when HA-related, when clearly household,
  and always for anything about Lucy.
- Lists named in `KBASE_HA_TODO_LISTS` / `KBASE_HA_CALENDARS` (defaults `todo.house_tasks`,
  `calendar.house_duties`) also import new Home Assistant items into kbase (as flagged tasks, and
  as `meeting` events).
- Todo fields: title (summary), notes (description), done (completed). Calendar: title, body
  (description), location, start, end, all-day. Window: 30 days back to 365 days ahead.
- Recurring events (series master and instances) are skipped in both directions.

## Conflict and deletion rules

- Home Assistant has no modified time, so each item has a snapshot row in `ha_sync_items`: the
  content hash of both sides at the last sync. A side counts as changed when its hash differs.
- Both sides changed to different content: the later change wins. Tasks compare `updated_at` with
  the time the sync observed the HA change; events use the observation time on both sides, so a tie
  goes to kbase.
- A deletion on one side is never propagated. The row is marked `kb_deleted` or `ha_deleted`,
  logged, and listed by `HASyncService.Marked`. The sync client interface has no delete method.
  `Resolve` forgets a mark (a kbase item deleted in HA is then recreated there). When both sides
  are gone the mapping is dropped.
- A list or calendar that cannot be read changes nothing for that run.
- Unflagging or moving an item to another list drops its mapping and leaves Home Assistant alone.

## Run

`KBASE_HA_SYNC_INTERVAL_SECONDS` (default 300). The loop starts with the server and idles while the
`homeassistant` connector is not configured. Tokens never appear in errors or logs.

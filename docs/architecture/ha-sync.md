# Home Assistant two-way sync

Tasks sync with Home Assistant todo lists and timeline events with calendars (ADR 0004). Code:
`services/hasync.go` (tasks, pure `Reconcile`), `services/hasync_calendar.go`, client in
`clients/homeassistant` (REST todo and calendar, minimal websocket for calendar update/delete).

## What syncs

- Only flagged items. A task carries `ha_list` (for example `todo.house_tasks`; set with
  `kb.manage_task`). A timeline event carries `metadata.ha_calendar` (for example
  `calendar.house_duties`). Flag when the owner says so, when HA-related, when clearly household,
  and always for anything about Lucy.
- Only the lists and calendars named in `KBASE_HA_TODO_LISTS` / `KBASE_HA_CALENDARS` (defaults
  `todo.house_tasks`, `calendar.house_duties`, used only while the variable is unset; set it
  empty for none) sync. A flag naming any other entity is ignored
  (logged once), so nothing is written to a list or calendar the owner did not configure. These
  entities also import new Home Assistant items into kbase (as flagged tasks, and as `meeting`
  events).
- `kb.manage_timeline` `record_event` refuses to overwrite an event that syncs with Home Assistant
  (flagged, or imported with an `evt_ha_` id) and refuses new `evt_ha_` ids: changing or moving an
  existing household calendar item is for the owner. New flagged events are still recorded.
- Todo fields: title (summary), notes (description), done (completed). Notes only sync with lists
  whose `supported_features` include descriptions (`SET_DESCRIPTION_ON_ITEM`); the built-in
  Shopping List does not, and gets no description at all. Calendar: title, body (description),
  location, start, end, all-day. Window: 30 days back to 365 days ahead.
- Recurring events (series master and instances) are skipped in both directions.

## Conflict and deletion rules

- Home Assistant has no modified time, so each item has a snapshot row in `ha_sync_items`: the
  content hash of both sides at the last sync. A side counts as changed when its hash differs.
- Both sides changed to different content: kbase wins, for tasks and events alike (Home Assistant
  has no modified time, so there is no later change to pick). The Home Assistant version that lost
  (summary, description, status; for events also location, start and end) is kept in the row's
  `note` and a warning is logged.
- Exception, merged per field: when Home Assistant changed only the done state of a task (or only
  the start/end of a timed event) and kbase left that field alone, the Home Assistant value is
  kept and the rest comes from kbase. The snapshot shows this without per-field storage: the Home
  Assistant item hashed with the kbase value of that field equals the snapshot hash.
- A flagged item without a mapping adopts a Home Assistant item with the same title (and start, for
  events). Adoption only fills fields that are empty on one side; a field set on both keeps the
  kbase value. A completed Home Assistant item is never adopted for an open task.
- A deletion on one side is never propagated. The row is marked `kb_deleted` or `ha_deleted`,
  logged, and listed by `HASyncService.Marked` (human only: `GET
  /api/v1/connectors/homeassistant/sync`, resolved with `POST
  /api/v1/connectors/homeassistant/sync/resolve` `{"kind","kb_id","resolve"}`). The sync client interface has no delete method.
  `resolve` is `recreate` (default: forget the mark, so a kbase item deleted in HA is recreated
  there and an HA item deleted in kbase is imported again), `unlink` (stop syncing: the kbase item
  is unflagged, the HA item is left alone and never imported) or `complete` (a task removed in HA,
  for example ticked off and cleared between two runs: unflag it and mark it done). The list shows
  the kbase title. When both sides are gone the mapping is dropped.
- A done task whose HA item is gone (ticked off, synced, then cleared) is finished, not deleted:
  it is unflagged and its mapping dropped, so it is neither marked nor recreated. This also
  settles a marked task once the owner completes it in kbase.
- A list or calendar that cannot be read changes nothing for that run.
- Unflagging or moving an item to another list drops its mapping, leaves Home Assistant alone and
  records the item in `ha_sync_unlinked`, so it is never imported back as a duplicate. Flagging the
  same kbase item for that list again links it back; a task item removed from Home Assistant is
  forgotten. An import never overwrites an existing kbase event.

## Run

`KBASE_HA_SYNC_INTERVAL_SECONDS` (default 300; `0` turns the sync off). The loop starts with the server and idles while the
`homeassistant` connector is not configured. Tokens never appear in errors or logs.

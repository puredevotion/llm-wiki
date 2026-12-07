package domain

import "time"

// Kinds of item that sync with Home Assistant.
const (
	HASyncTask  = "task"  // a task and a todo item
	HASyncEvent = "event" // a timeline event and a calendar event
)

// States of a HASyncItem.
const (
	HASyncSynced    = "synced"
	HASyncKBDeleted = "kb_deleted" // removed in kbase; kept in Home Assistant and surfaced
	HASyncHADeleted = "ha_deleted" // removed in Home Assistant; kept in kbase and surfaced
)

// HASyncItem maps one kbase item to its Home Assistant counterpart and holds the snapshot used to
// detect changes: Home Assistant todo items and calendar events carry no usable modified time, so
// the sync compares content hashes with the ones it saw last.
type HASyncItem struct {
	Kind         string // HASyncTask or HASyncEvent
	KBID         string
	HAEntity     string // todo or calendar entity id
	HAUID        string
	KBHash       string    // content hash of the kbase side at the last sync
	HAHash       string    // content hash of the Home Assistant side at the last sync
	KBUpdatedAt  time.Time // kbase updated_at (or observation time) at the last sync
	HAObservedAt time.Time // when the sync last saw the Home Assistant side change
	State        string
	Note         string
	LastSyncedAt time.Time
	// Title of the kbase item, filled only by HASyncService.Marked for display; not stored.
	Title string
}

// HASyncUnlinked remembers a Home Assistant item whose kbase item stopped syncing with it (it was
// unflagged or moved to another list or calendar). The item is left alone in Home Assistant and is
// never imported into kbase again; flagging the same kbase item for that entity links it back.
type HASyncUnlinked struct {
	Kind       string // HASyncTask or HASyncEvent
	HAEntity   string
	HAUID      string
	KBID       string // the kbase item it belonged to
	UnlinkedAt time.Time
}

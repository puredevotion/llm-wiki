package connectors

import (
	"context"
	"sync"
	"testing"

	"llm-wiki/apps/backend/internal/services"
)

var _ services.SignalDrain = (*SignalBridge)(nil)

type recSent struct {
	mu   sync.Mutex
	rows []string
}

func (r *recSent) RecordSent(_ context.Context, channel, chat, text string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rows = append(r.rows, channel+"|"+chat+"|"+text)
	return nil
}

const grp = "group.Zm9vYmFyYmF6cXV4Zm9vYmFyYmF6cXV4Zm9vYmFyYmE="

func TestSignalSendIsRecordedPerRecipient(t *testing.T) {
	var sends int32
	srv := signalServer(t, &sends)
	b := NewSignalBridge(creds(srv.URL))
	rec := &recSent{}
	b.WithRecorder(rec)
	if err := b.Send(context.Background(), []string{"+31600000001", grp}, "hoi"); err != nil {
		t.Fatal(err)
	}
	if len(rec.rows) != 2 || rec.rows[0] != "signal|+31600000001|hoi" || rec.rows[1] != "signal|"+grp+"|hoi" {
		t.Fatalf("%v", rec.rows)
	}
	if err := b.Send(context.Background(), []string{"bad"}, "x"); err == nil || len(rec.rows) != 2 {
		t.Fatalf("a rejected send is not recorded: %v %v", err, rec.rows)
	}
}

func TestDrainReadsTheBridge(t *testing.T) {
	srv := signalServer(t, new(int32))
	b := NewSignalBridge(creds(srv.URL))
	d, err := b.Drain(context.Background(), 10, 0)
	if err != nil || len(d) != 1 || d[0].From != "+31600000001" {
		t.Fatalf("%+v %v", d, err)
	}
}

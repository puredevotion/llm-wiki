package services

import (
	"context"
	"errors"
	"testing"

	"llm-wiki/apps/backend/internal/domain"
)

type fakeActivityQuery struct {
	got domain.EventFilter
	out []*domain.Activity
	err error
}

func (f *fakeActivityQuery) Query(_ context.Context, fl domain.EventFilter) ([]*domain.Activity, error) {
	f.got = fl
	return f.out, f.err
}

func TestActivityServiceNormalisesFilter(t *testing.T) {
	q := &fakeActivityQuery{}
	svc := NewActivityService(q)
	out, err := svc.List(context.Background(), domain.EventFilter{Entity: " z1 ", ActorID: " a ", Limit: 9999})
	if err != nil || out == nil || len(out) != 0 {
		t.Fatalf("nil result must become an empty list: %v %v", out, err)
	}
	if q.got.Entity != "z1" || q.got.ActorID != "a" || q.got.Limit != 500 {
		t.Fatalf("filter: %+v", q.got)
	}
	if _, _ = svc.List(context.Background(), domain.EventFilter{}); q.got.Limit != 50 {
		t.Fatalf("default limit: %d", q.got.Limit)
	}
}

func TestActivityServicePropagatesErrors(t *testing.T) {
	svc := NewActivityService(&fakeActivityQuery{err: errors.New("down")})
	if _, err := svc.List(context.Background(), domain.EventFilter{}); err == nil {
		t.Fatal("expected error")
	}
}

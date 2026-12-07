package homeassistant

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeTodo is a tiny todo entity behind the REST service API.
type fakeTodo struct {
	mu    sync.Mutex
	items []TodoItem
	calls []string
	seq   int
	fail  string // service name that answers 500
}

func (f *fakeTodo) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		svc := strings.TrimPrefix(r.URL.Path, "/api/services/todo/")
		f.calls = append(f.calls, svc)
		if svc == f.fail {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch svc {
		case "get_items":
			if _, ok := r.URL.Query()["return_response"]; !ok {
				t.Errorf("get_items must ask for the response")
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"changed_states":   []any{},
				"service_response": map[string]any{body["entity_id"].(string): map[string]any{"items": f.items}},
			})
		case "add_item":
			f.seq++
			it := TodoItem{UID: "u" + string(rune('0'+f.seq)), Summary: body["item"].(string), Status: "needs_action"}
			if d, ok := body["description"].(string); ok {
				it.Description = d
			}
			f.items = append(f.items, it)
			_, _ = w.Write([]byte("[]"))
		case "update_item":
			for i := range f.items {
				if f.items[i].UID == body["item"] {
					if v, ok := body["rename"].(string); ok {
						f.items[i].Summary = v
					}
					if v, ok := body["status"].(string); ok {
						f.items[i].Status = v
					}
					if v, ok := body["description"].(string); ok {
						f.items[i].Description = v
					}
				}
			}
			_, _ = w.Write([]byte("[]"))
		case "remove_item":
			var keep []TodoItem
			for _, it := range f.items {
				if it.UID != body["item"] {
					keep = append(keep, it)
				}
			}
			f.items = keep
			_, _ = w.Write([]byte("[]"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

func newTodoClient(t *testing.T, f *fakeTodo) *Client {
	srv := httptest.NewServer(f.handler(t))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "tok")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestTodoLifecycle(t *testing.T) {
	f := &fakeTodo{}
	c := newTodoClient(t, f)
	ctx := context.Background()
	uid, err := c.AddTodoItem(ctx, "todo.house_tasks", "Walk Lucy", "morning")
	if err != nil || uid == "" {
		t.Fatalf("add: %q %v", uid, err)
	}
	items, err := c.TodoItems(ctx, "todo.house_tasks")
	if err != nil || len(items) != 1 || items[0].Summary != "Walk Lucy" || items[0].Description != "morning" || items[0].UID != uid {
		t.Fatalf("items: %+v %v", items, err)
	}
	// Adding a second item with the same summary must return the new uid, not the old one.
	uid2, err := c.AddTodoItem(ctx, "todo.house_tasks", "Walk Lucy", "")
	if err != nil || uid2 == uid {
		t.Fatalf("second add: %q (first %q) %v", uid2, uid, err)
	}
	title, desc := "Walk Lucy twice", "evening"
	if err := c.UpdateTodoItem(ctx, "todo.house_tasks", uid, TodoUpdate{Summary: &title, Description: &desc, Status: "completed"}); err != nil {
		t.Fatal(err)
	}
	items, _ = c.TodoItems(ctx, "todo.house_tasks")
	if items[0].Summary != title || items[0].Status != "completed" || items[0].Description != desc {
		t.Errorf("update not applied: %+v", items[0])
	}
	if err := c.RemoveTodoItem(ctx, "todo.house_tasks", uid); err != nil {
		t.Fatal(err)
	}
	if items, _ = c.TodoItems(ctx, "todo.house_tasks"); len(items) != 1 {
		t.Errorf("remove failed: %+v", items)
	}
}

func TestTodoValidationAndErrors(t *testing.T) {
	f := &fakeTodo{}
	c := newTodoClient(t, f)
	ctx := context.Background()
	if _, err := c.TodoItems(ctx, "light.kitchen"); err == nil {
		t.Error("non-todo entity must be rejected")
	}
	if _, err := c.TodoItems(ctx, "../x"); err == nil {
		t.Error("bad entity must be rejected")
	}
	if _, err := c.AddTodoItem(ctx, "todo.a", " ", ""); err == nil {
		t.Error("empty summary must be rejected")
	}
	if err := c.UpdateTodoItem(ctx, "todo.a", "", TodoUpdate{}); err == nil {
		t.Error("empty uid must be rejected")
	}
	if err := c.UpdateTodoItem(ctx, "todo.a", "u1", TodoUpdate{Status: "bogus"}); err == nil {
		t.Error("bad status must be rejected")
	}
	if err := c.RemoveTodoItem(ctx, "todo.a", ""); err == nil {
		t.Error("empty uid must be rejected")
	}
	f.fail = "get_items"
	if _, err := c.TodoItems(ctx, "todo.a"); err == nil || strings.Contains(err.Error(), "tok") {
		t.Errorf("want sanitized error, got %v", err)
	}
	f.fail = "add_item"
	if _, err := c.AddTodoItem(ctx, "todo.a", "x", ""); err == nil {
		t.Error("add failure must surface")
	}
	f.fail = "update_item"
	if err := c.UpdateTodoItem(ctx, "todo.a", "u1", TodoUpdate{Status: "completed"}); err == nil {
		t.Error("update failure must surface")
	}
	f.fail = "remove_item"
	if err := c.RemoveTodoItem(ctx, "todo.a", "u1"); err == nil {
		t.Error("remove failure must surface")
	}
}

func TestTodoItemsMissingEntityInResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"service_response":{}}`))
	}))
	defer srv.Close()
	c, _ := New(srv.URL, "tok")
	if _, err := c.TodoItems(context.Background(), "todo.a"); err == nil {
		t.Error("an answer without the entity must be an error")
	}
}

func TestAddTodoItemUnknownUID(t *testing.T) {
	// The add succeeds but the item never shows up in the list.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "get_items") {
			_, _ = w.Write([]byte(`{"service_response":{"todo.a":{"items":[]}}}`))
			return
		}
		_, _ = w.Write([]byte("[]"))
	}))
	defer srv.Close()
	c, _ := New(srv.URL, "tok")
	if _, err := c.AddTodoItem(context.Background(), "todo.a", "x", ""); err == nil {
		t.Error("expected an error when the new item cannot be found")
	}
}

func TestTodoSupportsDescription(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/states/todo.house_tasks":
			_, _ = w.Write([]byte(`{"entity_id":"todo.house_tasks","state":"2","attributes":{"supported_features":79}}`))
		case "/api/states/todo.shopping_list":
			_, _ = w.Write([]byte(`{"entity_id":"todo.shopping_list","state":"2","attributes":{"supported_features":15}}`))
		case "/api/states/todo.bare":
			_, _ = w.Write([]byte(`{"entity_id":"todo.bare","state":"0","attributes":{}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c, _ := New(srv.URL, "tok")
	ctx := context.Background()
	for entity, want := range map[string]bool{"todo.house_tasks": true, "todo.shopping_list": false, "todo.bare": false} {
		got, err := c.TodoSupportsDescription(ctx, entity)
		if err != nil || got != want {
			t.Errorf("%s: got %v %v want %v", entity, got, err, want)
		}
	}
	if _, err := c.TodoSupportsDescription(ctx, "todo.missing"); err == nil {
		t.Error("a missing entity must fail")
	}
	if _, err := c.TodoSupportsDescription(ctx, "light.x"); err == nil {
		t.Error("a non-todo entity must be refused")
	}
}

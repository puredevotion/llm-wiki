package homeassistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

// Todo item statuses used by Home Assistant.
const (
	TodoNeedsAction = "needs_action"
	TodoCompleted   = "completed"
)

var todoEntityRe = regexp.MustCompile(`^todo\.[a-z0-9_]+$`)

// TodoItem is one item of a todo entity. Home Assistant keeps no modified time for it.
type TodoItem struct {
	UID         string `json:"uid"`
	Summary     string `json:"summary"`
	Status      string `json:"status"`
	Description string `json:"description,omitempty"`
}

// TodoUpdate changes only the fields that are set (Status empty = unchanged).
type TodoUpdate struct {
	Summary     *string
	Description *string
	Status      string
}

func checkTodoEntity(entity string) error {
	if !todoEntityRe.MatchString(entity) {
		return fmt.Errorf("home assistant: invalid todo entity %q", entity)
	}
	return nil
}

// TodoItems lists every item (open and completed) of a todo entity.
func (c *Client) TodoItems(ctx context.Context, entity string) ([]TodoItem, error) {
	if err := checkTodoEntity(entity); err != nil {
		return nil, err
	}
	body, _ := json.Marshal(map[string]any{"entity_id": entity})
	var out struct {
		Response map[string]struct {
			Items []TodoItem `json:"items"`
		} `json:"service_response"`
	}
	if err := c.do(ctx, http.MethodPost, "/api/services/todo/get_items?return_response", body, &out); err != nil {
		return nil, err
	}
	got, ok := out.Response[entity]
	if !ok {
		return nil, fmt.Errorf("home assistant: no items in the answer for %s", entity)
	}
	return got.Items, nil
}

// AddTodoItem adds an item and returns its uid. Home Assistant does not return the uid of a new
// item, so the list is read before and after and the new uid is the one that was not there before.
func (c *Client) AddTodoItem(ctx context.Context, entity, summary, description string) (string, error) {
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return "", errors.New("home assistant: todo summary is required")
	}
	before, err := c.TodoItems(ctx, entity)
	if err != nil {
		return "", err
	}
	known := make(map[string]bool, len(before))
	for _, it := range before {
		known[it.UID] = true
	}
	data := map[string]any{"entity_id": entity, "item": summary}
	if description != "" {
		data["description"] = description
	}
	if err := c.todoService(ctx, "add_item", data); err != nil {
		return "", err
	}
	after, err := c.TodoItems(ctx, entity)
	if err != nil {
		return "", err
	}
	for _, it := range after {
		if !known[it.UID] && it.Summary == summary {
			return it.UID, nil
		}
	}
	return "", errors.New("home assistant: the added todo item was not found afterwards")
}

// UpdateTodoItem changes an item identified by uid.
func (c *Client) UpdateTodoItem(ctx context.Context, entity, uid string, u TodoUpdate) error {
	if err := checkTodoEntity(entity); err != nil {
		return err
	}
	if uid == "" {
		return errors.New("home assistant: todo uid is required")
	}
	data := map[string]any{"entity_id": entity, "item": uid}
	if u.Summary != nil {
		s := strings.TrimSpace(*u.Summary)
		if s == "" {
			return errors.New("home assistant: todo summary must not be empty")
		}
		data["rename"] = s
	}
	if u.Description != nil {
		data["description"] = *u.Description
	}
	switch u.Status {
	case "":
	case TodoNeedsAction, TodoCompleted:
		data["status"] = u.Status
	default:
		return fmt.Errorf("home assistant: invalid todo status %q", u.Status)
	}
	return c.todoService(ctx, "update_item", data)
}

// RemoveTodoItem deletes an item. The sync never calls this on its own: a deletion on one side is
// surfaced, not propagated.
func (c *Client) RemoveTodoItem(ctx context.Context, entity, uid string) error {
	if err := checkTodoEntity(entity); err != nil {
		return err
	}
	if uid == "" {
		return errors.New("home assistant: todo uid is required")
	}
	return c.todoService(ctx, "remove_item", map[string]any{"entity_id": entity, "item": uid})
}

func (c *Client) todoService(ctx context.Context, service string, data map[string]any) error {
	if err := checkTodoEntity(fmt.Sprint(data["entity_id"])); err != nil {
		return err
	}
	body, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("home assistant: encode todo request: %w", err)
	}
	return c.do(ctx, http.MethodPost, "/api/services/todo/"+service, body, nil)
}

// todoFeatureSetDescription is TodoListEntityFeature.SET_DESCRIPTION_ON_ITEM.
const todoFeatureSetDescription = 64

// TodoSupportsDescription reports whether a todo entity accepts item descriptions. Lists without
// the feature (for example the built-in Shopping List) reject any add or update that carries a
// description.
func (c *Client) TodoSupportsDescription(ctx context.Context, entity string) (bool, error) {
	if err := checkTodoEntity(entity); err != nil {
		return false, err
	}
	st, err := c.State(ctx, entity)
	if err != nil {
		return false, err
	}
	f, _ := st.Attributes["supported_features"].(float64)
	return int(f)&todoFeatureSetDescription != 0, nil
}

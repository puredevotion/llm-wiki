package mcp

import "testing"

func TestTaskPatchFromHAList(t *testing.T) {
	p, err := taskPatchFrom(ManageTaskInput{HAList: "todo.house_tasks"})
	if err != nil || p.HAList == nil || *p.HAList != "todo.house_tasks" {
		t.Fatalf("set: %+v %v", p, err)
	}
	p, err = taskPatchFrom(ManageTaskInput{Clear: []string{"ha_list"}})
	if err != nil || p.HAList == nil || *p.HAList != "" {
		t.Fatalf("clear: %+v %v", p, err)
	}
	p, _ = taskPatchFrom(ManageTaskInput{})
	if p.HAList != nil {
		t.Errorf("unset must leave ha_list alone")
	}
}

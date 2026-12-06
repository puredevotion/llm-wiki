package rest

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/services"
)

// Capabilities guarding the project and task routes.
const (
	capTasksRead     = "kb.tasks:read"
	capTasksWrite    = "kb.tasks:write"
	capProjectsRead  = "kb.projects:read"
	capProjectsWrite = "kb.projects:write"
	maxTaskBodyBytes = 64 << 10
	maxMoveBodyBytes = 4 << 10
)

// WithTasks enables the project, task and overview routes. Every route goes
// through the capability guard and audit like the rest of /api/v1.
func (s *Server) WithTasks(projects *services.ProjectService, tasks *services.TaskService, overview *services.OverviewService) *Server {
	s.projectSvc, s.taskSvc, s.overviewSvc = projects, tasks, overview
	return s
}

func (s *Server) registerTaskRoutes(mux *http.ServeMux) {
	if s.projectSvc == nil || s.taskSvc == nil || s.overviewSvc == nil {
		return
	}
	mux.HandleFunc("GET /api/v1/projects", s.guard(capProjectsRead, s.listProjects))
	mux.HandleFunc("POST /api/v1/projects", s.guard(capProjectsWrite, s.createProject))
	mux.HandleFunc("GET /api/v1/projects/{id}", s.guard(capProjectsRead, s.getProject))
	mux.HandleFunc("PATCH /api/v1/projects/{id}", s.guard(capProjectsWrite, s.patchProject))
	mux.HandleFunc("GET /api/v1/tasks", s.guard(capTasksRead, s.listTasks))
	mux.HandleFunc("POST /api/v1/tasks", s.guard(capTasksWrite, s.createTask))
	mux.HandleFunc("GET /api/v1/tasks/{id}", s.guard(capTasksRead, s.getTask))
	mux.HandleFunc("PATCH /api/v1/tasks/{id}", s.guard(capTasksWrite, s.patchTask))
	mux.HandleFunc("POST /api/v1/tasks/{id}/move", s.guard(capTasksWrite, s.moveTask))
	mux.HandleFunc("GET /api/v1/overview", s.guard(capTasksRead, s.getOverview))
}

// taskError maps service errors to HTTP statuses. Unexpected errors are logged
// and answered with a generic 500.
func (s *Server) taskError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, domain.ErrInvalidInput):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, domain.ErrNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, domain.ErrConflict):
		http.Error(w, err.Error(), http.StatusConflict)
	default:
		s.logger.Error("task api failed", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
	}
}

func decodeBody(w http.ResponseWriter, r *http.Request, limit int64, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit)).Decode(v); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return false
	}
	return true
}

func writeJSONStatus(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) listProjects(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := s.projectSvc.List(r.Context(), domain.ProjectStatus(r.URL.Query().Get("status")), limit)
	if err != nil {
		s.taskError(w, err)
		return
	}
	if list == nil {
		list = []*domain.Project{}
	}
	writeJSON(w, list)
}

func (s *Server) createProject(w http.ResponseWriter, r *http.Request) {
	var in services.NewProject
	if !decodeBody(w, r, maxTaskBodyBytes, &in) {
		return
	}
	p, err := s.projectSvc.Create(r.Context(), in)
	if err != nil {
		s.taskError(w, err)
		return
	}
	writeJSONStatus(w, http.StatusCreated, p)
}

func (s *Server) getProject(w http.ResponseWriter, r *http.Request) {
	p, err := s.projectSvc.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		s.taskError(w, err)
		return
	}
	writeJSON(w, p)
}

func (s *Server) patchProject(w http.ResponseWriter, r *http.Request) {
	var patch services.ProjectPatch
	if !decodeBody(w, r, maxTaskBodyBytes, &patch) {
		return
	}
	p, err := s.projectSvc.Update(r.Context(), r.PathValue("id"), patch)
	if err != nil {
		s.taskError(w, err)
		return
	}
	writeJSON(w, p)
}

func (s *Server) listTasks(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	list, err := s.taskSvc.List(r.Context(), services.TaskQuery{
		Status: domain.TaskStatus(q.Get("status")), ProjectID: q.Get("project_id"),
		Assignee: q.Get("assignee"), DueBefore: q.Get("due_before"), Limit: limit,
	})
	if err != nil {
		s.taskError(w, err)
		return
	}
	if list == nil {
		list = []*domain.Task{}
	}
	writeJSON(w, list)
}

func (s *Server) createTask(w http.ResponseWriter, r *http.Request) {
	var in services.NewTask
	if !decodeBody(w, r, maxTaskBodyBytes, &in) {
		return
	}
	t, err := s.taskSvc.Create(r.Context(), in)
	if err != nil {
		s.taskError(w, err)
		return
	}
	writeJSONStatus(w, http.StatusCreated, t)
}

func (s *Server) getTask(w http.ResponseWriter, r *http.Request) {
	t, err := s.taskSvc.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		s.taskError(w, err)
		return
	}
	writeJSON(w, t)
}

func (s *Server) patchTask(w http.ResponseWriter, r *http.Request) {
	var patch services.TaskPatch
	if !decodeBody(w, r, maxTaskBodyBytes, &patch) {
		return
	}
	t, err := s.taskSvc.Update(r.Context(), r.PathValue("id"), patch)
	if err != nil {
		s.taskError(w, err)
		return
	}
	writeJSON(w, t)
}

// moveTask handles POST /api/v1/tasks/{id}/move {status, position}. Without a
// position the task goes to the end of the target column.
func (s *Server) moveTask(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Status   domain.TaskStatus `json:"status"`
		Position *float64          `json:"position"`
	}
	if !decodeBody(w, r, maxMoveBodyBytes, &body) {
		return
	}
	if body.Status == "" {
		http.Error(w, "invalid input: status is required", http.StatusBadRequest)
		return
	}
	var (
		t   *domain.Task
		err error
	)
	if body.Position == nil {
		t, err = s.taskSvc.Update(r.Context(), r.PathValue("id"), services.TaskPatch{Status: &body.Status})
	} else {
		t, err = s.taskSvc.Move(r.Context(), r.PathValue("id"), body.Status, *body.Position)
	}
	if err != nil {
		s.taskError(w, err)
		return
	}
	writeJSON(w, t)
}

func (s *Server) getOverview(w http.ResponseWriter, r *http.Request) {
	o, err := s.overviewSvc.Overview(r.Context())
	if err != nil {
		s.taskError(w, err)
		return
	}
	writeJSON(w, o)
}

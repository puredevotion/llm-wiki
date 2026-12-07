package mcp

import (
	"context"
	"fmt"
	"log/slog"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/services"
)

type IdentityAction string

const (
	ActionCreateActor IdentityAction = "create_actor"
	ActionCreateTeam  IdentityAction = "create_team"
	ActionAddMember   IdentityAction = "add_member"
	ActionSetManager  IdentityAction = "set_manager"
	ActionSetEmployer IdentityAction = "set_employer"
)

type IdentityInput struct {
	Token  string         `json:"token,omitempty" jsonschema:"optional agent api token; not needed when the request carries a Bearer header"`
	Action IdentityAction `json:"action" jsonschema:"create_actor, create_team, add_member, set_manager or set_employer"`

	Actor *ActorInput `json:"actor,omitempty" jsonschema:"required for create_actor: the person, agent or service to create"`
	Team  *TeamInput  `json:"team,omitempty" jsonschema:"required for create_team: the team to create or update"`

	TeamID   string `json:"team_id,omitempty" jsonschema:"required for add_member: ID of the team"`
	ActorID  string `json:"actor_id,omitempty" jsonschema:"required for add_member, set_manager and set_employer: ID of the member (add_member), of the person being managed (set_manager) or of the person who works at the company (set_employer)"`
	TargetID string `json:"target_id,omitempty" jsonschema:"required for set_manager: ID of the manager (set_manager) or of the company (set_employer)"`
	Role     string `json:"role,omitempty" jsonschema:"add_member only: role in the team, for example member or lead; defaults to member"`
}

// ActorInput is the MCP-facing shape of an actor.
type ActorInput struct {
	ID          string         `json:"id,omitempty" jsonschema:"optional; generated when omitted"`
	Kind        string         `json:"kind" jsonschema:"one of person, agent, service"`
	DisplayName string         `json:"display_name" jsonschema:"human-readable name"`
	Metadata    map[string]any `json:"metadata,omitempty" jsonschema:"optional free-form attributes"`
	CompanyID   string         `json:"company_id,omitempty" jsonschema:"optional ID of the company the person works at; creates a WORKS_AT link in the graph"`
}

// TeamInput is the MCP-facing shape of a team.
type TeamInput struct {
	ID       string         `json:"id,omitempty" jsonschema:"optional; generated when omitted"`
	OrgID    string         `json:"org_id,omitempty" jsonschema:"optional ID of the owning organization"`
	Name     string         `json:"name" jsonschema:"team name"`
	Metadata map[string]any `json:"metadata,omitempty" jsonschema:"optional free-form attributes"`
}

var validActorKinds = map[string]bool{"person": true, "agent": true, "service": true}

type IdentityOutput struct {
	ID     string `json:"id,omitempty"`
	Status string `json:"status"`
}

func registerIdentityTools(server *mcpsdk.Server, logger *slog.Logger, idSvc *services.IdentityService, agentToken string) {
	mcpsdk.AddTool(server, &mcpsdk.Tool{
		Name:        "kb.manage_identity",
		Annotations: toolAnnotations("Manage people, agents and teams", false),
		Description: "Create and link people, agents and teams. Actions: create_actor (needs actor), create_team (needs team), add_member (needs team_id, actor_id), set_manager (needs actor_id, target_id), set_employer (needs actor_id, target_id = company ID: links a person to the company they work at). create_actor also accepts actor.company_id. Returns the new ID and a status.",
	}, identityToolHandler(logger, idSvc, agentToken))
}

func identityToolHandler(logger *slog.Logger, idSvc *services.IdentityService, agentToken string) func(context.Context, *mcpsdk.CallToolRequest, IdentityInput) (*mcpsdk.CallToolResult, IdentityOutput, error) {
	return func(ctx context.Context, req *mcpsdk.CallToolRequest, input IdentityInput) (*mcpsdk.CallToolResult, IdentityOutput, error) {
		if !authorized(ctx, input.Token, agentToken) {
			return nil, IdentityOutput{}, fmt.Errorf("unauthorized: invalid agent token")
		}

		switch input.Action {
		case ActionCreateActor:
			if input.Actor == nil {
				return nil, IdentityOutput{}, fmt.Errorf("missing actor data")
			}
			if input.Actor.DisplayName == "" {
				return nil, IdentityOutput{}, fmt.Errorf("actor.display_name is required")
			}
			if !validActorKinds[input.Actor.Kind] {
				return nil, IdentityOutput{}, fmt.Errorf("actor.kind must be one of person, agent, service")
			}
			actor := &domain.Actor{ID: input.Actor.ID, Kind: input.Actor.Kind, DisplayName: input.Actor.DisplayName, Metadata: input.Actor.Metadata, CompanyID: input.Actor.CompanyID}
			if err := idSvc.CreateActor(ctx, actor); err != nil {
				return nil, IdentityOutput{}, err
			}
			return &mcpsdk.CallToolResult{}, IdentityOutput{ID: actor.ID, Status: "actor_created"}, nil

		case ActionCreateTeam:
			if input.Team == nil {
				return nil, IdentityOutput{}, fmt.Errorf("missing team data")
			}
			if input.Team.Name == "" {
				return nil, IdentityOutput{}, fmt.Errorf("team.name is required")
			}
			team := &domain.Team{ID: input.Team.ID, OrgID: input.Team.OrgID, Name: input.Team.Name, Metadata: input.Team.Metadata}
			if err := idSvc.UpsertTeam(ctx, team); err != nil {
				return nil, IdentityOutput{}, err
			}
			return &mcpsdk.CallToolResult{}, IdentityOutput{ID: team.ID, Status: "team_created"}, nil

		case ActionAddMember:
			if input.TeamID == "" || input.ActorID == "" {
				return nil, IdentityOutput{}, fmt.Errorf("team_id and actor_id are required")
			}
			if err := idSvc.AddTeamMember(ctx, input.TeamID, input.ActorID, input.Role); err != nil {
				return nil, IdentityOutput{}, err
			}
			return &mcpsdk.CallToolResult{}, IdentityOutput{Status: "member_added"}, nil

		case ActionSetManager:
			if input.ActorID == "" || input.TargetID == "" {
				return nil, IdentityOutput{}, fmt.Errorf("actor_id and target_id are required")
			}
			if err := idSvc.SetManager(ctx, input.ActorID, input.TargetID); err != nil {
				return nil, IdentityOutput{}, err
			}
			return &mcpsdk.CallToolResult{}, IdentityOutput{Status: "manager_set"}, nil

		case ActionSetEmployer:
			if input.ActorID == "" || input.TargetID == "" {
				return nil, IdentityOutput{}, fmt.Errorf("actor_id and target_id (company id) are required")
			}
			if err := idSvc.SetEmployer(ctx, input.ActorID, input.TargetID); err != nil {
				return nil, IdentityOutput{}, err
			}
			return &mcpsdk.CallToolResult{}, IdentityOutput{Status: "employer_set"}, nil

		default:
			return nil, IdentityOutput{}, fmt.Errorf("unsupported action: %s", input.Action)
		}
	}
}

package mcp

import (
	"context"
	"fmt"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/services"
)

// WithFeeds serves kb.import_feed and kb.manage_company. They go through the
// same gate (grants, approvals, audit) as every other tool.
func WithFeeds(companies *services.CompanyService, feeds *services.FeedImportService) Option {
	return func(o *options) { o.companies, o.feeds = companies, feeds }
}

// Actions of kb.manage_company (get and list are shared with projects).
const actionUpsert = "upsert"

type ImportFeedInput struct {
	Token     string                 `json:"token,omitempty" jsonschema:"optional agent api token; not needed when the request carries a Bearer header"`
	Feed      string                 `json:"feed" jsonschema:"feed (report) name, for example CRE Weekly; events go into the project with this name (created when missing)"`
	Window    services.FeedWindow    `json:"window" jsonschema:"period the report covers, start and end as YYYY-MM-DD"`
	Events    []services.FeedEvent   `json:"events,omitempty" jsonschema:"news items (max 500): title, occurred_at (YYYY-MM-DD or RFC3339), summary, category, area, companies [{name, role}], source_url, source_name, optional external_id"`
	Companies []services.FeedCompany `json:"companies,omitempty" jsonschema:"company profiles (max 1000): name, country, sector, website, description, parent (name)"`
}

type ManageCompanyInput struct {
	Token       string   `json:"token,omitempty" jsonschema:"optional agent api token; not needed when the request carries a Bearer header"`
	Action      string   `json:"action" jsonschema:"upsert, get or list"`
	Company     string   `json:"company,omitempty" jsonschema:"get only: company ID or any spelling of its name"`
	Name        string   `json:"name,omitempty" jsonschema:"required for upsert: company name; other spellings of a known company merge into its profile"`
	Country     string   `json:"country,omitempty" jsonschema:"upsert: country"`
	Sector      string   `json:"sector,omitempty" jsonschema:"upsert: sector or industry"`
	Website     string   `json:"website,omitempty" jsonschema:"upsert: http(s) URL"`
	Description string   `json:"description,omitempty" jsonschema:"upsert: short description"`
	Aliases     []string `json:"aliases,omitempty" jsonschema:"upsert: other spellings"`
	Parent      string   `json:"parent,omitempty" jsonschema:"upsert: parent company name (created as a bare profile when unknown)"`
	Query       string   `json:"query,omitempty" jsonschema:"list only: optional filter on name or alias"`
	Limit       int      `json:"limit,omitempty" jsonschema:"list: maximum companies (default 100, max 500); get: maximum related events (default 50)"`
}

type ManageCompanyOutput struct {
	Status    string                   `json:"status" jsonschema:"company_upserted or success"`
	Company   *domain.Company          `json:"company,omitempty" jsonschema:"the company (upsert)"`
	Changes   []services.CompanyChange `json:"changes,omitempty" jsonschema:"profiles the upsert created, updated or left unchanged (parent first)"`
	Profile   *services.CompanyProfile `json:"profile,omitempty" jsonschema:"get: company with parent, subsidiaries and related events newest first"`
	Companies []*domain.Company        `json:"companies,omitempty" jsonschema:"list: matching companies by name"`
}

func registerFeedTools(server *mcpsdk.Server, o options, agentToken string) {
	if o.companies == nil || o.feeds == nil {
		return
	}
	ann := toolAnnotations("Import a news feed", false)
	ann.IdempotentHint = true
	mcpsdk.AddTool(server, &mcpsdk.Tool{
		Name:        "kb.import_feed",
		Annotations: ann,
		Description: "Import a curated news feed (weekly report) in one call: every event becomes a timeline event of kind news in the project named after the feed, linked to company profiles (created or merged; legal suffixes and case do not create duplicates). Idempotent: re-importing the same or overlapping weeks never duplicates (event ids derive from feed, date and title, or external_id). Bad items are reported in errors with their index; the rest is imported. Returns counts and the project_id.",
	}, importFeedHandler(o.feeds, agentToken))
	mcpsdk.AddTool(server, &mcpsdk.Tool{
		Name:        "kb.manage_company",
		Annotations: toolAnnotations("Manage company profiles", false),
		Description: "Company profiles (news actors). Actions: get (company: ID or any spelling of the name; returns profile, parent, subsidiaries and related news events newest first: use it for 'who is X' or 'what happened with X', together with kb.search), list (optional query, limit), upsert (needs name; optional country, sector, website, description, aliases, parent name; merges into an existing profile without erasing filled fields).",
	}, manageCompanyHandler(o.companies, agentToken))
}

func importFeedHandler(svc *services.FeedImportService, agentToken string) func(context.Context, *mcpsdk.CallToolRequest, ImportFeedInput) (*mcpsdk.CallToolResult, services.FeedImportResult, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in ImportFeedInput) (*mcpsdk.CallToolResult, services.FeedImportResult, error) {
		if !authorized(ctx, in.Token, agentToken) {
			return nil, services.FeedImportResult{}, fmt.Errorf("unauthorized: invalid agent token")
		}
		// No credential check is needed here: the input schema rejects any
		// property it does not declare (additionalProperties false), at every
		// depth, and none of the declared ones is credential-looking.
		res, err := svc.Import(ctx, services.FeedPayload{Feed: in.Feed, Window: in.Window, Events: in.Events, Companies: in.Companies})
		if err != nil {
			return nil, services.FeedImportResult{}, err
		}
		return nil, *res, nil
	}
}

func manageCompanyHandler(svc *services.CompanyService, agentToken string) func(context.Context, *mcpsdk.CallToolRequest, ManageCompanyInput) (*mcpsdk.CallToolResult, ManageCompanyOutput, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in ManageCompanyInput) (*mcpsdk.CallToolResult, ManageCompanyOutput, error) {
		if !authorized(ctx, in.Token, agentToken) {
			return nil, ManageCompanyOutput{}, fmt.Errorf("unauthorized: invalid agent token")
		}
		switch in.Action {
		case actionUpsert:
			c, changes, err := svc.Upsert(ctx, services.CompanyInput{Name: in.Name, Country: in.Country, Sector: in.Sector,
				Website: in.Website, Description: in.Description, Aliases: in.Aliases, Parent: in.Parent})
			return nil, ManageCompanyOutput{Status: "company_upserted", Company: c, Changes: changes}, err
		case actionGet:
			key := in.Company
			if key == "" {
				key = in.Name
			}
			prof, err := svc.Get(ctx, key, in.Limit)
			return nil, ManageCompanyOutput{Status: "success", Profile: prof}, err
		case actionList:
			list, err := svc.List(ctx, in.Query, in.Limit)
			return nil, ManageCompanyOutput{Status: "success", Companies: list}, err
		default:
			return nil, ManageCompanyOutput{}, fmt.Errorf("unsupported action: %s", in.Action)
		}
	}
}

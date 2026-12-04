// Package authz decides whether a role may perform an action, evaluated
// against a Rego policy (Open Policy Agent, embedded in-process — no
// separate OPA server/sidecar) rather than hardcoded in Go:
// internal/centralserver's requireAction asks this package "may role X
// perform action Y", the same question for every account kind (a human's
// session role, a service account's API key role, internal/userdb.Role)
// and every /v1 endpoint, reads included, instead of each handler
// consulting its own map of allowed roles. Changing who can do what is now a policy.rego edit,
// not a Go code change.
package authz

import (
	"context"
	_ "embed"
	"fmt"

	"github.com/open-policy-agent/opa/rego"

	"configblender/internal/userdb"
)

//go:embed policy.rego
var policySrc string

// Action names the operation being attempted — every gated
// internal/centralserver endpoint asks for exactly one of these.
type Action string

const (
	// ActionRead covers every read of configuration data: resolving a
	// Recipe (what a per-cluster controller does), listing/fetching Recipes
	// and their versions, listing Git sources (never their credentials).
	// Granted to every valid role, "read" included — the point of the gate
	// is that the caller is a known account, not which one.
	ActionRead         Action = "read"
	ActionRecipesWrite Action = "recipes:write"
	ActionSourcesWrite Action = "sources:write"
	// ActionUsersManage covers every /v1/users and /v1/service-accounts
	// endpoint, reads included — account management was never split into a
	// separate read permission, only admin may see the account list at all.
	ActionUsersManage Action = "users:manage"
	// ActionDatabaseBackup covers taking a backup of the whole database
	// (GET /v1/admin/backup). A backup holds every Git credential in clear,
	// every password and API-key hash and the session-signing key, so only
	// admin may take one — through policy.rego's blanket admin rule, no
	// other role is granted it.
	ActionDatabaseBackup Action = "database:backup"
)

// Authorizer evaluates policy.rego's allow rule. The query is compiled
// once (New), not recompiled per request.
type Authorizer struct {
	query rego.PreparedEvalQuery
}

// New compiles the embedded policy.
func New(ctx context.Context) (*Authorizer, error) {
	query, err := rego.New(
		rego.Query("data.configblender.authz.allow"),
		rego.Module("policy.rego", policySrc),
	).PrepareForEval(ctx)
	if err != nil {
		return nil, fmt.Errorf("authz: compiling policy: %w", err)
	}
	return &Authorizer{query: query}, nil
}

// Allowed reports whether role may perform action, per policy.rego.
func (a *Authorizer) Allowed(ctx context.Context, role userdb.Role, action Action) (bool, error) {
	results, err := a.query.Eval(ctx, rego.EvalInput(map[string]any{
		"role":   string(role),
		"action": string(action),
	}))
	if err != nil {
		return false, fmt.Errorf("authz: evaluating policy: %w", err)
	}
	if len(results) == 0 || len(results[0].Expressions) == 0 {
		return false, nil
	}
	allow, _ := results[0].Expressions[0].Value.(bool)
	return allow, nil
}

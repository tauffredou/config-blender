package configblender.authz

import rego.v1

# The one authorization policy for every gated endpoint on the central
# service, reads included, regardless of which auth method produced the caller's role
# (internal/userdb: human session login, service-account API key) —
# internal/authz.Authorizer evaluates this against {role, action} on every
# requireAction call (internal/centralserver). Keeping the grant here
# rather than in a Go map/switch is the point: changing who can do what is
# a policy edit, not a code change.
#
# input.role is one of internal/userdb.Role: "admin", "source-manager",
# "contributor", "read". input.action names the operation being
# attempted, matching internal/authz's Action constants one for one.

default allow := false

# admin is a strict superset of every other role — no action-specific rule
# needed for it, mirroring the "no hierarchy beyond RoleAdmin implicitly
# satisfying every check" invariant internal/userdb documents.
allow if input.role == "admin"

allow if {
	input.role == "contributor"
	input.action == "recipes:write"
}

allow if {
	input.role == "source-manager"
	input.action == "sources:write"
}

# "read" (resolve, Recipes list/content/versions, sources list) is open to
# every registered account, whatever its role: reading needs an identity,
# not a privilege. The roles are listed explicitly rather than "any role",
# so an unknown role string is still denied.
allow if {
	input.action == "read"
	input.role in {"read", "contributor", "source-manager"}
}

# "users:manage" (account management, /v1/users and /v1/service-accounts,
# reads included) has no rule beyond the blanket admin one above — no other
# role may touch it.

# "database:backup" (GET /v1/admin/backup: a copy of the whole database,
# Git credentials in clear and the session-signing key included) has no rule
# beyond the blanket admin one above either — no other role may take one.

# The "read" role is the floor of the RBAC model (internal/userdb.RoleRead):
# it grants the "read" action above and nothing else — it never appears in
# a write rule.

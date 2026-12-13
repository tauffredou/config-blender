package cli

import (
	"os/user"
	"strings"
)

// localAuthorPrefix marks a version written straight to a local database
// (`configblender put`/`rollback --db`) rather than through the central
// service. Account names only allow [a-zA-Z0-9_-] (internal/userdb), so a
// `local:` author can never be mistaken for a real account.
const localAuthorPrefix = "local:"

// currentOSUser is user.Current, swappable in tests.
var currentOSUser = user.Current

// LocalAuthor is the author recorded on a Recipe version written locally:
// `local:<OS username>`, or `local:unknown` when the OS user cannot be
// determined (docs/05-recipe-and-crd.md §5.2).
func LocalAuthor() string {
	u, err := currentOSUser()
	if err != nil || u == nil || strings.TrimSpace(u.Username) == "" {
		return localAuthorPrefix + "unknown"
	}
	return localAuthorPrefix + u.Username
}

// DisplayAuthor renders a version's author for a history listing: "—" for
// a version written before attribution existed (empty author).
func DisplayAuthor(author string) string {
	if author == "" {
		return "—"
	}
	return author
}

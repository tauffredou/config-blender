// Package cli holds the logic behind configblender's CLI subcommands,
// factored out of cmd/configblender/main.go so it can be tested without
// spawning a subprocess.
package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"

	"configblender/internal/centralclient"
	"configblender/internal/gitsourcedb"
	"configblender/internal/recipesource"
	"configblender/recipe"
	"configblender/recipedb"
	"configblender/resolve"
)

// RecipeStore is what `resolve`/`explain`/`list`/`get`/`history` need to
// consult Recipes — satisfied by a local internal/recipesource.Store or a
// remote internal/centralclient.Client (docs/05-recipe-and-crd.md §5.3:
// consultation works either way; creating/changing a Recipe is GitOps
// only for v1, so no equivalent write interface exists here — `put` and
// `rollback` go straight to internal/recipedb, local only).
type RecipeStore interface {
	Resolve(ctx context.Context, name string) (*resolve.Result, error)
	Get(ctx context.Context, name string) (*recipe.Spec, error)
	GetVersion(ctx context.Context, name string, version int) (*recipe.Spec, error)
	ListVersions(ctx context.Context, name string) ([]recipedb.VersionInfo, error)
	List(ctx context.Context) ([]string, error)
}

// APIKeyEnv names the environment variable holding a service account's API
// key (docs/05-recipe-and-crd.md §5.3ter) — the same variable the
// per-cluster controller reads (centralclient.APIKeyEnv). Every call made
// with --central-url carries it as "Authorization: Bearer <key>": the
// central service requires it for every call, reads included.
const APIKeyEnv = centralclient.APIKeyEnv

// Target is where a subcommand reads (and, for sources, writes): exactly
// one of a local Recipe database (DB) or the central service (CentralURL),
// mirroring cmd/manager's --recipe-db/--central-url split. CentralCA is an
// optional PEM file trusted, on top of the system roots, for an https://
// CentralURL signed by a private CA.
type Target struct {
	DB         string
	CentralURL string
	CentralCA  string
}

func (t Target) validate() error {
	if (t.DB == "") == (t.CentralURL == "") {
		return fmt.Errorf("exactly one of --db or --central-url must be set")
	}
	if t.CentralCA != "" && t.CentralURL == "" {
		return fmt.Errorf("--central-ca only applies with --central-url")
	}
	return nil
}

// newCentralClient builds the central service client for t, trusting
// t.CentralCA if set, authenticated with the API key from APIKeyEnv if
// there is one.
func newCentralClient(t Target) (*centralclient.Client, error) {
	httpClient, err := centralclient.NewHTTPClient(t.CentralCA)
	if err != nil {
		return nil, fmt.Errorf("--central-ca: %w", err)
	}
	client := centralclient.New(t.CentralURL, httpClient)
	if key := strings.TrimSpace(os.Getenv(APIKeyEnv)); key != "" {
		client.WithToken(key)
	}
	return client, nil
}

// explainAuth turns a central service 401 into an error that says what to
// do about it — set APIKeyEnv to a valid service account key — rather than
// leaving the user with a bare status code. Other errors pass through.
func explainAuth(err error) error {
	if !errors.Is(err, centralclient.ErrUnauthenticated) {
		return err
	}
	if strings.TrimSpace(os.Getenv(APIKeyEnv)) == "" {
		return fmt.Errorf("%w\nno API key was sent: set %s to a service account's API key (cbk_...) — an admin creates one in the webui's Users screen", err, APIKeyEnv)
	}
	return fmt.Errorf("%w\nthe API key was refused (unknown or revoked): set %s to a valid service account's API key (cbk_...), or ask an admin to rotate it", err, APIKeyEnv)
}

// openStore opens the Recipe store t names: a local database or a central
// service client.
func openStore(t Target) (RecipeStore, func() error, error) {
	if err := t.validate(); err != nil {
		return nil, nil, err
	}

	if t.CentralURL != "" {
		client, err := newCentralClient(t)
		if err != nil {
			return nil, nil, err
		}
		return client, func() error { return nil }, nil
	}

	store, err := recipesource.Open(t.DB)
	if err != nil {
		return nil, nil, err
	}
	return store, store.Close, nil
}

// ResolveRecipe resolves recipeName from a local database or the central
// service — the same path a controller's reconcile loop follows to produce
// a ConfigMap (docs/04-kubernetes.md), used here for `configblender
// resolve`/`explain` (docs/05-recipe-and-crd.md §5.3, consulted directly
// rather than as a second ConfigMap).
func ResolveRecipe(t Target, recipeName string) (*resolve.Result, error) {
	store, closeStore, err := openStore(t)
	if err != nil {
		return nil, err
	}
	defer closeStore()

	res, err := store.Resolve(context.Background(), recipeName)
	return res, explainAuth(err)
}

// ListRecipeNames returns every Recipe name known to a local database or
// the central service.
func ListRecipeNames(t Target) ([]string, error) {
	store, closeStore, err := openStore(t)
	if err != nil {
		return nil, err
	}
	defer closeStore()

	names, err := store.List(context.Background())
	return names, explainAuth(err)
}

// GetRecipeSpec returns the declarative Spec of recipeName — the latest
// version, or a specific one if version > 0 (docs/05-recipe-and-crd.md
// §5.3 — Vault-KV-v2-style history). Pairs with PutRecipe for an edit
// workflow: get, edit the YAML, put.
func GetRecipeSpec(t Target, recipeName string, version int) (*recipe.Spec, error) {
	store, closeStore, err := openStore(t)
	if err != nil {
		return nil, err
	}
	defer closeStore()

	ctx := context.Background()
	var spec *recipe.Spec
	if version > 0 {
		spec, err = store.GetVersion(ctx, recipeName, version)
	} else {
		spec, err = store.Get(ctx, recipeName)
	}
	return spec, explainAuth(err)
}

// ListRecipeVersions returns the version history of recipeName.
func ListRecipeVersions(t Target, recipeName string) ([]recipedb.VersionInfo, error) {
	store, closeStore, err := openStore(t)
	if err != nil {
		return nil, err
	}
	defer closeStore()

	versions, err := store.ListVersions(context.Background(), recipeName)
	return versions, explainAuth(err)
}

// SourceStore is what `source list`/`source put`/`source delete`/`source
// test` need — satisfied by a local internal/recipesource.Store (sharing
// the same bbolt file as Recipes) or a remote internal/centralclient.Client.
type SourceStore interface {
	ListSources(ctx context.Context) ([]gitsourcedb.GitSource, error)
	PutSource(ctx context.Context, name string, src *gitsourcedb.GitSource) error
	DeleteSource(ctx context.Context, name string) error
	TestSourceConnection(ctx context.Context, repo string, auth *gitsourcedb.Credentials) error
}

// openSourceStore opens the Git-source registry t names: a local
// database (the registry lives in the same file as Recipes) or a central
// service client.
func openSourceStore(t Target) (SourceStore, func() error, error) {
	if err := t.validate(); err != nil {
		return nil, nil, err
	}

	if t.CentralURL != "" {
		client, err := newCentralClient(t)
		if err != nil {
			return nil, nil, err
		}
		return client, func() error { return nil }, nil
	}

	store, err := recipesource.Open(t.DB)
	if err != nil {
		return nil, nil, err
	}
	return store, store.Close, nil
}

// ListSources returns every registered Git source from a local database or
// the central service.
func ListSources(t Target) ([]gitsourcedb.GitSource, error) {
	store, closeStore, err := openSourceStore(t)
	if err != nil {
		return nil, err
	}
	defer closeStore()

	sources, err := store.ListSources(context.Background())
	return sources, explainAuth(err)
}

// PutSource registers or replaces a Git source in a local database or the
// central service.
func PutSource(t Target, src *gitsourcedb.GitSource) error {
	store, closeStore, err := openSourceStore(t)
	if err != nil {
		return err
	}
	defer closeStore()

	return explainAuth(store.PutSource(context.Background(), src.Name, src))
}

// DeleteSource removes a Git source from a local database or the central
// service.
func DeleteSource(t Target, name string) error {
	store, closeStore, err := openSourceStore(t)
	if err != nil {
		return err
	}
	defer closeStore()

	return explainAuth(store.DeleteSource(context.Background(), name))
}

// TestSourceConnection checks that repo is reachable with auth (which may
// be nil, for unauthenticated access), against a local database or the
// central service — used by `configblender source test`, and independent
// of whether repo/auth are actually registered as a source yet.
func TestSourceConnection(t Target, repo string, auth *gitsourcedb.Credentials) error {
	store, closeStore, err := openSourceStore(t)
	if err != nil {
		return err
	}
	defer closeStore()

	return explainAuth(store.TestSourceConnection(context.Background(), repo, auth))
}

// LookupPath descends a dot-separated key path (e.g. "server.middlewares")
// into tree, as used by `configblender explain --key`. It returns
// (nil, false) if the path does not exist.
func LookupPath(tree map[string]any, path string) (any, bool) {
	var cur any = tree
	for _, part := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		v, ok := m[part]
		if !ok {
			return nil, false
		}
		cur = v
	}
	return cur, true
}

// PutRecipe reads a recipe.Spec from the YAML file at specPath and stores
// it under dbPath. Local only, deliberately: for v1 the only way to
// create or change a Recipe is GitOps (docs/05-recipe-and-crd.md §5.3) —
// applying a Spec file to the store directly, not a network write call.
func PutRecipe(dbPath, specPath string) error {
	data, err := os.ReadFile(specPath)
	if err != nil {
		return err
	}
	var spec recipe.Spec
	if err := yaml.Unmarshal(data, &spec); err != nil {
		return err
	}

	store, err := recipedb.Open(dbPath)
	if err != nil {
		return err
	}
	defer store.Close()

	return store.Put(&spec, LocalAuthor())
}

// RollbackRecipe restores an old version of recipeName as the new latest
// version (recipedb.Store.Rollback — history is never rewritten). Local
// only, same reasoning as PutRecipe: it is a write.
func RollbackRecipe(dbPath, recipeName string, version int) error {
	store, err := recipedb.Open(dbPath)
	if err != nil {
		return err
	}
	defer store.Close()

	return store.Rollback(recipeName, version, LocalAuthor())
}

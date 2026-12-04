// Package cli holds the logic behind configblender's CLI subcommands,
// factored out of cmd/configblender/main.go so it can be tested without
// spawning a subprocess.
package cli

import (
	"context"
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
// key (docs/05-recipe-and-crd.md §5.3ter). When set, every call made with
// --central-url carries it as "Authorization: Bearer <key>" — required for
// the central service's writes (`source put`/`source delete`/`source
// test`). An environment variable rather than a flag, so the key stays out
// of shell history and the process list.
const APIKeyEnv = "CONFIGBLENDER_API_KEY"

// newCentralClient builds the central service client for centralURL,
// authenticated with the API key from APIKeyEnv if there is one.
func newCentralClient(centralURL string) *centralclient.Client {
	client := centralclient.New(centralURL, nil)
	if key := strings.TrimSpace(os.Getenv(APIKeyEnv)); key != "" {
		client.WithToken(key)
	}
	return client
}

// openStore opens exactly one of a local Recipe database (dbPath) or a
// central service client (centralURL), mirroring cmd/manager's
// --recipe-db/--central-url split.
func openStore(dbPath, centralURL string) (RecipeStore, func() error, error) {
	if (dbPath == "") == (centralURL == "") {
		return nil, nil, fmt.Errorf("exactly one of --db or --central-url must be set")
	}

	if centralURL != "" {
		return newCentralClient(centralURL), func() error { return nil }, nil
	}

	store, err := recipesource.Open(dbPath)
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
func ResolveRecipe(dbPath, centralURL, recipeName string) (*resolve.Result, error) {
	store, closeStore, err := openStore(dbPath, centralURL)
	if err != nil {
		return nil, err
	}
	defer closeStore()

	return store.Resolve(context.Background(), recipeName)
}

// ListRecipeNames returns every Recipe name known to a local database or
// the central service.
func ListRecipeNames(dbPath, centralURL string) ([]string, error) {
	store, closeStore, err := openStore(dbPath, centralURL)
	if err != nil {
		return nil, err
	}
	defer closeStore()

	return store.List(context.Background())
}

// GetRecipeSpec returns the declarative Spec of recipeName — the latest
// version, or a specific one if version > 0 (docs/05-recipe-and-crd.md
// §5.3 — Vault-KV-v2-style history). Pairs with PutRecipe for an edit
// workflow: get, edit the YAML, put.
func GetRecipeSpec(dbPath, centralURL, recipeName string, version int) (*recipe.Spec, error) {
	store, closeStore, err := openStore(dbPath, centralURL)
	if err != nil {
		return nil, err
	}
	defer closeStore()

	ctx := context.Background()
	if version > 0 {
		return store.GetVersion(ctx, recipeName, version)
	}
	return store.Get(ctx, recipeName)
}

// ListRecipeVersions returns the version history of recipeName.
func ListRecipeVersions(dbPath, centralURL, recipeName string) ([]recipedb.VersionInfo, error) {
	store, closeStore, err := openStore(dbPath, centralURL)
	if err != nil {
		return nil, err
	}
	defer closeStore()

	return store.ListVersions(context.Background(), recipeName)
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

// openSourceStore opens exactly one of a local Recipe database (dbPath —
// the Git-source registry lives in the same file) or a central service
// client (centralURL).
func openSourceStore(dbPath, centralURL string) (SourceStore, func() error, error) {
	if (dbPath == "") == (centralURL == "") {
		return nil, nil, fmt.Errorf("exactly one of --db or --central-url must be set")
	}

	if centralURL != "" {
		return newCentralClient(centralURL), func() error { return nil }, nil
	}

	store, err := recipesource.Open(dbPath)
	if err != nil {
		return nil, nil, err
	}
	return store, store.Close, nil
}

// ListSources returns every registered Git source from a local database or
// the central service.
func ListSources(dbPath, centralURL string) ([]gitsourcedb.GitSource, error) {
	store, closeStore, err := openSourceStore(dbPath, centralURL)
	if err != nil {
		return nil, err
	}
	defer closeStore()

	return store.ListSources(context.Background())
}

// PutSource registers or replaces a Git source in a local database or the
// central service.
func PutSource(dbPath, centralURL string, src *gitsourcedb.GitSource) error {
	store, closeStore, err := openSourceStore(dbPath, centralURL)
	if err != nil {
		return err
	}
	defer closeStore()

	return store.PutSource(context.Background(), src.Name, src)
}

// DeleteSource removes a Git source from a local database or the central
// service.
func DeleteSource(dbPath, centralURL, name string) error {
	store, closeStore, err := openSourceStore(dbPath, centralURL)
	if err != nil {
		return err
	}
	defer closeStore()

	return store.DeleteSource(context.Background(), name)
}

// TestSourceConnection checks that repo is reachable with auth (which may
// be nil, for unauthenticated access), against a local database or the
// central service — used by `configblender source test`, and independent
// of whether repo/auth are actually registered as a source yet.
func TestSourceConnection(dbPath, centralURL, repo string, auth *gitsourcedb.Credentials) error {
	store, closeStore, err := openSourceStore(dbPath, centralURL)
	if err != nil {
		return err
	}
	defer closeStore()

	return store.TestSourceConnection(context.Background(), repo, auth)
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

	return store.Put(&spec)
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

	return store.Rollback(recipeName, version)
}

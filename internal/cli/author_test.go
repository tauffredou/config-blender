package cli_test

import (
	"os"
	"path/filepath"
	"testing"

	"configblender/internal/cli"
)

// A local put or rollback (--db) is attributed to local:<OS user>.
func TestPutAndRollbackRecipe_AttributedToLocalUser(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "recipes.db")
	specPath := filepath.Join(dir, "recipe.yaml")
	if err := os.WriteFile(specPath, []byte("name: demo\nlayers: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cli.PutRecipe(dbPath, specPath); err != nil {
		t.Fatalf("PutRecipe: %v", err)
	}
	if err := cli.RollbackRecipe(dbPath, "demo", 1); err != nil {
		t.Fatalf("RollbackRecipe: %v", err)
	}

	versions, err := cli.ListRecipeVersions(cli.Target{DB: dbPath}, "demo")
	if err != nil {
		t.Fatalf("ListRecipeVersions: %v", err)
	}
	want := cli.LocalAuthor()
	if len(versions) != 2 || versions[0].Author != want || versions[1].Author != want {
		t.Errorf("versions = %+v, want 2 versions by %q", versions, want)
	}
}

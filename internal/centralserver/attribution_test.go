package centralserver_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"configblender/internal/centralapi"
)

func listVersions(t *testing.T, client *http.Client, srv *httptest.Server, name string) []centralapi.VersionEntry {
	t.Helper()
	resp, err := client.Get(srv.URL + centralapi.RecipesPath + "/" + name + "/versions")
	if err != nil {
		t.Fatalf("GET versions: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET versions: status = %d, want %d", resp.StatusCode, http.StatusOK)
	}
	var out centralapi.ListVersionsResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return out.Versions
}

// Each version records the account that wrote it, human (session) or
// service (API key); a rollback is attributed to whoever rolled back, not
// to the author of the version restored; and an "author" in the request
// body is ignored — the author comes from the authenticated identity only.
func TestRecipeWrites_AttributedToCallerAccount(t *testing.T) {
	srv := newTestServer(t)

	alice := clientWithCookies(t, srv)
	loginAsUser(t, srv, alice, "alice", "pw12345", "contributor")
	specBody, _ := json.Marshal(map[string]any{"layers": []any{}, "author": "mallory"})
	req, _ := http.NewRequest(http.MethodPut, srv.URL+centralapi.RecipesPath+"/demo", bytes.NewReader(specBody))
	resp, err := alice.Do(req)
	if err != nil {
		t.Fatalf("PUT recipe as alice: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("PUT recipe as alice: status = %d, want %d", resp.StatusCode, http.StatusNoContent)
	}

	apiKey := createServiceAccount(t, srv, "ci-bot", "contributor")
	resp = bearerRequest(t, http.MethodPut, srv.URL+centralapi.RecipesPath+"/demo", apiKey, specBody)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("PUT recipe as ci-bot: status = %d, want %d", resp.StatusCode, http.StatusNoContent)
	}

	admin := adminSession(t, srv)
	rbBody, _ := json.Marshal(centralapi.RollbackRequest{Version: 1})
	req, _ = http.NewRequest(http.MethodPost, srv.URL+centralapi.RecipesPath+"/demo/rollback", bytes.NewReader(rbBody))
	resp, err = admin.Do(req)
	if err != nil {
		t.Fatalf("POST rollback as admin: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("POST rollback as admin: status = %d, want %d", resp.StatusCode, http.StatusNoContent)
	}

	versions := listVersions(t, admin, srv, "demo")
	want := []string{"alice", "ci-bot", testAdminUser}
	if len(versions) != len(want) {
		t.Fatalf("versions = %+v, want %d", versions, len(want))
	}
	for i, w := range want {
		if versions[i].Author != w {
			t.Errorf("version %d author = %q, want %q", versions[i].Version, versions[i].Author, w)
		}
	}
}

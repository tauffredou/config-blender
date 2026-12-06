// Package centralclient calls the central service's HTTP API
// (internal/centralserver) to resolve a Recipe — the client side of the
// ESO+Vault-shaped split (docs/04-kubernetes.md §4.2). It implements the
// same internal/controller.RecipeResolver contract as a local
// internal/recipesource.Store, so the reconciler cannot tell the
// difference between a local and a remote resolution.
package centralclient

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"configblender/internal/centralapi"
	"configblender/internal/gitsourcedb"
	"configblender/recipe"
	"configblender/recipedb"
	"configblender/resolve"
)

type Client struct {
	baseURL string
	http    *http.Client
	token   string
}

// New builds a client for the central service at baseURL (e.g.
// "http://configblender-central.configblender.svc:8080"). httpClient may
// be nil to use http.DefaultClient.
func New(baseURL string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	return &Client{baseURL: strings.TrimRight(baseURL, "/"), http: httpClient}
}

// APIKeyEnv names the environment variable holding a service account's API
// key (docs/05-recipe-and-crd.md §5.3ter), read by both callers of this
// package that talk to a remote central service: the CLI
// (internal/cli) and the per-cluster controller (cmd/manager). An
// environment variable rather than a flag, so the key stays out of shell
// history and the process list, and can come from a Kubernetes Secret.
const APIKeyEnv = "CONFIGBLENDER_API_KEY"

// ErrUnauthenticated is wrapped by every error this client returns for a
// 401 from the central service: no API key was sent, or the one sent is
// unknown or revoked. Callers test for it with errors.Is to tell the user
// how to fix it (the CLI names APIKeyEnv).
var ErrUnauthenticated = errors.New("authentication to the central service failed: API key missing, unknown or revoked")

// statusError builds the error for an unexpected status: op says what was
// being attempted (`resolving "x"`), the body is the server's (safe,
// user-facing) message.
func statusError(op string, resp *http.Response) error {
	body, _ := io.ReadAll(resp.Body)
	msg := strings.TrimSpace(string(body))
	if resp.StatusCode == http.StatusUnauthorized {
		return fmt.Errorf("centralclient: %s: %w (central service returned 401: %s)", op, ErrUnauthenticated, msg)
	}
	return fmt.Errorf("centralclient: %s: central service returned %d: %s", op, resp.StatusCode, msg)
}

// NewHTTPClient returns the *http.Client to pass to New for a central
// service reached over HTTPS with a certificate signed by a private CA:
// the PEM certificates in caFile are trusted in addition to the system
// roots — verification stays on, there is deliberately no way to skip it.
// An empty caFile returns nil (New then uses http.DefaultClient, system
// roots only).
func NewHTTPClient(caFile string) (*http.Client, error) {
	if caFile == "" {
		return nil, nil
	}
	pem, err := os.ReadFile(caFile)
	if err != nil {
		return nil, fmt.Errorf("centralclient: reading CA file: %w", err)
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("centralclient: CA file %s holds no PEM certificate", caFile)
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	return &http.Client{Transport: transport}, nil
}

// WithToken sets the bearer token sent on every call — a service
// account's API key. The central service requires one on every /v1 call,
// reads included (docs/05-recipe-and-crd.md §5.3ter); a 401 comes back
// as an error wrapping ErrUnauthenticated.
func (c *Client) WithToken(token string) *Client {
	c.token = token
	return c
}

func (c *Client) authorize(req *http.Request) {
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
}

func (c *Client) get(ctx context.Context, u string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("centralclient: building request: %w", err)
	}
	c.authorize(req)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("centralclient: calling central service: %w", err)
	}
	return resp, nil
}

func (c *Client) Resolve(ctx context.Context, name string) (*resolve.Result, error) {
	u := c.baseURL + centralapi.ResolvePath + "?recipe=" + url.QueryEscape(name)

	resp, err := c.get(ctx, u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, statusError(fmt.Sprintf("resolving %q", name), resp)
	}

	var payload centralapi.ResolveResponse
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, fmt.Errorf("centralclient: decoding response for %q: %w", name, err)
	}
	return &resolve.Result{Config: payload.Config, Explain: payload.Explain}, nil
}

// Put creates a new version of spec.Name on the central service — requires
// WithToken (docs/05-recipe-and-crd.md §5.3).
func (c *Client) Put(ctx context.Context, spec *recipe.Spec) error {
	body, err := json.Marshal(spec)
	if err != nil {
		return fmt.Errorf("centralclient: encoding recipe %q: %w", spec.Name, err)
	}
	u := c.baseURL + centralapi.RecipesPath + "/" + url.PathEscape(spec.Name)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("centralclient: building request for %q: %w", spec.Name, err)
	}
	req.Header.Set("Content-Type", "application/json")
	c.authorize(req)

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("centralclient: calling central service: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNoContent {
		return statusError(fmt.Sprintf("putting %q", spec.Name), resp)
	}
	return nil
}

// Rollback restores version as a new version of the Recipe named name —
// requires WithToken (docs/05-recipe-and-crd.md §5.3).
func (c *Client) Rollback(ctx context.Context, name string, version int) error {
	body, _ := json.Marshal(centralapi.RollbackRequest{Version: version})
	u := c.baseURL + centralapi.RecipesPath + "/" + url.PathEscape(name) + "/rollback"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("centralclient: building request for %q: %w", name, err)
	}
	req.Header.Set("Content-Type", "application/json")
	c.authorize(req)

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("centralclient: calling central service: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNoContent {
		return statusError(fmt.Sprintf("rolling back %q to version %d", name, version), resp)
	}
	return nil
}

// Get fetches the stored Spec for name (latest version).
func (c *Client) Get(ctx context.Context, name string) (*recipe.Spec, error) {
	u := c.baseURL + centralapi.RecipesPath + "/" + url.PathEscape(name)

	resp, err := c.get(ctx, u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, statusError(fmt.Sprintf("getting %q", name), resp)
	}

	var spec recipe.Spec
	if err := json.NewDecoder(resp.Body).Decode(&spec); err != nil {
		return nil, fmt.Errorf("centralclient: decoding response for %q: %w", name, err)
	}
	return &spec, nil
}

// GetVersion fetches a specific historical version of the Spec named name
// (docs/05-recipe-and-crd.md §5.3 — Vault-KV-v2-style history).
func (c *Client) GetVersion(ctx context.Context, name string, version int) (*recipe.Spec, error) {
	u := c.baseURL + centralapi.RecipesPath + "/" + url.PathEscape(name) + "/versions/" + strconv.Itoa(version)

	resp, err := c.get(ctx, u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, statusError(fmt.Sprintf("getting %q version %d", name, version), resp)
	}

	var spec recipe.Spec
	if err := json.NewDecoder(resp.Body).Decode(&spec); err != nil {
		return nil, fmt.Errorf("centralclient: decoding response for %q version %d: %w", name, version, err)
	}
	return &spec, nil
}

// ListVersions returns the version history of the Recipe named name.
func (c *Client) ListVersions(ctx context.Context, name string) ([]recipedb.VersionInfo, error) {
	u := c.baseURL + centralapi.RecipesPath + "/" + url.PathEscape(name) + "/versions"

	resp, err := c.get(ctx, u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, statusError(fmt.Sprintf("listing versions of %q", name), resp)
	}

	var payload centralapi.ListVersionsResponse
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, fmt.Errorf("centralclient: decoding version list for %q: %w", name, err)
	}
	versions := make([]recipedb.VersionInfo, len(payload.Versions))
	for i, v := range payload.Versions {
		versions[i] = recipedb.VersionInfo{Version: v.Version, UpdatedAt: v.UpdatedAt, Author: v.Author}
	}
	return versions, nil
}

// List returns the names of every Recipe known to the central service.
func (c *Client) List(ctx context.Context) ([]string, error) {
	resp, err := c.get(ctx, c.baseURL+centralapi.RecipesPath)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, statusError("listing recipes", resp)
	}

	var payload centralapi.ListRecipesResponse
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, fmt.Errorf("centralclient: decoding list response: %w", err)
	}
	return payload.Names, nil
}

// ListSources returns every Git source registered with the central service.
func (c *Client) ListSources(ctx context.Context) ([]gitsourcedb.GitSource, error) {
	resp, err := c.get(ctx, c.baseURL+centralapi.SourcesPath)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, statusError("listing sources", resp)
	}

	var payload centralapi.ListSourcesResponse
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, fmt.Errorf("centralclient: decoding source list: %w", err)
	}
	sources := make([]gitsourcedb.GitSource, len(payload.Sources))
	for i, src := range payload.Sources {
		sources[i] = gitsourcedb.GitSource{Name: src.Name, Repo: src.Repo}
	}
	return sources, nil
}

// PutSource registers or replaces the Git source addressed by name on the
// central service — requires WithToken (docs/05-recipe-and-crd.md §5.3).
// name is authoritative over src.Name, same rule as Put.
func (c *Client) PutSource(ctx context.Context, name string, src *gitsourcedb.GitSource) error {
	body, err := json.Marshal(centralapi.GitSource{Name: name, Repo: src.Repo, Auth: toWireCredentials(src.Auth)})
	if err != nil {
		return fmt.Errorf("centralclient: encoding source %q: %w", name, err)
	}
	u := c.baseURL + centralapi.SourcesPath + "/" + url.PathEscape(name)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("centralclient: building request for %q: %w", name, err)
	}
	req.Header.Set("Content-Type", "application/json")
	c.authorize(req)

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("centralclient: calling central service: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNoContent {
		return statusError(fmt.Sprintf("putting source %q", name), resp)
	}
	return nil
}

// DeleteSource removes the Git source named name from the central service —
// requires WithToken (docs/05-recipe-and-crd.md §5.3).
func (c *Client) DeleteSource(ctx context.Context, name string) error {
	u := c.baseURL + centralapi.SourcesPath + "/" + url.PathEscape(name)
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, u, nil)
	if err != nil {
		return fmt.Errorf("centralclient: building request for %q: %w", name, err)
	}
	c.authorize(req)

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("centralclient: calling central service: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNoContent {
		return statusError(fmt.Sprintf("deleting source %q", name), resp)
	}
	return nil
}

// TestSourceConnection checks that repo is reachable with auth (which may
// be nil) via the central service — requires WithToken, same as PutSource.
func (c *Client) TestSourceConnection(ctx context.Context, repo string, auth *gitsourcedb.Credentials) error {
	body, err := json.Marshal(centralapi.TestConnectionRequest{Repo: repo, Auth: toWireCredentials(auth)})
	if err != nil {
		return fmt.Errorf("centralclient: encoding test-connection request for %q: %w", repo, err)
	}
	u := c.baseURL + centralapi.TestConnectionPath
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("centralclient: building request for %q: %w", repo, err)
	}
	req.Header.Set("Content-Type", "application/json")
	c.authorize(req)

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("centralclient: calling central service: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return statusError(fmt.Sprintf("testing connection to %q", repo), resp)
	}
	var result centralapi.TestConnectionResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return fmt.Errorf("centralclient: decoding test-connection response for %q: %w", repo, err)
	}
	if !result.Ok {
		return fmt.Errorf("centralclient: connection test for %q failed: %s", repo, result.Error)
	}
	return nil
}

// toWireCredentials converts stored credentials to the API's wire format —
// kept as separate types (gitsourcedb.Credentials vs
// internal/centralapi.Credentials) so this client doesn't couple the wire
// format directly to the storage layer's.
func toWireCredentials(c *gitsourcedb.Credentials) *centralapi.Credentials {
	if c == nil {
		return nil
	}
	return &centralapi.Credentials{
		Username:         c.Username,
		Password:         c.Password,
		SSHKey:           c.SSHKey,
		SSHUser:          c.SSHUser,
		SSHKeyPassphrase: c.SSHKeyPassphrase,
	}
}

// Backup downloads a consistent copy of the central service's whole
// database (GET centralapi.BackupPath, admin only) into w and returns its
// size. It fails if fewer bytes arrive than the server announced, so a cut
// connection is never mistaken for a complete backup.
func (c *Client) Backup(ctx context.Context, w io.Writer) (int64, error) {
	resp, err := c.get(ctx, c.baseURL+centralapi.BackupPath)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return 0, statusError("taking a backup", resp)
	}
	n, err := io.Copy(w, resp.Body)
	if err != nil {
		return n, fmt.Errorf("centralclient: downloading the backup: %w", err)
	}
	if resp.ContentLength >= 0 && n != resp.ContentLength {
		return n, fmt.Errorf("centralclient: downloading the backup: got %d bytes, the server announced %d", n, resp.ContentLength)
	}
	return n, nil
}

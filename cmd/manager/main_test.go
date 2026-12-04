package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"configblender/internal/centralclient"
)

func env(vals map[string]string) func(string) string {
	return func(k string) string { return vals[k] }
}

// With --central-url and no key the controller refuses to start, naming
// the variable to set.
func TestNewCentralResolver_NoKey(t *testing.T) {
	for _, key := range []string{"", "   "} {
		_, err := newCentralResolver("", "http://central", "", env(map[string]string{centralclient.APIKeyEnv: key}))
		if err == nil || !strings.Contains(err.Error(), centralclient.APIKeyEnv) {
			t.Errorf("key %q: err = %v, want an error naming %s", key, err, centralclient.APIKeyEnv)
		}
	}
}

func TestNewCentralResolver_BothSources(t *testing.T) {
	_, err := newCentralResolver("/data/recipes.db", "http://central", "", env(map[string]string{centralclient.APIKeyEnv: "cbk_x"}))
	if err == nil || !strings.Contains(err.Error(), "exactly one") {
		t.Fatalf("err = %v, want an exactly-one error", err)
	}
}

func TestNewCentralResolver_BadCA(t *testing.T) {
	_, err := newCentralResolver("", "https://central", "/nonexistent/ca.pem", env(map[string]string{centralclient.APIKeyEnv: "cbk_x"}))
	if err == nil || !strings.Contains(err.Error(), "--central-ca") {
		t.Fatalf("err = %v, want a --central-ca error", err)
	}
}

// The key from the environment is sent as a bearer token on every call,
// and a refusal surfaces as ErrUnauthenticated (what the reconcile error
// then says).
func TestNewCentralResolver_SendsKey(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")
		http.Error(w, "authentication required", http.StatusUnauthorized)
	}))
	defer srv.Close()

	client, err := newCentralResolver("", srv.URL, "", env(map[string]string{centralclient.APIKeyEnv: " cbk_secret\n"}))
	if err != nil {
		t.Fatalf("newCentralResolver: %v", err)
	}
	_, err = client.Resolve(context.Background(), "app")
	if got != "Bearer cbk_secret" {
		t.Errorf("Authorization = %q, want %q", got, "Bearer cbk_secret")
	}
	if !errors.Is(err, centralclient.ErrUnauthenticated) {
		t.Errorf("Resolve err = %v, want ErrUnauthenticated", err)
	}
}

package centralclient_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"configblender/internal/centralclient"
)

// Every read now needs an identity: without a key, or with a wrong one, the
// client returns an error wrapping ErrUnauthenticated, for every read call.
func TestClient_Reads_WithoutValidToken_ErrUnauthenticated(t *testing.T) {
	srv := newTestServer(t)
	ctx := context.Background()

	for name, client := range map[string]*centralclient.Client{
		"no token":    centralclient.New(srv.URL, nil),
		"wrong token": centralclient.New(srv.URL, nil).WithToken("cbk_wrong"),
	} {
		calls := map[string]func() error{
			"Resolve":      func() error { _, err := client.Resolve(ctx, "my-app-recipe"); return err },
			"Get":          func() error { _, err := client.Get(ctx, "my-app-recipe"); return err },
			"GetVersion":   func() error { _, err := client.GetVersion(ctx, "my-app-recipe", 1); return err },
			"ListVersions": func() error { _, err := client.ListVersions(ctx, "my-app-recipe"); return err },
			"List":         func() error { _, err := client.List(ctx); return err },
			"ListSources":  func() error { _, err := client.ListSources(ctx); return err },
		}
		for call, fn := range calls {
			err := fn()
			if !errors.Is(err, centralclient.ErrUnauthenticated) {
				t.Errorf("%s (%s): err = %v, want ErrUnauthenticated", call, name, err)
			}
		}
	}
}

// The error a controller puts in its reconcile status must say plainly that
// authentication failed, not only carry a status code.
func TestClient_Resolve_Unauthenticated_MessageNamesAuthentication(t *testing.T) {
	srv := newTestServer(t)
	_, err := centralclient.New(srv.URL, nil).Resolve(context.Background(), "my-app-recipe")
	if err == nil || !strings.Contains(err.Error(), "authentication") || !strings.Contains(err.Error(), "API key") {
		t.Fatalf("Resolve without a key: err = %v, want a message naming authentication and the API key", err)
	}
}

// writePrivateCA generates a throwaway CA and a server certificate it signs
// for 127.0.0.1/localhost, writes the CA certificate (PEM) to a temp file,
// and returns its path and the server's tls.Certificate.
func writePrivateCA(t *testing.T) (caFile string, serverCert tls.Certificate) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "configblender test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "configblender-central"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}

	caFile = filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	return caFile, tls.Certificate{Certificate: [][]byte{leafDER}, PrivateKey: leafKey}
}

// Over HTTPS with a certificate from a private CA, the client succeeds when
// given that CA (the --central-ca flag of the CLI and the controller) and
// fails certificate verification without it.
func TestClient_HTTPS_PrivateCA(t *testing.T) {
	plain := newTestServer(t) // only for its handler and seeded store
	caFile, cert := writePrivateCA(t)

	srv := httptest.NewUnstartedServer(plain.Config.Handler)
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	srv.StartTLS()
	t.Cleanup(srv.Close)

	httpClient, err := centralclient.NewHTTPClient(caFile)
	if err != nil {
		t.Fatalf("NewHTTPClient: %v", err)
	}
	result, err := centralclient.New(srv.URL, httpClient).WithToken(testAPIKey).Resolve(context.Background(), "my-app-recipe")
	if err != nil {
		t.Fatalf("Resolve over HTTPS with the private CA: %v", err)
	}
	if result.Config["env"] != "dev" {
		t.Errorf("Resolve over HTTPS: config = %v, want env=dev", result.Config)
	}

	_, err = centralclient.New(srv.URL, nil).WithToken(testAPIKey).Resolve(context.Background(), "my-app-recipe")
	// tls.CertificateVerificationError, not x509.UnknownAuthorityError: on
	// macOS the platform verifier reports an untrusted root differently.
	var verifyErr *tls.CertificateVerificationError
	if !errors.As(err, &verifyErr) {
		t.Fatalf("Resolve over HTTPS without the private CA: err = %v, want a certificate verification error", err)
	}
}

func TestNewHTTPClient_Errors(t *testing.T) {
	if c, err := centralclient.NewHTTPClient(""); c != nil || err != nil {
		t.Errorf("NewHTTPClient(\"\") = %v, %v, want nil, nil", c, err)
	}
	if _, err := centralclient.NewHTTPClient(filepath.Join(t.TempDir(), "missing.pem")); err == nil {
		t.Error("NewHTTPClient(missing file): want an error")
	}
	notPEM := filepath.Join(t.TempDir(), "not.pem")
	os.WriteFile(notPEM, []byte("not a certificate"), 0o600)
	if _, err := centralclient.NewHTTPClient(notPEM); err == nil {
		t.Error("NewHTTPClient(non-PEM file): want an error")
	}
}

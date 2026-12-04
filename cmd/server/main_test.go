package main

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTLSEnabled(t *testing.T) {
	cases := []struct {
		cert, key string
		want      bool
		wantErr   string
	}{
		{"", "", false, ""},
		{"cert.pem", "key.pem", true, ""},
		{"cert.pem", "", false, "--tls-cert is set without --tls-key"},
		{"", "key.pem", false, "--tls-key is set without --tls-cert"},
	}
	for _, c := range cases {
		got, err := tlsEnabled(c.cert, c.key)
		if c.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Errorf("tlsEnabled(%q, %q): err = %v, want %q", c.cert, c.key, err, c.wantErr)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("tlsEnabled(%q, %q) = %v, %v, want %v, nil", c.cert, c.key, got, err, c.want)
		}
	}
}

// The HTTPS server refuses anything older than TLS 1.2.
func TestNewHTTPServer_TLS12Minimum(t *testing.T) {
	built := newHTTPServer(":0", http.NotFoundHandler())
	srv := httptest.NewUnstartedServer(built.Handler)
	srv.TLS = built.TLSConfig.Clone()
	srv.StartTLS()
	defer srv.Close()

	dial := func(max uint16) error {
		conn, err := tls.Dial("tcp", srv.Listener.Addr().String(), &tls.Config{InsecureSkipVerify: true, MaxVersion: max})
		if err == nil {
			conn.Close()
		}
		return err
	}
	if err := dial(tls.VersionTLS11); err == nil {
		t.Error("TLS 1.1 handshake succeeded, want it refused")
	}
	if err := dial(tls.VersionTLS12); err != nil {
		t.Errorf("TLS 1.2 handshake: %v", err)
	}
}

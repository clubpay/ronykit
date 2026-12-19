package rony

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// selfSigned returns a certificate for 127.0.0.1 and a pool that trusts it.
func selfSigned(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "rony-test"},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}

	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	require.NoError(t, err)

	leaf, err := x509.ParseCertificate(der)
	require.NoError(t, err)

	pool := x509.NewCertPool()
	pool.AddCert(leaf)

	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, pool
}

// A TLS listener serves its bound routes over HTTPS only; the default
// listener stays plain HTTP.
func TestTLSListener(t *testing.T) {
	cert, pool := selfSigned(t)
	mainAddr, secureAddr := freeAddr(t), freeAddr(t)

	srv := NewServer(
		Listen(mainAddr),
		WithListener("admin", freeAddr(t)),
		WithTLSListener("internal", secureAddr, &tls.Config{
			MinVersion:     tls.VersionTLS13,
			GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return &cert, nil },
		}),
	)
	setupListenerRoutes(srv, "http://127.0.0.1:1", false)

	err := srv.Start(context.Background())
	require.NoError(t, err)
	t.Cleanup(func() { srv.Stop(context.Background()) })

	client := &http.Client{
		Timeout:   5 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS13}},
	}

	get := func(c *http.Client, url string) (int, error) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
		require.NoError(t, err)

		res, err := c.Do(req)
		if err != nil {
			return 0, err
		}

		_ = res.Body.Close()

		return res.StatusCode, nil
	}

	code, err := get(client, "https://"+secureAddr+"/internal")
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, code)

	code, err = get(client, "https://"+secureAddr+"/public")
	require.NoError(t, err)
	require.Equal(t, http.StatusNotFound, code, "an unbound route stays off the named listener")

	plain := &http.Client{Timeout: time.Second}

	code, err = get(plain, "http://"+secureAddr+"/internal")
	if err == nil {
		require.NotEqual(t, http.StatusOK, code, "plain HTTP must not reach a TLS listener")
	}

	code, err = get(plain, "http://"+mainAddr+"/public")
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, code, "the default listener keeps plain HTTP")

	old := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{
			RootCAs: pool, MinVersion: tls.VersionTLS12, MaxVersion: tls.VersionTLS12,
		}},
	}

	_, err = get(old, "https://"+secureAddr+"/internal")
	require.Error(t, err, "the config's MinVersion applies")
}

package fasthttp

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"testing"
	"time"

	"github.com/clubpay/ronykit/kit"

	"github.com/stretchr/testify/require"
)

func testCertificate(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "fasthttp-test"},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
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

func freeTCPAddr(t *testing.T) string {
	t.Helper()

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)

	addr := ln.Addr().String()
	require.NoError(t, ln.Close())

	return addr
}

func TestWithTLS(t *testing.T) {
	cert, pool := testCertificate(t)
	addr := freeTCPAddr(t)

	b := MustNew(Listen(addr), WithTLS(&tls.Config{Certificates: []tls.Certificate{cert}})).(*bundle)
	require.NoError(t, b.Start(t.Context(), kit.GatewayStartConfig{}))
	t.Cleanup(func() { _ = b.Shutdown(t.Context()) })

	conn, err := tls.Dial("tcp4", addr, &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12})
	require.NoError(t, err)
	require.NoError(t, conn.Handshake())
	require.Equal(t, "fasthttp-test", conn.ConnectionState().PeerCertificates[0].Subject.CommonName)
	require.NoError(t, conn.Close())
}

func TestWithTLSWithoutCertificate(t *testing.T) {
	addr := freeTCPAddr(t)

	b := MustNew(Listen(addr), WithTLS(&tls.Config{})).(*bundle)
	require.ErrorIs(t, b.Start(t.Context(), kit.GatewayStartConfig{}), ErrTLSNoCertificate)

	// The port is free again: Start closed its listener.
	ln, err := net.Listen("tcp4", addr)
	require.NoError(t, err)
	require.NoError(t, ln.Close())
}

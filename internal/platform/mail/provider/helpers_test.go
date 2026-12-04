package provider

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// testCert is a self-signed RSA certificate for 127.0.0.1 and localhost,
// generated for one test.
type testCert struct {
	key  *rsa.PrivateKey
	cert *x509.Certificate
	pem  []byte
	tls  tls.Certificate
	pool *x509.CertPool
}

func newTestCert(t *testing.T) testCert {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test"},
		NotBefore:             time.Now().UTC().Add(-time.Hour),
		NotAfter:              time.Now().UTC().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:              []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return testCert{
		key:  key,
		cert: cert,
		pem:  pemBytes,
		tls:  tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: cert},
		pool: pool,
	}
}

func testMessage() Message {
	return Message{
		DeliveryID:      "mld_0ABC",
		MessageID:       "msg_0DEF",
		From:            Address{Address: "orders@example.com", Name: "Orders"},
		ReplyTo:         "help@example.com",
		To:              []Address{{Address: "ann@example.org", Name: "Ann"}, {Address: "bob@example.org"}},
		Cc:              []Address{{Address: "carol@example.org"}},
		Recipient:       "ann@example.org",
		Subject:         "Your order",
		Text:            "Hello Ann\nYour order is on its way.",
		HTML:            "<p>Hello Ann</p>",
		Date:            time.Date(2026, 12, 4, 10, 30, 0, 0, time.UTC),
		MessageIDHeader: "<mld_0ABC.msg_0DEF@example.com>",
	}
}

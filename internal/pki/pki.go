// Package pki is the worker PKI (sdd/execution.md#worker-enrollment-d-040):
// a built-in CA that signs the gRPC server's certificate and the client
// certificates workers get when they enroll, plus join tokens.
//
// Workers verify the server against the CA (pinned by fingerprint in the
// join token, then stored at enrollment) and the server identity in its
// certificate, never against a host name, so they can dial the server by
// IP address or through NAT.
package pki

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/samkirsch10/command-control/internal/secrets"
	"github.com/samkirsch10/command-control/internal/store"
)

// Identities carried as URI SANs.
const (
	ServerURI       = "command-control://server"
	workerURIPrefix = "command-control://worker/"
)

// Settings holding the built-in CA. The key is sealed with the master key.
const (
	SettingCert = "worker_ca.cert"
	SettingKey  = "worker_ca.key"
)

// CA signs server and worker certificates.
type CA struct {
	Cert    *x509.Certificate
	CertPEM []byte
	Key     crypto.Signer
}

// Fingerprint is the hex SHA-256 of the CA certificate, as pinned in join
// tokens.
func (c *CA) Fingerprint() string { return Fingerprint(c.Cert) }

// Fingerprint is the hex SHA-256 of a certificate's DER encoding.
func Fingerprint(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.Raw)
	return hex.EncodeToString(sum[:])
}

// Pool returns a pool holding only the CA.
func (c *CA) Pool() *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(c.Cert)
	return p
}

// NewCA generates a CA valid for ten years.
func NewCA() (*CA, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:          randomSerial(),
		Subject:               pkix.Name{CommonName: "command-control worker CA"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLenZero:        true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	return &CA{Cert: cert, CertPEM: pemCert(der), Key: key}, nil
}

// ParseCA reads a CA from PEM data.
func ParseCA(certPEM, keyPEM []byte) (*CA, error) {
	cert, err := ParseCertificatePEM(certPEM)
	if err != nil {
		return nil, fmt.Errorf("CA certificate: %w", err)
	}
	if !cert.IsCA {
		return nil, errors.New("CA certificate: not a CA")
	}
	key, err := ParseKeyPEM(keyPEM)
	if err != nil {
		return nil, fmt.Errorf("CA key: %w", err)
	}
	return &CA{Cert: cert, CertPEM: certPEM, Key: key}, nil
}

// LoadOrCreate returns the CA from certFile/keyFile when set, otherwise the
// built-in CA from the database, creating it on first use. Server replicas
// share it through the database.
func LoadOrCreate(ctx context.Context, st store.Store, k *secrets.Keyring, certFile, keyFile string) (*CA, error) {
	if certFile != "" || keyFile != "" {
		if certFile == "" || keyFile == "" {
			return nil, errors.New("set both grpc.ca.cert_file and grpc.ca.key_file")
		}
		certPEM, err := os.ReadFile(certFile)
		if err != nil {
			return nil, err
		}
		keyPEM, err := os.ReadFile(keyFile)
		if err != nil {
			return nil, err
		}
		return ParseCA(certPEM, keyPEM)
	}
	load := func() (*CA, error) {
		c, err := st.GetSetting(ctx, SettingCert)
		if err != nil {
			return nil, err
		}
		sk, err := st.GetSetting(ctx, SettingKey)
		if err != nil {
			return nil, err
		}
		keyPEM, err := k.Open(sk.Value, secrets.SettingAAD(SettingKey))
		if err != nil {
			return nil, fmt.Errorf("worker CA key: %w", err)
		}
		return ParseCA([]byte(c.Value), keyPEM)
	}
	ca, err := load()
	if !errors.Is(err, store.ErrNotFound) {
		return ca, err
	}
	ca, err = NewCA()
	if err != nil {
		return nil, err
	}
	keyPEM, err := MarshalKeyPEM(ca.Key)
	if err != nil {
		return nil, err
	}
	sealed, err := k.Seal(keyPEM, secrets.SettingAAD(SettingKey))
	if err != nil {
		return nil, err
	}
	err = st.WithTx(ctx, func(q store.Queries) error {
		if _, err := q.CreateSetting(ctx, SettingCert, string(ca.CertPEM)); err != nil {
			return err
		}
		_, err := q.CreateSetting(ctx, SettingKey, sealed)
		return err
	})
	if errors.Is(err, store.ErrConflict) {
		return load() // another replica created it first
	}
	return ca, err
}

// ServerCertificate issues the gRPC server's certificate, valid for a year,
// with the CA in its chain so enrolling workers can check the fingerprint.
func (c *CA) ServerCertificate() (tls.Certificate, error) {
	return c.serverCertificate(time.Now())
}

func (c *CA) serverCertificate(now time.Time) (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	u, _ := url.Parse(ServerURI)
	der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber: randomSerial(),
		Subject:      pkix.Name{CommonName: "command-control server"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.AddDate(1, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		URIs:         []*url.URL{u},
	}, c.Cert, key.Public(), c.Key)
	if err != nil {
		return tls.Certificate{}, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der, c.Cert.Raw}, PrivateKey: key, Leaf: leaf}, nil
}

// SignWorker issues a worker's client certificate from its CSR.
func (c *CA) SignWorker(csrDER []byte, workerID, name string, ttl time.Duration) (certPEM []byte, serial string, notAfter time.Time, err error) {
	csr, err := x509.ParseCertificateRequest(csrDER)
	if err != nil {
		return nil, "", time.Time{}, fmt.Errorf("certificate request: %w", err)
	}
	if err := csr.CheckSignature(); err != nil {
		return nil, "", time.Time{}, fmt.Errorf("certificate request: %w", err)
	}
	if err := checkPublicKey(csr.PublicKey); err != nil {
		return nil, "", time.Time{}, err
	}
	u, err := url.Parse(workerURIPrefix + workerID)
	if err != nil {
		return nil, "", time.Time{}, err
	}
	now := time.Now()
	sn := randomSerial()
	notAfter = now.Add(ttl)
	der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber: sn,
		Subject:      pkix.Name{CommonName: name},
		NotBefore:    now.Add(-5 * time.Minute),
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		URIs:         []*url.URL{u},
	}, c.Cert, csr.PublicKey, c.Key)
	if err != nil {
		return nil, "", time.Time{}, err
	}
	return pemCert(der), sn.Text(16), notAfter, nil
}

func checkPublicKey(pub any) error {
	switch k := pub.(type) {
	case *ecdsa.PublicKey:
		if k.Curve.Params().BitSize < 256 {
			return errors.New("certificate request: ECDSA keys must be at least P-256")
		}
	case *rsa.PublicKey:
		if k.N.BitLen() < 2048 {
			return errors.New("certificate request: RSA keys must be at least 2048 bits")
		}
	case ed25519.PublicKey:
	default:
		return errors.New("certificate request: unsupported key type")
	}
	return nil
}

// WorkerID extracts the worker ID from a worker certificate.
func WorkerID(cert *x509.Certificate) (string, bool) {
	for _, u := range cert.URIs {
		if id, ok := strings.CutPrefix(u.String(), workerURIPrefix); ok && id != "" {
			return id, true
		}
	}
	return "", false
}

const serverCertRenewBefore = 30 * 24 * time.Hour

// ServerTLS is the gRPC server's TLS configuration: client certificates are
// verified against the CA when presented (Enroll is called without one), and
// the server certificate rotates dynamically before expiry.
func (c *CA) ServerTLS() (*tls.Config, error) {
	return c.serverTLS(time.Now, serverCertRenewBefore)
}

func (c *CA) serverTLS(now func() time.Time, renewBefore time.Duration) (*tls.Config, error) {
	initial, err := c.serverCertificate(now())
	if err != nil {
		return nil, err
	}
	var mu sync.RWMutex
	current := &initial
	needsRenewal := func(cert *tls.Certificate, at time.Time) bool {
		return cert == nil || cert.Leaf == nil || at.Add(renewBefore).After(cert.Leaf.NotAfter)
	}
	return &tls.Config{
		MinVersion: tls.VersionTLS13,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			at := now()
			mu.RLock()
			cert := current
			mu.RUnlock()
			if !needsRenewal(cert, at) {
				return cert, nil
			}
			mu.Lock()
			defer mu.Unlock()
			if !needsRenewal(current, at) {
				return current, nil
			}
			next, err := c.serverCertificate(at)
			if err != nil {
				return nil, err
			}
			current = &next
			return current, nil
		},
		ClientAuth: tls.VerifyClientCertIfGiven,
		ClientCAs:  c.Pool(),
		NextProtos: []string{"h2"},
	}, nil
}

// VerifyServer checks a server certificate chain against roots, requiring
// the server identity instead of a host name. Use it as
// tls.Config.VerifyPeerCertificate with InsecureSkipVerify.
func VerifyServer(roots *x509.CertPool) func([][]byte, [][]*x509.Certificate) error {
	return func(raw [][]byte, _ [][]*x509.Certificate) error {
		if len(raw) == 0 {
			return errors.New("server presented no certificate")
		}
		leaf, err := x509.ParseCertificate(raw[0])
		if err != nil {
			return err
		}
		if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}); err != nil {
			return fmt.Errorf("server certificate: %w", err)
		}
		for _, u := range leaf.URIs {
			if u.String() == ServerURI {
				return nil
			}
		}
		return errors.New("server certificate is not a command-control server's")
	}
}

// VerifyServerPinned is VerifyServer for enrollment: the CA comes from the
// server's chain and must match the fingerprint from the join token.
func VerifyServerPinned(fingerprint string, found func(*x509.Certificate)) func([][]byte, [][]*x509.Certificate) error {
	return func(raw [][]byte, chains [][]*x509.Certificate) error {
		for _, der := range raw[min(1, len(raw)):] {
			cert, err := x509.ParseCertificate(der)
			if err != nil || Fingerprint(cert) != fingerprint {
				continue
			}
			pool := x509.NewCertPool()
			pool.AddCert(cert)
			if err := VerifyServer(pool)(raw, chains); err != nil {
				return err
			}
			if found != nil {
				found(cert)
			}
			return nil
		}
		return errors.New("the server's CA doesn't match the fingerprint in the join token")
	}
}

// GenerateKey creates a worker key.
func GenerateKey() (crypto.Signer, error) {
	return ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
}

// NewCSR creates a certificate request for key.
func NewCSR(key crypto.Signer, name string) ([]byte, error) {
	return x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: name}}, key)
}

// MarshalKeyPEM encodes a private key as PKCS #8 PEM.
func MarshalKeyPEM(key crypto.Signer) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}

// ParseKeyPEM reads a PKCS #8, EC or PKCS #1 private key.
func ParseKeyPEM(data []byte) (crypto.Signer, error) {
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, errors.New("no PEM data")
	}
	var key any
	var err error
	switch block.Type {
	case "EC PRIVATE KEY":
		key, err = x509.ParseECPrivateKey(block.Bytes)
	case "RSA PRIVATE KEY":
		key, err = x509.ParsePKCS1PrivateKey(block.Bytes)
	default:
		key, err = x509.ParsePKCS8PrivateKey(block.Bytes)
	}
	if err != nil {
		return nil, err
	}
	s, ok := key.(crypto.Signer)
	if !ok {
		return nil, errors.New("unsupported key type")
	}
	return s, nil
}

// ParseCertificatePEM reads the first certificate in PEM data.
func ParseCertificatePEM(data []byte) (*x509.Certificate, error) {
	for {
		var block *pem.Block
		block, data = pem.Decode(data)
		if block == nil {
			return nil, errors.New("no certificate in PEM data")
		}
		if block.Type == "CERTIFICATE" {
			return x509.ParseCertificate(block.Bytes)
		}
	}
}

func pemCert(der []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func randomSerial() *big.Int {
	n, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	return n.Add(n, big.NewInt(1))
}

package worker

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	"github.com/samkirsch10/command-control/internal/pki"
	pb "github.com/samkirsch10/command-control/internal/workerproto/workerv1"
)

// Files in the worker's data_dir holding its identity (D-040). worker.pem
// holds the certificate and its private key together, so a renewal replaces
// both in one atomic rename. The key is generated here and never leaves the
// machine.
const (
	pairFile = "worker.pem"
	caFile   = "ca.crt"
)

// identity is the worker's client certificate and the CA it trusts.
type identity struct {
	dir   string
	roots *x509.CertPool

	mu   sync.RWMutex
	cert tls.Certificate
	leaf *x509.Certificate
}

func (id *identity) current() (tls.Certificate, *x509.Certificate) {
	id.mu.RLock()
	defer id.mu.RUnlock()
	return id.cert, id.leaf
}

// workerID is the ID in the worker's certificate.
func (id *identity) workerID() string {
	_, leaf := id.current()
	wid, _ := pki.WorkerID(leaf)
	return wid
}

// tlsConfig is the mTLS configuration for talking to the server. The
// certificate is read per handshake, so renewals take effect on reconnect.
func (id *identity) tlsConfig() *tls.Config {
	return &tls.Config{
		MinVersion:            tls.VersionTLS13,
		InsecureSkipVerify:    true, // VerifyPeerCertificate checks the CA and server identity
		VerifyPeerCertificate: pki.VerifyServer(id.roots),
		GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
			c, _ := id.current()
			return &c, nil
		},
	}
}

func loadIdentity(dir string) (*identity, error) {
	pair, err := os.ReadFile(filepath.Join(dir, pairFile))
	if err != nil {
		return nil, err
	}
	caPEM, err := os.ReadFile(filepath.Join(dir, caFile))
	if err != nil {
		return nil, err
	}
	id := &identity{dir: dir, roots: x509.NewCertPool()}
	if !id.roots.AppendCertsFromPEM(caPEM) {
		return nil, fmt.Errorf("%s: no CA certificate", caFile)
	}
	if err := id.set(pair); err != nil {
		return nil, err
	}
	return id, nil
}

// set loads a PEM file holding a certificate and its key.
func (id *identity) set(pair []byte) error {
	c, err := tls.X509KeyPair(pair, pair)
	if err != nil {
		return err
	}
	leaf, err := x509.ParseCertificate(c.Certificate[0])
	if err != nil {
		return err
	}
	id.mu.Lock()
	id.cert, id.leaf = c, leaf
	id.mu.Unlock()
	return nil
}

// writeFile replaces a file atomically.
func writeFile(path string, data []byte, mode os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// enrolled reports whether the worker has an identity in dir.
func enrolled(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, pairFile))
	return err == nil
}

// enroll exchanges a join token for a certificate (D-040). The server is
// verified through the CA fingerprint in the token, not trusted on first use.
func enroll(ctx context.Context, dir, server, token, name string, logger *slog.Logger) (*identity, error) {
	_, fp, _, ok := pki.ParseJoinToken(token)
	if !ok {
		return nil, errors.New("the join token is malformed (it starts with " + pki.JoinTokenPrefix + ")")
	}
	key, err := pki.GenerateKey()
	if err != nil {
		return nil, err
	}
	csr, err := pki.NewCSR(key, name)
	if err != nil {
		return nil, err
	}
	conn, err := grpc.NewClient(server, grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{
		MinVersion:            tls.VersionTLS13,
		InsecureSkipVerify:    true, // VerifyServerPinned checks the CA against the token
		VerifyPeerCertificate: pki.VerifyServerPinned(fp, nil),
	})))
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	resp, err := pb.NewWorkerServiceClient(conn).Enroll(cctx, &pb.EnrollRequest{JoinToken: token, CsrDer: csr, Name: name})
	if err != nil {
		return nil, fmt.Errorf("enrolling with %s: %w", server, err)
	}
	keyPEM, err := pki.MarshalKeyPEM(key)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := writeFile(filepath.Join(dir, caFile), resp.CaPem, 0o644); err != nil {
		return nil, err
	}
	if err := writeFile(filepath.Join(dir, pairFile), append(resp.CertificatePem, keyPEM...), 0o600); err != nil {
		return nil, err
	}
	logger.Info("enrolled with the server", "server", server, "worker_id", resp.WorkerId)
	return loadIdentity(dir)
}

// readJoinToken returns the configured join token.
func readJoinToken(token, file string) (string, error) {
	if token != "" {
		return strings.TrimSpace(token), nil
	}
	if file == "" {
		return "", errors.New("this worker isn't enrolled: set join_token or join_token_file (create a token on the Workers page or with `command-control worker token create`)")
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

// renewDue reports whether the certificate is past 2/3 of its lifetime.
func renewDue(leaf *x509.Certificate, now time.Time) bool {
	life := leaf.NotAfter.Sub(leaf.NotBefore)
	return now.After(leaf.NotBefore.Add(life * 2 / 3))
}

// renew replaces the certificate (and key) over the existing mTLS session.
func (id *identity) renew(ctx context.Context, client pb.WorkerServiceClient, name string) error {
	key, err := pki.GenerateKey()
	if err != nil {
		return err
	}
	csr, err := pki.NewCSR(key, name)
	if err != nil {
		return err
	}
	resp, err := client.RenewCertificate(ctx, &pb.RenewCertificateRequest{CsrDer: csr})
	if err != nil {
		return err
	}
	keyPEM, err := pki.MarshalKeyPEM(key)
	if err != nil {
		return err
	}
	pair := append(resp.CertificatePem, keyPEM...)
	if err := writeFile(filepath.Join(id.dir, pairFile), pair, 0o600); err != nil {
		return err
	}
	return id.set(pair)
}

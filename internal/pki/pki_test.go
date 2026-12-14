package pki

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"testing"
	"time"

	"github.com/samkirsch10/command-control/internal/secrets"
	"github.com/samkirsch10/command-control/internal/store/opener"
)

func TestLoadOrCreateSharesTheCA(t *testing.T) {
	ctx := context.Background()
	st, err := opener.Open(ctx, "sqlite://"+t.TempDir()+"/t.db", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	k := secrets.EphemeralKeyring()
	a, err := LoadOrCreate(ctx, st, k, "", "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := LoadOrCreate(ctx, st, k, "", "")
	if err != nil || a.Fingerprint() != b.Fingerprint() {
		t.Fatalf("second load: %v (fingerprints %s, %s)", err, a.Fingerprint(), b.Fingerprint())
	}
	s, _ := st.GetSetting(ctx, SettingKey)
	if !secrets.IsSealed(s.Value) {
		t.Fatal("CA key stored unsealed")
	}
}

// TestMutualTLS connects a worker certificate to the server configuration,
// with the worker pinning the CA by fingerprint as during enrollment.
func TestMutualTLS(t *testing.T) {
	ca, err := NewCA()
	if err != nil {
		t.Fatal(err)
	}
	key, _ := GenerateKey()
	csr, _ := NewCSR(key, "dmz-1")
	certPEM, serial, notAfter, err := ca.SignWorker(csr, "01WORKERID", "dmz-1", time.Hour)
	if err != nil || serial == "" || time.Until(notAfter) < 59*time.Minute {
		t.Fatalf("SignWorker: %v %q %v", err, serial, notAfter)
	}
	keyPEM, _ := MarshalKeyPEM(key)
	clientCert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}

	srvTLS, err := ca.ServerTLS()
	if err != nil {
		t.Fatal(err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", srvTLS)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	peers := make(chan []*x509.Certificate, 1)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			tc := c.(*tls.Conn)
			if tc.Handshake() == nil {
				peers <- tc.ConnectionState().PeerCertificates
			}
			c.Close()
		}
	}()

	var pinned *x509.Certificate
	dial := func(cfg *tls.Config) error {
		cfg.InsecureSkipVerify = true // VerifyPeerCertificate checks the CA and identity
		cfg.MinVersion = tls.VersionTLS13
		c, err := tls.Dial("tcp", ln.Addr().String(), cfg)
		if err != nil {
			return err
		}
		defer c.Close()
		return c.Handshake()
	}
	if err := dial(&tls.Config{VerifyPeerCertificate: VerifyServerPinned(ca.Fingerprint(), func(c *x509.Certificate) { pinned = c })}); err != nil {
		t.Fatalf("pinned dial: %v", err)
	}
	if pinned == nil || Fingerprint(pinned) != ca.Fingerprint() {
		t.Fatal("pinned CA not reported")
	}
	<-peers

	other, _ := NewCA()
	if err := dial(&tls.Config{VerifyPeerCertificate: VerifyServerPinned(other.Fingerprint(), nil)}); err == nil {
		t.Fatal("accepted a server whose CA doesn't match the pin")
	}
	if err := dial(&tls.Config{Certificates: []tls.Certificate{clientCert}, VerifyPeerCertificate: VerifyServer(ca.Pool())}); err != nil {
		t.Fatalf("mTLS dial: %v", err)
	}
	select {
	case certs := <-peers:
		if id, ok := WorkerID(certs[0]); !ok || id != "01WORKERID" || certs[0].Subject.CommonName != "dmz-1" {
			t.Fatalf("worker identity = %q %v", id, ok)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no handshake")
	}
	if err := dial(&tls.Config{VerifyPeerCertificate: VerifyServer(other.Pool())}); err == nil {
		t.Fatal("accepted a server from another CA")
	}
}

func TestJoinToken(t *testing.T) {
	ca, _ := NewCA()
	g, err := GenerateJoinToken(ca.Fingerprint())
	if err != nil {
		t.Fatal(err)
	}
	id, fp, secret, ok := ParseJoinToken(" " + g.Token + "\n")
	if !ok || id != g.ID || fp != ca.Fingerprint() || secret == "" {
		t.Fatalf("ParseJoinToken = %q %q %q %v", id, fp, secret, ok)
	}
	for _, bad := range []string{"", "cmdctljoin_x", "cmdctl_" + g.Token[len(JoinTokenPrefix):], g.Token[:40]} {
		if _, _, _, ok := ParseJoinToken(bad); ok {
			t.Errorf("parsed %q", bad)
		}
	}
}

func TestServerTLSRotation(t *testing.T) {
	ca, err := NewCA()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	srvTLS, err := ca.serverTLS(func() time.Time { return now }, serverCertRenewBefore)
	if err != nil {
		t.Fatal(err)
	}

	c1, err := srvTLS.GetCertificate(&tls.ClientHelloInfo{})
	if err != nil || c1 == nil || c1.Leaf == nil {
		t.Fatalf("initial GetCertificate: %v", err)
	}
	// Before the renewal window, the cached certificate is reused.
	now = now.Add(300 * 24 * time.Hour)
	c2, err := srvTLS.GetCertificate(&tls.ClientHelloInfo{})
	if err != nil || c2.Leaf.SerialNumber.Cmp(c1.Leaf.SerialNumber) != 0 {
		t.Fatalf("expected cached cert reuse before threshold, err=%v", err)
	}
	// Inside the renewal window, a new certificate is minted and accepted by VerifyServer.
	now = c1.Leaf.NotAfter.Add(-serverCertRenewBefore + time.Minute)
	c3, err := srvTLS.GetCertificate(&tls.ClientHelloInfo{})
	if err != nil || c3.Leaf.SerialNumber.Cmp(c1.Leaf.SerialNumber) == 0 {
		t.Fatalf("expected rotated cert inside renewal window, err=%v", err)
	}

	ln, err := tls.Listen("tcp", "127.0.0.1:0", srvTLS)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		_ = conn.(*tls.Conn).Handshake()
		conn.Close()
	}()
	clientConn, err := tls.Dial("tcp", ln.Addr().String(), &tls.Config{
		InsecureSkipVerify: true, MinVersion: tls.VersionTLS13,
		VerifyPeerCertificate: VerifyServer(ca.Pool()),
	})
	if err != nil {
		t.Fatalf("TLS handshake with rotated cert failed: %v", err)
	}
	if len(clientConn.ConnectionState().PeerCertificates) == 0 ||
		clientConn.ConnectionState().PeerCertificates[0].SerialNumber.Cmp(c3.Leaf.SerialNumber) != 0 {
		t.Fatalf("client did not receive rotated certificate")
	}
	clientConn.Close()
}

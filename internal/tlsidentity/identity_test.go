package tlsidentity

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"os"
	"testing"
)

// TestLoadOrCreateGeneratesAndReusesIdentity verifies certificate generation,
// file permissions and fingerprint stability.
func TestLoadOrCreateGeneratesAndReusesIdentity(t *testing.T) {
	dir := t.TempDir()
	first, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatalf("LoadOrCreate: %v", err)
	}
	for _, path := range []string{first.CertPath, first.KeyPath} {
		info, statErr := os.Stat(path)
		if statErr != nil {
			t.Fatalf("Stat(%s): %v", path, statErr)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("%s permissions should be 0600, got %o", path, info.Mode().Perm())
		}
	}
	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("Stat dir: %v", err)
	}
	if dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("TLS directory permissions should be 0700, got %o", dirInfo.Mode().Perm())
	}
	if len(first.FingerprintHex()) != sha256.Size*2 {
		t.Fatalf("unexpected fingerprint length: %q", first.FingerprintHex())
	}
	leaf, err := x509.ParseCertificate(first.Certificate.Certificate[0])
	if err != nil {
		t.Fatalf("ParseCertificate: %v", err)
	}
	if leaf.KeyUsage&x509.KeyUsageDigitalSignature == 0 {
		t.Fatalf("leaf certificate should allow digital signatures")
	}
	if len(leaf.ExtKeyUsage) == 0 || leaf.ExtKeyUsage[0] != x509.ExtKeyUsageServerAuth {
		t.Fatalf("leaf certificate should be valid for server authentication: %+v", leaf.ExtKeyUsage)
	}
	if sha256.Sum256(first.Certificate.Certificate[0]) != first.Fingerprint {
		t.Fatalf("fingerprint does not match the certificate")
	}

	second, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatalf("second LoadOrCreate: %v", err)
	}
	if second.Fingerprint != first.Fingerprint {
		t.Fatalf("fingerprint changed across loads: %x != %x", second.Fingerprint, first.Fingerprint)
	}
}

// TestLoadOrCreateRejectsPartialIdentity verifies that only one of the two TLS
// files is treated as an error rather than silently rotating the identity.
func TestLoadOrCreateRejectsPartialIdentity(t *testing.T) {
	dir := t.TempDir()
	identity, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatalf("LoadOrCreate: %v", err)
	}
	if err := os.Remove(identity.KeyPath); err != nil {
		t.Fatalf("Remove key: %v", err)
	}
	if _, err := LoadOrCreate(dir); err == nil {
		t.Fatalf("partial TLS identity should fail")
	}
}

// TestLoadOrCreateRejectsCorruptFiles verifies that invalid PEM contents are reported.
func TestLoadOrCreateRejectsCorruptFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/"+CertFileName, []byte("not a certificate"), 0o600); err != nil {
		t.Fatalf("WriteFile cert: %v", err)
	}
	if err := os.WriteFile(dir+"/"+KeyFileName, []byte("not a key"), 0o600); err != nil {
		t.Fatalf("WriteFile key: %v", err)
	}
	if _, err := LoadOrCreate(dir); err == nil {
		t.Fatalf("corrupt TLS files should fail")
	}
}

// TestIdentityTLSHandshake verifies that a client can pin the certificate by
// its SHA-256 fingerprint.
func TestIdentityTLSHandshake(t *testing.T) {
	dir := t.TempDir()
	identity, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatalf("LoadOrCreate: %v", err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer func() { _ = listener.Close() }()

	serverResult := make(chan error, 1)
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			serverResult <- acceptErr
			return
		}
		tlsConn := tls.Server(conn, identity.TLSConfig())
		handshakeErr := tlsConn.Handshake()
		_ = tlsConn.Close()
		serverResult <- handshakeErr
	}()

	verified := false
	client, err := tls.Dial("tcp", listener.Addr().String(), &tls.Config{
		// The certificate is self-signed and can be pinned by its fingerprint.
		InsecureSkipVerify: true,
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return errors.New("missing TLS certificate")
			}
			if sha256.Sum256(rawCerts[0]) != identity.Fingerprint {
				return errors.New("TLS fingerprint mismatch")
			}
			verified = true
			return nil
		},
	})
	if err != nil {
		t.Fatalf("tls.Dial: %v", err)
	}
	_ = client.Close()
	if !verified {
		t.Fatalf("the client did not verify the pinned certificate")
	}
	if err := <-serverResult; err != nil {
		t.Fatalf("server handshake failed: %v", err)
	}
}

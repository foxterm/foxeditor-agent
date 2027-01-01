// Package tlsidentity manages the self-signed TLS identity used by the local
// loopback QUIC listener.
package tlsidentity

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// CertFileName is the TLS certificate file name inside the TLS directory.
	CertFileName = "server.crt"
	// KeyFileName is the TLS private key file name inside the TLS directory.
	KeyFileName = "server.key"
)

// Identity is the self-signed local TLS certificate and its SHA-256 fingerprint.
type Identity struct {
	Certificate tls.Certificate
	Fingerprint [sha256.Size]byte
	CertPath    string
	KeyPath     string
}

// LoadOrCreate loads the TLS identity from dir. A new self-signed certificate
// and private key are generated only when both files are absent.
func LoadOrCreate(dir string) (*Identity, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("TLS directory must not be empty")
	}
	certPath := filepath.Join(dir, CertFileName)
	keyPath := filepath.Join(dir, KeyFileName)
	certExists, err := fileExists(certPath)
	if err != nil {
		return nil, err
	}
	keyExists, err := fileExists(keyPath)
	if err != nil {
		return nil, err
	}
	if certExists != keyExists {
		return nil, fmt.Errorf("TLS certificate and key must both exist; delete both %s and %s to regenerate", certPath, keyPath)
	}

	var certPEM, keyPEM []byte
	if certExists {
		certPEM, err = os.ReadFile(certPath)
		if err != nil {
			return nil, fmt.Errorf("failed to read TLS certificate: %w", err)
		}
		keyPEM, err = os.ReadFile(keyPath)
		if err != nil {
			return nil, fmt.Errorf("failed to read TLS private key: %w", err)
		}
	} else {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("failed to create TLS directory: %w", err)
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			return nil, fmt.Errorf("failed to set TLS directory permissions to 0700: %w", err)
		}
		certPEM, keyPEM, err = generate()
		if err != nil {
			return nil, err
		}
		// Write the key first; if the certificate write fails, remove the key so
		// a partial identity is not left behind.
		if err := writeFileAtomic(keyPath, keyPEM, 0o600); err != nil {
			return nil, err
		}
		if err := writeFileAtomic(certPath, certPEM, 0o600); err != nil {
			_ = os.Remove(keyPath)
			return nil, err
		}
	}

	certificate, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, fmt.Errorf("failed to parse TLS certificate or key: %w", err)
	}
	if len(certificate.Certificate) == 0 {
		return nil, errors.New("TLS certificate chain is empty")
	}
	return &Identity{
		Certificate: certificate,
		Fingerprint: sha256.Sum256(certificate.Certificate[0]),
		CertPath:    certPath,
		KeyPath:     keyPath,
	}, nil
}

// TLSConfig returns the TLS configuration for the local listener. TLS 1.2 is
// the minimum protocol version; the transport raises it to TLS 1.3.
func (i *Identity) TLSConfig() *tls.Config {
	return &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{i.Certificate},
	}
}

// FingerprintHex returns the SHA-256 certificate fingerprint as lowercase hex.
func (i *Identity) FingerprintHex() string {
	return hex.EncodeToString(i.Fingerprint[:])
}

func fileExists(path string) (bool, error) {
	_, err := os.Stat(path)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, fmt.Errorf("failed to stat %s: %w", path, err)
}

// generate creates an ECDSA P-256 self-signed server certificate.
func generate() ([]byte, []byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to generate TLS private key: %w", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, nil, fmt.Errorf("failed to generate TLS serial number: %w", err)
	}
	now := time.Now()
	template := x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "FoxEditor Agent"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback},
	}
	if hostname, hostErr := os.Hostname(); hostErr == nil && hostname != "" && !strings.EqualFold(hostname, "localhost") {
		template.DNSNames = append(template.DNSNames, hostname)
	}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create TLS certificate: %w", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to marshal TLS private key: %w", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	return certPEM, keyPEM, nil
}

// writeFileAtomic writes data with the given permissions using a temporary
// file, fsync and rename so readers never observe a partial file.
func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tls-*.tmp")
	if err != nil {
		return fmt.Errorf("failed to create temporary TLS file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("failed to set temporary TLS file permissions: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("failed to write temporary TLS file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("failed to sync temporary TLS file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("failed to close temporary TLS file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("failed to replace TLS file: %w", err)
	}
	cleanup = false
	return nil
}

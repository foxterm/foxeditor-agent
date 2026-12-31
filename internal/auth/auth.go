// Package auth implements the FoxEditor Agent token challenge-response
// handshake. It uses only standard-library cryptography and binds the proof to
// the QUIC TLS connection through an exporter.
package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/foxterm/foxeditor-agent/internal/protocol"
)

const (
	// AuthKeyLabel domain-separates the token-derived authentication key.
	AuthKeyLabel = "foxeditor/auth"
	// TokenIDLabel domain-separates the public token identifier.
	TokenIDLabel = "foxeditor/token-id"
	// ServerProofLabel domain-separates the server proof.
	ServerProofLabel = "foxeditor/auth/server"
	// ClientProofLabel domain-separates the client proof.
	ClientProofLabel = "foxeditor/auth/client"
	// ExporterLabel is the TLS exporter label used for channel binding.
	ExporterLabel = "EXPORTER-foxeditor/auth"
)

// DeriveKey derives the authentication key from the access token. The token
// itself is never transmitted.
func DeriveKey(token string) [32]byte {
	mac := hmac.New(sha256.New, []byte(token))
	_, _ = mac.Write([]byte(AuthKeyLabel))
	var out [32]byte
	copy(out[:], mac.Sum(nil))
	return out
}

// TokenID derives the public identifier used to select a token record. It is
// not secret.
func TokenID(key [32]byte) [8]byte {
	mac := hmac.New(sha256.New, key[:])
	_, _ = mac.Write([]byte(TokenIDLabel))
	var out [8]byte
	copy(out[:], mac.Sum(nil))
	return out
}

// RandomNonce returns a cryptographically random 32-byte nonce.
func RandomNonce() ([32]byte, error) {
	var nonce [32]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nonce, fmt.Errorf("generate auth nonce: %w", err)
	}
	return nonce, nil
}

// ServerTranscript hashes the exact AuthHello payload and the challenge fields
// excluding ServerProof. The result is the exporter context and the input to
// the server proof.
func ServerTranscript(helloPayload []byte, challenge protocol.AuthChallenge) [32]byte {
	hash := sha256.New()
	_, _ = hash.Write(helloPayload)
	var version [2]byte
	binary.BigEndian.PutUint16(version[:], challenge.Version)
	_, _ = hash.Write(version[:])
	_, _ = hash.Write(challenge.ServerNonce[:])
	_, _ = hash.Write(challenge.ServerID[:])
	var capabilities [8]byte
	binary.BigEndian.PutUint64(capabilities[:], challenge.Capabilities)
	_, _ = hash.Write(capabilities[:])
	var sum [32]byte
	copy(sum[:], hash.Sum(nil))
	return sum
}

// ClientTranscript hashes AuthHello and the full AuthChallenge payload,
// including ServerProof, so the client proof also commits to the server proof.
func ClientTranscript(helloPayload, challengePayload []byte) [32]byte {
	hash := sha256.New()
	_, _ = hash.Write(helloPayload)
	_, _ = hash.Write(challengePayload)
	var sum [32]byte
	copy(sum[:], hash.Sum(nil))
	return sum
}

// Exporter derives a connection-bound key from the QUIC TLS state.
func Exporter(state tls.ConnectionState, transcript [32]byte) ([32]byte, error) {
	var out [32]byte
	material, err := state.ExportKeyingMaterial(ExporterLabel, transcript[:], 32)
	if err != nil {
		return out, fmt.Errorf("derive TLS exporter: %w", err)
	}
	if len(material) != 32 {
		return out, errors.New("TLS exporter returned an unexpected length")
	}
	copy(out[:], material)
	return out, nil
}

// ServerProof computes the proof that the server knows the token.
func ServerProof(key [32]byte, transcript [32]byte, exporter [32]byte) [32]byte {
	return proof(key, ServerProofLabel, transcript, exporter)
}

// ClientProof computes the proof that the client knows the token.
func ClientProof(key [32]byte, transcript [32]byte, exporter [32]byte) [32]byte {
	return proof(key, ClientProofLabel, transcript, exporter)
}

func proof(key [32]byte, label string, transcript [32]byte, exporter [32]byte) [32]byte {
	mac := hmac.New(sha256.New, key[:])
	_, _ = mac.Write([]byte(label))
	_, _ = mac.Write(transcript[:])
	_, _ = mac.Write(exporter[:])
	var out [32]byte
	copy(out[:], mac.Sum(nil))
	return out
}

// VerifyProof compares two proofs in constant time.
func VerifyProof(expected, actual [32]byte) bool {
	return subtle.ConstantTimeCompare(expected[:], actual[:]) == 1
}

// ServerIDFromFingerprint derives a stable public server identifier from the
// TLS certificate fingerprint.
func ServerIDFromFingerprint(fingerprint [32]byte) [16]byte {
	var out [16]byte
	copy(out[:], fingerprint[:16])
	return out
}

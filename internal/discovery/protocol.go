// Package discovery implements authenticated UDP LAN discovery for foxeditor-agent.
package discovery

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"unicode/utf8"
)

const (
	// Magic is the 4-byte discovery packet prefix.
	Magic = "FEDA"
	// Version is the current discovery wire protocol version.
	Version = 1
	// TypeQuery is the discovery query packet type.
	TypeQuery = 1
	// TypeResponse is the discovery response packet type.
	TypeResponse = 2
	// NonceSize is the size of the client nonce in bytes.
	NonceSize = 16
	// MACSize is the size of the HMAC-SHA256 tag in bytes.
	MACSize = sha256.Size
	// FingerprintSize is the size of the TLS certificate SHA-256 fingerprint.
	FingerprintSize       = sha256.Size
	headerSize            = 8
	queryPacketSize       = headerSize + NonceSize + MACSize
	maxVersionBytes       = 64
	maxHostnameBytes      = 128
	maxResponsePacketSize = headerSize + NonceSize + 2 + FingerprintSize + 1 + maxVersionBytes + 1 + maxHostnameBytes + MACSize
)

type keys struct {
	query    [sha256.Size]byte
	response [sha256.Size]byte
}

// deriveKeys derives direction-specific discovery keys from the access token.
// The token itself is never transmitted over UDP.
func deriveKeys(token string) keys {
	master := hmacSHA256([]byte(token), []byte("foxeditor-discovery-v1"))
	return keys{
		query:    hmacSHA256(master[:], []byte("query")),
		response: hmacSHA256(master[:], []byte("response")),
	}
}

func hmacSHA256(key, data []byte) [sha256.Size]byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(data)
	var out [sha256.Size]byte
	copy(out[:], mac.Sum(nil))
	return out
}

func randomNonce() ([NonceSize]byte, error) {
	var nonce [NonceSize]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nonce, err
	}
	return nonce, nil
}

func appendHeader(packet []byte, packetType byte) []byte {
	packet = append(packet, Magic...)
	packet = append(packet, Version, packetType, 0, 0)
	return packet
}

func validHeader(packet []byte, packetType byte) bool {
	if len(packet) < headerSize {
		return false
	}
	return string(packet[:4]) == Magic &&
		packet[4] == Version &&
		packet[5] == packetType &&
		packet[6] == 0 &&
		packet[7] == 0
}

// encodeQuery builds a signed discovery query.
func encodeQuery(k keys, nonce [NonceSize]byte) []byte {
	packet := make([]byte, 0, queryPacketSize)
	packet = appendHeader(packet, TypeQuery)
	packet = append(packet, nonce[:]...)
	mac := hmacSHA256(k.query[:], packet)
	return append(packet, mac[:]...)
}

// decodeQuery validates a discovery query and returns its nonce.
func decodeQuery(k keys, packet []byte) ([NonceSize]byte, bool) {
	var nonce [NonceSize]byte
	if len(packet) != queryPacketSize || !validHeader(packet, TypeQuery) {
		return nonce, false
	}
	bodyEnd := headerSize + NonceSize
	expected := hmacSHA256(k.query[:], packet[:bodyEnd])
	if subtle.ConstantTimeCompare(expected[:], packet[bodyEnd:]) != 1 {
		return nonce, false
	}
	copy(nonce[:], packet[headerSize:bodyEnd])
	return nonce, true
}

type responseMessage struct {
	Nonce       [NonceSize]byte
	TLSPort     uint16
	Fingerprint [FingerprintSize]byte
	Version     string
	Hostname    string
}

// encodeResponse builds a signed discovery response.
func encodeResponse(k keys, msg responseMessage) []byte {
	version := truncateUTF8(msg.Version, maxVersionBytes)
	hostname := truncateUTF8(msg.Hostname, maxHostnameBytes)
	packet := make([]byte, 0, maxResponsePacketSize)
	packet = appendHeader(packet, TypeResponse)
	packet = append(packet, msg.Nonce[:]...)
	var port [2]byte
	binary.BigEndian.PutUint16(port[:], msg.TLSPort)
	packet = append(packet, port[:]...)
	packet = append(packet, msg.Fingerprint[:]...)
	packet = append(packet, byte(len(version)))
	packet = append(packet, version...)
	packet = append(packet, byte(len(hostname)))
	packet = append(packet, hostname...)
	mac := hmacSHA256(k.response[:], packet)
	return append(packet, mac[:]...)
}

// decodeResponse validates a discovery response and parses its fields.
func decodeResponse(k keys, packet []byte) (responseMessage, bool) {
	var msg responseMessage
	if len(packet) < headerSize+NonceSize+2+FingerprintSize+1+1+MACSize || len(packet) > maxResponsePacketSize {
		return msg, false
	}
	if !validHeader(packet, TypeResponse) {
		return msg, false
	}
	bodyEnd := len(packet) - MACSize
	expected := hmacSHA256(k.response[:], packet[:bodyEnd])
	if subtle.ConstantTimeCompare(expected[:], packet[bodyEnd:]) != 1 {
		return msg, false
	}
	offset := headerSize
	copy(msg.Nonce[:], packet[offset:offset+NonceSize])
	offset += NonceSize
	msg.TLSPort = binary.BigEndian.Uint16(packet[offset : offset+2])
	offset += 2
	copy(msg.Fingerprint[:], packet[offset:offset+FingerprintSize])
	offset += FingerprintSize
	if offset >= bodyEnd {
		return msg, false
	}
	versionLen := int(packet[offset])
	offset++
	if versionLen > maxVersionBytes || offset+versionLen > bodyEnd {
		return msg, false
	}
	msg.Version = string(packet[offset : offset+versionLen])
	offset += versionLen
	if offset >= bodyEnd {
		return msg, false
	}
	hostnameLen := int(packet[offset])
	offset++
	if hostnameLen > maxHostnameBytes || offset+hostnameLen > bodyEnd {
		return msg, false
	}
	msg.Hostname = string(packet[offset : offset+hostnameLen])
	offset += hostnameLen
	if offset != bodyEnd {
		return msg, false
	}
	return msg, true
}

func truncateUTF8(value string, maxBytes int) string {
	if len(value) <= maxBytes {
		return value
	}
	value = value[:maxBytes]
	for len(value) > 0 && !utf8.ValidString(value) {
		value = value[:len(value)-1]
	}
	return value
}

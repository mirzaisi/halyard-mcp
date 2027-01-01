package update

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
)

// ReleaseKey is the public half of the key that signs Halyard's releases,
// as 64 hex digits (packaging/release/sign prints it). While it is empty,
// no update is ever started: the window shows the notice with a link to the
// release page instead of an Update button.
const ReleaseKey = "c9cb2e6223f6a35110cfc23add364e06f873f7b6dfa08e3bbbc1b12f184ee880"

// SigSuffix is the signature file's name after the installer's name.
const SigSuffix = ".sig"

// maxSig caps the signature file: one line of base64.
const maxSig = 256

// signedText is what a release signature covers: the version, the file's
// name and the SHA-256 of its bytes, so a valid signature of one release
// cannot be moved to another version or another file.
func signedText(ver, name string, sum []byte) []byte {
	return []byte("halyard-release-signature-v1\nversion=" + ver + "\nfile=" + name + "\nsha256=" + hex.EncodeToString(sum) + "\n")
}

// Sign makes the signature file's content for one release file.
func Sign(priv ed25519.PrivateKey, ver, name string, sum []byte) []byte {
	sig := ed25519.Sign(priv, signedText(ver, name, sum))
	return []byte(base64.StdEncoding.EncodeToString(sig) + "\n")
}

// ParseKey reads a public key written as 64 hex digits.
func ParseKey(s string) (ed25519.PublicKey, error) {
	b, err := hex.DecodeString(strings.TrimSpace(s))
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("update: the public key is not 64 hex digits")
	}
	return ed25519.PublicKey(b), nil
}

// Verify reports whether sigFile is a valid signature by pub over the
// version, the file name and sum. Nothing else is accepted: a missing key,
// a key of the wrong length, a signature of the wrong length, extra text.
func Verify(pub ed25519.PublicKey, ver, name string, sum, sigFile []byte) bool {
	if len(pub) != ed25519.PublicKeySize || len(sum) != 32 || len(sigFile) > maxSig {
		return false
	}
	sig, err := base64.StdEncoding.Strict().DecodeString(strings.TrimRight(string(sigFile), "\r\n"))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return false
	}
	return ed25519.Verify(pub, signedText(ver, name, sum), sig)
}

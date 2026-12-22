package ocr2key

import (
	"bytes"
	"crypto/ed25519"

	"filippo.io/edwards25519"
)

// ed25519VerifyStrict verifies an Ed25519 signature using the same acceptance
// rules as ed25519-dalek's verify_strict:
//
//   - S must be canonical (S < L),
//   - neither the public key A nor the commitment R may be a small-order point,
//   - A and R must use canonical point encodings,
//   - the cofactorless equation [S]B = R + [k]A must hold, where R is compared
//     by its exact encoding.
func ed25519VerifyStrict(publicKey ed25519.PublicKey, message, sig []byte) bool {
	if len(publicKey) != ed25519.PublicKeySize || len(sig) != ed25519.SignatureSize {
		return false
	}
	// TODO: validate signer public keys once per key (e.g. when the onchain
	// config is loaded, or via a small cache) instead of on every signature.
	// The public key check accounts for roughly half of the ~9µs this adds
	// over a plain ed25519.Verify (~25µs).
	if isWeakPoint(publicKey) || isWeakPoint(sig[:32]) {
		return false
	}
	// crypto/ed25519.Verify rejects non-canonical S and checks the
	// cofactorless equation by comparing the encoding of [S]B - [k]A to R.
	return ed25519.Verify(publicKey, message, sig)
}

// isWeakPoint reports whether b fails to decode as a point, is a
// non-canonical encoding, or decodes to a point in the torsion subgroup of
// order dividing 8.
func isWeakPoint(b []byte) bool {
	p, err := new(edwards25519.Point).SetBytes(b)
	if err != nil {
		return true
	}
	// SetBytes accepts non-canonical encodings (y >= p, or x = 0 with the
	// sign bit set); re-encoding yields the canonical form.
	if !bytes.Equal(p.Bytes(), b) {
		return true
	}
	return p.MultByCofactor(p).Equal(edwards25519.NewIdentityPoint()) == 1
}

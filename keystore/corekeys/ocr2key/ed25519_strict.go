package ocr2key

import (
	"crypto/ed25519"

	"filippo.io/edwards25519"
)

// ed25519VerifyStrict verifies an Ed25519 signature using the same acceptance
// rules as ed25519-dalek's verify_strict:
//
//   - S must be canonical (S < L),
//   - neither the public key A nor the commitment R may be a small-order point,
//   - the cofactorless equation [S]B = R + [k]A must hold, where R is compared
//     by its exact encoding.
func ed25519VerifyStrict(publicKey ed25519.PublicKey, message, sig []byte) bool {
	if len(publicKey) != ed25519.PublicKeySize || len(sig) != ed25519.SignatureSize {
		return false
	}
	if isSmallOrder(publicKey) || isSmallOrder(sig[:32]) {
		return false
	}
	// crypto/ed25519.Verify rejects non-canonical S and checks the
	// cofactorless equation by comparing the encoding of [S]B - [k]A to R.
	return ed25519.Verify(publicKey, message, sig)
}

// isSmallOrder reports whether b fails to decode as a point or decodes to a
// point in the torsion subgroup of order dividing 8.
func isSmallOrder(b []byte) bool {
	p, err := new(edwards25519.Point).SetBytes(b)
	if err != nil {
		return true
	}
	return p.MultByCofactor(p).Equal(edwards25519.NewIdentityPoint()) == 1
}

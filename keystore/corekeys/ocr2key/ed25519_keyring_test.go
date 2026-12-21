package ocr2key

import (
	"bytes"
	"crypto/ed25519"
	cryptorand "crypto/rand"
	"crypto/sha512"
	"testing"

	"filippo.io/edwards25519"
	"github.com/hdevalence/ed25519consensus"

	"github.com/stretchr/testify/assert"

	"github.com/stretchr/testify/require"

	ocrtypes "github.com/smartcontractkit/libocr/offchainreporting2plus/types"

	"github.com/smartcontractkit/chainlink-common/keystore/corekeys"
)

func TestAptosKeyRing_Sign_Verify(t *testing.T) {
	kr1, err := newEd25519Keyring(cryptorand.Reader)
	require.NoError(t, err)
	kr2, err := newEd25519Keyring(cryptorand.Reader)
	require.NoError(t, err)
	ctx := ocrtypes.ReportContext{}

	t.Run("can verify", func(t *testing.T) {
		report := ocrtypes.Report{}
		sig, err := kr1.Sign(ctx, report)
		require.NoError(t, err)
		t.Log(len(sig))
		result := kr2.Verify(kr1.PublicKey(), ctx, report, sig)
		require.True(t, result)
	})

	t.Run("invalid sig", func(t *testing.T) {
		report := ocrtypes.Report{}
		result := kr2.Verify(kr1.PublicKey(), ctx, report, []byte{0x01})
		require.False(t, result)
	})

	t.Run("invalid pubkey", func(t *testing.T) {
		report := ocrtypes.Report{}
		sig, err := kr1.Sign(ctx, report)
		require.NoError(t, err)
		result := kr2.Verify([]byte{0x01}, ctx, report, sig)
		require.False(t, result)
	})
}

func TestAptosKeyRing_Marshalling(t *testing.T) {
	kr1, err := newEd25519Keyring(cryptorand.Reader)
	require.NoError(t, err)
	m, err := kr1.Marshal()
	require.NoError(t, err)
	kr2 := ed25519Keyring{}
	err = kr2.Unmarshal(m)
	require.NoError(t, err)
	assert.True(t, bytes.Equal(kr1.pubKey, kr2.pubKey))
	assert.True(t, bytes.Equal(kr1.privKey(), kr2.privKey()))

	// Invalid seed size should error
	require.Error(t, kr2.Unmarshal([]byte{0x01}))
}

// TestStellarKeyBundle_Sign_Verify exercises the chain-type wiring (not just the raw keyring):
// New(corekeys.Stellar) must produce an ed25519-backed OCR2 key bundle that reports
// ChainType == Stellar and round-trips sign/verify.
func TestStellarKeyBundle_Sign_Verify(t *testing.T) {
	kb1, err := New(corekeys.Stellar)
	require.NoError(t, err)
	require.Equal(t, corekeys.Stellar, kb1.ChainType())

	kb2, err := New(corekeys.Stellar)
	require.NoError(t, err)

	ctx := ocrtypes.ReportContext{}
	report := ocrtypes.Report{}

	sig, err := kb1.Sign(ctx, report)
	require.NoError(t, err)
	require.NotEmpty(t, sig)

	t.Run("cross-bundle verify succeeds", func(t *testing.T) {
		require.True(t, kb2.Verify(kb1.PublicKey(), ctx, report, sig))
	})
	t.Run("invalid sig fails", func(t *testing.T) {
		require.False(t, kb2.Verify(kb1.PublicKey(), ctx, report, []byte{0x01}))
	})
	t.Run("invalid pubkey fails", func(t *testing.T) {
		require.False(t, kb2.Verify([]byte{0x01}, ctx, report, sig))
	})
}

// torsionTweakedSignature produces a signature over msg whose commitment is
// R' = [r]B + T2, with T2 the point of order 2. It satisfies the cofactored
// (ZIP-215) equation but not the cofactorless one used by Aptos'
// ed25519::signature_verify_strict.
func torsionTweakedSignature(t *testing.T, priv ed25519.PrivateKey, msg []byte) []byte {
	t.Helper()
	pub := priv.Public().(ed25519.PublicKey)
	digest := sha512.Sum512(priv.Seed())
	a, err := edwards25519.NewScalar().SetBytesWithClamping(digest[:32])
	require.NoError(t, err)

	var rBytes [64]byte
	_, err = cryptorand.Read(rBytes[:])
	require.NoError(t, err)
	r, err := edwards25519.NewScalar().SetUniformBytes(rBytes[:])
	require.NoError(t, err)

	t2Enc := make([]byte, 32)
	t2Enc[0] = 0xec
	for i := 1; i < 31; i++ {
		t2Enc[i] = 0xff
	}
	t2Enc[31] = 0x7f
	t2, err := new(edwards25519.Point).SetBytes(t2Enc)
	require.NoError(t, err)

	R := new(edwards25519.Point).ScalarBaseMult(r)
	R.Add(R, t2)
	REnc := R.Bytes()

	h := sha512.New()
	h.Write(REnc)
	h.Write(pub)
	h.Write(msg)
	k, err := edwards25519.NewScalar().SetUniformBytes(h.Sum(nil))
	require.NoError(t, err)

	S := edwards25519.NewScalar().MultiplyAdd(k, a, r)
	sig := append(append([]byte{}, REnc...), S.Bytes()...)
	// Sanity check: the ZIP-215 verifier accepts this signature.
	require.True(t, ed25519consensus.Verify(pub, msg, sig))
	return concatBytes(pub, sig)
}

func TestAptosKeyRing_VerifyStrict(t *testing.T) {
	kr, err := newEd25519Keyring(cryptorand.Reader)
	require.NoError(t, err)
	ctx := ocrtypes.ReportContext{}
	report := ocrtypes.Report("report")

	t.Run("rejects torsion-tweaked R", func(t *testing.T) {
		msg, err := kr.reportToSigData(ctx, report)
		require.NoError(t, err)
		sig := torsionTweakedSignature(t, kr.privKey(), msg)
		require.False(t, kr.Verify(kr.PublicKey(), ctx, report, sig))
	})

	t.Run("rejects non-canonical S", func(t *testing.T) {
		sig, err := kr.Sign(ctx, report)
		require.NoError(t, err)
		// S + L is congruent to S but non-canonical.
		l := []byte{
			0xed, 0xd3, 0xf5, 0x5c, 0x1a, 0x63, 0x12, 0x58, 0xd6, 0x9c, 0xf7, 0xa2, 0xde, 0xf9, 0xde, 0x14,
			0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0x10,
		}
		s := sig[64:]
		var carry uint16
		for i := range 32 {
			v := uint16(s[i]) + uint16(l[i]) + carry
			s[i] = byte(v)
			carry = v >> 8
		}
		require.Zero(t, carry) // S < L, so S + L < 2^254
		require.False(t, kr.Verify(kr.PublicKey(), ctx, report, sig))
	})

	t.Run("rejects small-order public key", func(t *testing.T) {
		// Identity point: R = A = O, S = 0 verifies trivially under any equation.
		identity := make([]byte, 32)
		identity[0] = 0x01
		sig := concatBytes(identity, identity, make([]byte, 32))
		msg := mustSigData(t, kr, ctx, report)
		require.True(t, ed25519consensus.Verify(identity, msg, sig[32:]))
		require.False(t, kr.Verify(identity, ctx, report, sig))
	})
}

func mustSigData(t *testing.T, kr *ed25519Keyring, ctx ocrtypes.ReportContext, report ocrtypes.Report) []byte {
	t.Helper()
	msg, err := kr.reportToSigData(ctx, report)
	require.NoError(t, err)
	return msg
}

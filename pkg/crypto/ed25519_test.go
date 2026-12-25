package crypto_test

import (
	"bufio"
	"crypto/ed25519"
	"crypto/sha512"
	"encoding/hex"
	"math/big"
	"math/rand/v2" // nosemgrep: go.lang.security.audit.crypto.math_random.math-random-used
	"os"
	"path/filepath"
	"slices"
	"testing"

	edwards "filippo.io/edwards25519"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
)

const ed25519KeysPerCase = 40

// ed25519SmallOrderEncodings returns the canonical encodings of the eight points of the torsion subgroup by order.
func ed25519SmallOrderEncodings() map[int][]string {
	return map[int][]string{
		1: {"0100000000000000000000000000000000000000000000000000000000000000"},
		2: {"ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f"},
		4: {
			"0000000000000000000000000000000000000000000000000000000000000000",
			"0000000000000000000000000000000000000000000000000000000000000080",
		},
		8: {
			"26e8958fc2b227b045c3f489f2ef98f0d5dfac05d3c63339b13802886d53fc05",
			"26e8958fc2b227b045c3f489f2ef98f0d5dfac05d3c63339b13802886d53fc85",
			"c7176a703d4dd84fba3c0b760d10670f2a2053fa2c39ccc64ec7fd7792ac037a",
			"c7176a703d4dd84fba3c0b760d10670f2a2053fa2c39ccc64ec7fd7792ac03fa",
		},
	}
}

func mustDecodePoint(t *testing.T, s string) *edwards.Point {
	b, err := hex.DecodeString(s)
	require.NoError(t, err)
	p, err := new(edwards.Point).SetBytes(b)
	require.NoError(t, err)
	return p
}

func pointOrder(p *edwards.Point) int {
	q := new(edwards.Point).Set(p)
	for n := 1; n <= 8; n *= 2 {
		if q.Equal(edwards.NewIdentityPoint()) == 1 {
			return n
		}
		q.Add(q, q)
	}
	return 0 // Not a small-order point.
}

func smallOrderPoints(t *testing.T, order int) []*edwards.Point {
	encodings := ed25519SmallOrderEncodings()[order]
	r := make([]*edwards.Point, 0, len(encodings))
	for _, e := range encodings {
		p := mustDecodePoint(t, e)
		require.Equal(t, order, pointOrder(p), "point %s", e)
		r = append(r, p)
	}
	return r
}

// nonCanonicalEncodings returns every decodable non-canonical encoding: y >= p (only y < 19 fit into 255 bits)
// with both signs, and x = 0 with the sign bit set.
func nonCanonicalEncodings(t *testing.T) [][]byte {
	p := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 255), big.NewInt(19))
	var r [][]byte
	add := func(b []byte) {
		pt, err := new(edwards.Point).SetBytes(b)
		if err != nil {
			return
		}
		require.NotEqual(t, b, pt.Bytes())
		r = append(r, b)
	}
	for y := range int64(19) {
		v := new(big.Int).Add(p, big.NewInt(y))
		be := v.FillBytes(make([]byte, 32))
		slices.Reverse(be)
		add(slices.Clone(be))
		be[31] |= 0x80
		add(be)
	}
	// x = 0 with the sign bit set: y = 1 (identity) and y = -1 (order 2).
	for _, e := range []string{
		"0100000000000000000000000000000000000000000000000000000000000080",
		"ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff",
	} {
		b, err := hex.DecodeString(e)
		require.NoError(t, err)
		add(b)
	}
	require.NotEmpty(t, r)
	return r
}

type ed25519Key struct {
	a   *edwards.Scalar
	pub []byte
}

func randomScalar(rng *rand.Rand) *edwards.Scalar {
	b := make([]byte, 64)
	for i := range b {
		b[i] = byte(rng.Uint32())
	}
	s, err := edwards.NewScalar().SetUniformBytes(b)
	if err != nil {
		panic(err)
	}
	return s
}

func randomKey(rng *rand.Rand) ed25519Key {
	a := randomScalar(rng)
	return ed25519Key{a: a, pub: new(edwards.Point).ScalarBaseMult(a).Bytes()}
}

func randomMessage(rng *rand.Rand) []byte {
	m := make([]byte, rng.IntN(200))
	for i := range m {
		m[i] = byte(rng.Uint32())
	}
	return m
}

// craftSignature computes S = r + k*a with k = SHA-512(rEnc || pub || msg) and returns rEnc || S.
func craftSignature(a *edwards.Scalar, pub []byte, r *edwards.Scalar, rEnc, msg []byte) []byte {
	h := sha512.New()
	h.Write(rEnc)
	h.Write(pub)
	h.Write(msg)
	k, err := edwards.NewScalar().SetUniformBytes(h.Sum(nil))
	if err != nil {
		panic(err)
	}
	s := edwards.NewScalar().MultiplyAdd(k, a, r)
	return append(slices.Clone(rEnc), s.Bytes()...)
}

type ed25519Case struct {
	msg, sig, pub []byte
}

func genStdlibSignature(_ *testing.T, rng *rand.Rand) []ed25519Case {
	seed := make([]byte, ed25519.SeedSize)
	for i := range seed {
		seed[i] = byte(rng.Uint32())
	}
	sk := ed25519.NewKeyFromSeed(seed)
	msg := randomMessage(rng)
	return []ed25519Case{{msg: msg, sig: ed25519.Sign(sk, msg), pub: sk[ed25519.SeedSize:]}}
}

func genValidSignature(_ *testing.T, rng *rand.Rand) []ed25519Case {
	k := randomKey(rng)
	r := randomScalar(rng)
	msg := randomMessage(rng)
	rEnc := new(edwards.Point).ScalarBaseMult(r).Bytes()
	return []ed25519Case{{msg: msg, sig: craftSignature(k.a, k.pub, r, rEnc, msg), pub: k.pub}}
}

// forEachSmallOrderPoint calls f for every point of the given orders.
func forEachSmallOrderPoint(t *testing.T, orders []int, f func(tp *edwards.Point) ed25519Case) []ed25519Case {
	var cs []ed25519Case
	for _, order := range orders {
		for _, tp := range smallOrderPoints(t, order) {
			cs = append(cs, f(tp))
		}
	}
	return cs
}

func genRPlusTorsion(t *testing.T, rng *rand.Rand) []ed25519Case {
	return forEachSmallOrderPoint(t, []int{2, 4, 8}, func(tp *edwards.Point) ed25519Case {
		k := randomKey(rng)
		r := randomScalar(rng)
		msg := randomMessage(rng)
		rp := new(edwards.Point).ScalarBaseMult(r)
		rp.Add(rp, tp)
		return ed25519Case{msg: msg, sig: craftSignature(k.a, k.pub, r, rp.Bytes(), msg), pub: k.pub}
	})
}

func genSmallOrderR(orders ...int) func(t *testing.T, rng *rand.Rand) []ed25519Case {
	return func(t *testing.T, rng *rand.Rand) []ed25519Case {
		return forEachSmallOrderPoint(t, orders, func(tp *edwards.Point) ed25519Case {
			k := randomKey(rng)
			msg := randomMessage(rng)
			return ed25519Case{msg: msg, sig: craftSignature(k.a, k.pub, edwards.NewScalar(), tp.Bytes(), msg), pub: k.pub}
		})
	}
}

func genNonCanonicalR(t *testing.T, rng *rand.Rand) []ed25519Case {
	var cs []ed25519Case
	for _, enc := range nonCanonicalEncodings(t) {
		rp, err := new(edwards.Point).SetBytes(enc)
		require.NoError(t, err)
		if pointOrder(rp) == 0 {
			continue // S = k*a makes the signature valid only for a small-order R.
		}
		k := randomKey(rng)
		msg := randomMessage(rng)
		cs = append(cs, ed25519Case{msg: msg, sig: craftSignature(k.a, k.pub, edwards.NewScalar(), enc, msg), pub: k.pub})
	}
	return cs
}

func genKeyPlusTorsion(t *testing.T, rng *rand.Rand) []ed25519Case {
	return forEachSmallOrderPoint(t, []int{2, 4, 8}, func(tp *edwards.Point) ed25519Case {
		a := randomScalar(rng)
		ap := new(edwards.Point).ScalarBaseMult(a)
		ap.Add(ap, tp)
		pub := ap.Bytes()
		r := randomScalar(rng)
		msg := randomMessage(rng)
		rEnc := new(edwards.Point).ScalarBaseMult(r).Bytes()
		return ed25519Case{msg: msg, sig: craftSignature(a, pub, r, rEnc, msg), pub: pub}
	})
}

// signatureForAnyKeyOfSmallOrder returns R = [r]B and S = r, then [S]B - [k]T - R = -[k]T, which [8] makes neutral.
func signatureForAnyKeyOfSmallOrder(rng *rand.Rand, pub []byte) ed25519Case {
	r := randomScalar(rng)
	rEnc := new(edwards.Point).ScalarBaseMult(r).Bytes()
	return ed25519Case{msg: randomMessage(rng), sig: append(slices.Clone(rEnc), r.Bytes()...), pub: pub}
}

func genSmallOrderKey(t *testing.T, rng *rand.Rand) []ed25519Case {
	return forEachSmallOrderPoint(t, []int{1, 2, 4, 8}, func(tp *edwards.Point) ed25519Case {
		return signatureForAnyKeyOfSmallOrder(rng, tp.Bytes())
	})
}

func genNonCanonicalKey(t *testing.T, rng *rand.Rand) []ed25519Case {
	var cs []ed25519Case
	for _, enc := range nonCanonicalEncodings(t) {
		cs = append(cs, signatureForAnyKeyOfSmallOrder(rng, enc))
	}
	return cs
}

// offCurveEncoding returns a random 32-byte string that is not the encoding of a curve point.
func offCurveEncoding(t *testing.T, rng *rand.Rand) []byte {
	const attempts = 1000 // About half of all strings are off the curve.
	b := make([]byte, 32)
	for range attempts {
		for i := range b {
			b[i] = byte(rng.Uint32())
		}
		if _, err := new(edwards.Point).SetBytes(b); err != nil {
			return b
		}
	}
	require.FailNow(t, "no off-curve encoding found")
	return nil
}

func genOffCurveR(t *testing.T, rng *rand.Rand) []ed25519Case {
	c := genValidSignature(t, rng)[0]
	copy(c.sig[:32], offCurveEncoding(t, rng))
	return []ed25519Case{c}
}

func genOffCurveKey(t *testing.T, rng *rand.Rand) []ed25519Case {
	c := genValidSignature(t, rng)[0]
	c.pub = offCurveEncoding(t, rng)
	return []ed25519Case{c}
}

func genSPlusL(t *testing.T, rng *rand.Rand) []ed25519Case {
	l, ok := new(big.Int).SetString("7237005577332262213973186563042994240857116359379907606001950938285454250989", 10)
	require.True(t, ok)
	c := genValidSignature(t, rng)[0]
	le := slices.Clone(c.sig[32:])
	slices.Reverse(le)
	s := new(big.Int).SetBytes(le)
	s.Add(s, l)
	be := s.FillBytes(make([]byte, 32))
	slices.Reverse(be)
	copy(c.sig[32:], be)
	return []ed25519Case{c}
}

func genAlteredS(t *testing.T, rng *rand.Rand) []ed25519Case {
	c := genValidSignature(t, rng)[0]
	s, err := edwards.NewScalar().SetCanonicalBytes(c.sig[32:])
	require.NoError(t, err)
	one, err := edwards.NewScalar().SetCanonicalBytes(append([]byte{1}, make([]byte, 31)...))
	require.NoError(t, err)
	copy(c.sig[32:], s.Add(s, one).Bytes())
	return []ed25519Case{c}
}

func genAlteredMessage(t *testing.T, rng *rand.Rand) []ed25519Case {
	c := genValidSignature(t, rng)[0]
	c.msg = append(c.msg, 0)
	return []ed25519Case{c}
}

func newTestRand(seed1, seed2 uint64) *rand.Rand {
	return rand.New(rand.NewPCG(seed1, seed2)) // nosemgrep: go.lang.security.audit.crypto.math_random.math-random-used
}

// TestEd25519VerifyCofactored checks the rows of the Ed25519 table of the plan: the result of Scala
// (BouncyCastle) and, where it does not depend on the key, of crypto/ed25519.
func TestEd25519VerifyCofactored(t *testing.T) {
	yes, no := true, false
	tests := []struct {
		name   string
		gen    func(t *testing.T, rng *rand.Rand) []ed25519Case
		scala  bool
		stdlib *bool // nil if crypto/ed25519 gives different answers for different keys.
	}{
		{"valid signature made by crypto/ed25519", genStdlibSignature, true, &yes},
		{"valid crafted signature", genValidSignature, true, &yes},
		{"R replaced by R+T, T of order 2, 4 or 8, S computed for the new R", genRPlusTorsion, true, &no},
		{"R a canonical point of order 1, S = k*a", genSmallOrderR(1), true, &yes},
		{"R a canonical point of order 2, 4 or 8, S = k*a", genSmallOrderR(2, 4, 8), true, &no},
		{"R in a non-canonical encoding", genNonCanonicalR, false, &no},
		{"A+T as the public key, T of order 2, 4 or 8", genKeyPlusTorsion, false, nil},
		{"A of small order", genSmallOrderKey, false, nil},
		{"A in a non-canonical encoding", genNonCanonicalKey, false, nil},
		{"R not on the curve", genOffCurveR, false, &no},
		{"A not on the curve", genOffCurveKey, false, &no},
		{"S + L instead of S", genSPlusL, false, &no},
		{"altered S", genAlteredS, false, &no},
		{"altered message", genAlteredMessage, false, &no},
	}
	for i, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			rng := newTestRand(0x5eed, uint64(i))
			for range ed25519KeysPerCase {
				cs := test.gen(t, rng)
				require.NotEmpty(t, cs)
				for _, c := range cs {
					assert.Equal(t, test.scala, crypto.Ed25519VerifyCofactored(c.msg, c.sig, c.pub),
						"msg=%x sig=%x pub=%x", c.msg, c.sig, c.pub)
					if test.stdlib != nil {
						assert.Equal(t, *test.stdlib, ed25519.Verify(c.pub, c.msg, c.sig),
							"crypto/ed25519: msg=%x sig=%x pub=%x", c.msg, c.sig, c.pub)
					}
				}
			}
		})
	}
}

func TestEd25519VerifyCofactoredSizes(t *testing.T) {
	rng := newTestRand(1, 2)
	k := randomKey(rng)
	r := randomScalar(rng)
	msg := randomMessage(rng)
	sig := craftSignature(k.a, k.pub, r, new(edwards.Point).ScalarBaseMult(r).Bytes(), msg)
	require.True(t, crypto.Ed25519VerifyCofactored(msg, sig, k.pub))
	assert.False(t, crypto.Ed25519VerifyCofactored(msg, sig[:63], k.pub))
	assert.False(t, crypto.Ed25519VerifyCofactored(msg, append(slices.Clone(sig), 0), k.pub))
	assert.False(t, crypto.Ed25519VerifyCofactored(msg, sig, k.pub[:31]))
	assert.False(t, crypto.Ed25519VerifyCofactored(msg, sig, append(slices.Clone(k.pub), 0)))
	assert.False(t, crypto.Ed25519VerifyCofactored(msg, nil, nil))
}

func TestEd25519VerifyCofactoredSettlementVector(t *testing.T) {
	f, err := os.Open(filepath.Join("dcap", "testdata", "hearth", "settlement-vector.hex"))
	require.NoError(t, err)
	defer func() { require.NoError(t, f.Close()) }()
	var lines [][]byte
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		b, dErr := hex.DecodeString(sc.Text())
		require.NoError(t, dErr)
		lines = append(lines, b)
	}
	require.NoError(t, sc.Err())
	require.Len(t, lines, 3)
	pub, msg, sig := lines[0], lines[1], lines[2]
	require.Len(t, pub, crypto.Ed25519PublicKeySize)
	require.Len(t, sig, crypto.Ed25519SignatureSize)

	assert.True(t, crypto.Ed25519VerifyCofactored(msg, sig, pub))
	assert.True(t, ed25519.Verify(pub, msg, sig))

	altered := slices.Clone(msg)
	altered[len(altered)-1] ^= 1
	assert.False(t, crypto.Ed25519VerifyCofactored(altered, sig, pub))
}

package proto

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"strings"
	"testing"

	"github.com/mr-tron/base58/base58"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
)

func randomProof(t *testing.T, size int) B58Bytes {
	t.Helper()
	p := make([]byte, size)
	_, err := rand.Read(p)
	require.NoError(t, err)
	return p
}

func proofsOfSizes(t *testing.T, sizes ...int) *ProofsV1 {
	t.Helper()
	p := NewProofs()
	for _, s := range sizes {
		p.Proofs = append(p.Proofs, randomProof(t, s))
	}
	return p
}

func repeatSize(size, n int) []int {
	r := make([]int, n)
	for i := range r {
		r[i] = size
	}
	return r
}

func TestProofsLimitsConstants(t *testing.T) {
	assert.Equal(t, 8, MaxProofsCount)
	assert.Equal(t, 64, LegacyMaxProofSize)
	assert.Equal(t, 4627, RideV10MaxProofSize)
}

func TestProofsV1BinaryRideV10Limits(t *testing.T) {
	t.Run("max size proof round-trips", func(t *testing.T) {
		p := proofsOfSizes(t, RideV10MaxProofSize)
		require.NoError(t, p.Valid())
		b, err := p.MarshalBinary()
		require.NoError(t, err)
		assert.Len(t, b, p.BinarySize())
		var ap ProofsV1
		require.NoError(t, ap.UnmarshalBinary(b))
		assert.Equal(t, *p, ap)
		require.NoError(t, ap.Valid())
	})
	t.Run("eight max size proofs round-trip", func(t *testing.T) {
		p := proofsOfSizes(t, repeatSize(RideV10MaxProofSize, MaxProofsCount)...)
		require.NoError(t, p.Valid())
		b, err := p.MarshalBinary()
		require.NoError(t, err)
		var ap ProofsV1
		require.NoError(t, ap.UnmarshalBinary(b))
		assert.Equal(t, *p, ap)
	})
	t.Run("too large proof is rejected", func(t *testing.T) {
		p := proofsOfSizes(t, 32, RideV10MaxProofSize+1)
		assert.EqualError(t, p.Valid(), "too large proof (4628), must be max 4627 bytes")
		b, err := p.MarshalBinary()
		require.NoError(t, err)
		var ap ProofsV1
		assert.EqualError(t, ap.UnmarshalBinary(b), "too large proof (4628), must be max 4627 bytes")
	})
	t.Run("too many proofs are rejected", func(t *testing.T) {
		p := proofsOfSizes(t, repeatSize(crypto.SignatureSize, MaxProofsCount+1)...)
		assert.EqualError(t, p.Valid(), "too many proofs (9), only 8 allowed")
		b, err := p.MarshalBinary()
		require.NoError(t, err)
		var ap ProofsV1
		assert.EqualError(t, ap.UnmarshalBinary(b),
			"too many proofs in ProofsV1, expected no more than 8, received 9")
	})
	t.Run("invalid version is rejected", func(t *testing.T) {
		p := proofsOfSizes(t, crypto.SignatureSize)
		p.Version = 2
		assert.EqualError(t, p.Valid(), "invalid proofs version 2")
	})
}

func TestProofsV1UnmarshalBinaryTruncated(t *testing.T) {
	p := proofsOfSizes(t, crypto.SignatureSize, RideV10MaxProofSize)
	b, err := p.MarshalBinary()
	require.NoError(t, err)
	for _, l := range []int{3, 4, 5, 3 + 2 + crypto.SignatureSize, 3 + 2 + crypto.SignatureSize + 1, len(b) - 1} {
		var ap ProofsV1
		assert.Error(t, ap.UnmarshalBinary(b[:l]), "length %d", l)
	}
	// Count says one proof, but no length bytes follow.
	data := []byte{proofsVersion, 0, 0}
	binary.BigEndian.PutUint16(data[1:], 1)
	var ap ProofsV1
	assert.Error(t, ap.UnmarshalBinary(data))
}

func TestProofsV1_Valid(t *testing.T) {
	assert.Error(t, proofsOfSizes(t, 32, 64, RideV10MaxProofSize+1).Valid())
	assert.NoError(t, proofsOfSizes(t, 32, 64, 65, RideV10MaxProofSize).Valid())
	assert.Error(t, proofsOfSizes(t, repeatSize(32, 9)...).Valid())
	assert.NoError(t, proofsOfSizes(t, repeatSize(32, 8)...).Valid())
	assert.NoError(t, NewProofs().Valid())
}

func TestProofsV1_ValidSize(t *testing.T) {
	tests := []struct {
		sizes   []int
		max     int
		wantErr string
	}{
		{nil, LegacyMaxProofSize, ""},
		{[]int{64}, LegacyMaxProofSize, ""},
		{[]int{0, 64, 12}, LegacyMaxProofSize, ""},
		{[]int{65}, LegacyMaxProofSize, "too large proof (65), must be max 64 bytes"},
		{[]int{64, 70, 65}, LegacyMaxProofSize, "too large proof (70), must be max 64 bytes"},
		{[]int{4627}, RideV10MaxProofSize, ""},
		{[]int{4628}, RideV10MaxProofSize, "too large proof (4628), must be max 4627 bytes"},
		{repeatSize(64, 8), LegacyMaxProofSize, ""},
		{repeatSize(1, 9), RideV10MaxProofSize, "too many proofs (9), only 8 allowed"},
	}
	for i, tc := range tests {
		err := proofsOfSizes(t, tc.sizes...).ValidSize(tc.max)
		if tc.wantErr == "" {
			assert.NoError(t, err, "case %d", i)
		} else {
			assert.EqualError(t, err, tc.wantErr, "case %d", i)
		}
	}
	var nilProofs *ProofsV1
	assert.NoError(t, nilProofs.ValidSize(LegacyMaxProofSize))
}

type testOrderKeys struct {
	sk  crypto.SecretKey
	pk  crypto.PublicKey
	mpk crypto.PublicKey
	aa  OptionalAsset
	pa  OptionalAsset
}

func newTestOrderKeys(t *testing.T) testOrderKeys {
	seedA, err := base58.Decode("3TUPTbbpiM5UmZDhMmzdsKKNgMvyHwZQncKWfJrxk3bc")
	require.NoError(t, err)
	sk, pk, err := crypto.GenerateKeyPair(seedA)
	require.NoError(t, err)
	seedB, err := base58.Decode("8cLFt3NHL13H5JCBBgbJDkjjcPseZ1YNtqMWnZS1B2n9")
	require.NoError(t, err)
	_, mpk, err := crypto.GenerateKeyPair(seedB)
	require.NoError(t, err)
	aa, err := NewOptionalAssetFromString("3gRJoK6f7XUV7fx5jUzHoPwdb9ZdTFjtTPy2HgDinr1N")
	require.NoError(t, err)
	pa, err := NewOptionalAssetFromString("FftTzae2t8r6zZJ2VzEq2pS2Le4Vx9gYGXuDsEFBTYE2")
	require.NoError(t, err)
	return testOrderKeys{sk: sk, pk: pk, mpk: mpk, aa: *aa, pa: *pa}
}

// newTestOrdersWithProofs creates signed orders of every version carrying proofs, the given proofs are appended
// to the order signature.
func newTestOrdersWithProofs(t *testing.T, k testOrderKeys, ot OrderType, extra ...B58Bytes) []Order {
	const (
		ts  = 1_700_000_000_000
		exp = ts + 100_000
	)
	o2 := NewUnsignedOrderV2(k.pk, k.mpk, k.aa, k.pa, ot, 12345, 67890, ts, exp, 3)
	require.NoError(t, o2.Sign(TestNetScheme, k.sk))
	o2.Proofs.Proofs = append(o2.Proofs.Proofs, extra...)
	o3 := NewUnsignedOrderV3(k.pk, k.mpk, k.aa, k.pa, ot, 12345, 67890, ts, exp, 3, NewOptionalAssetWaves())
	require.NoError(t, o3.Sign(TestNetScheme, k.sk))
	o3.Proofs.Proofs = append(o3.Proofs.Proofs, extra...)
	o4 := NewUnsignedOrderV4(k.pk, k.mpk, k.aa, k.pa, ot, 12345, 67890, ts, exp, 3, NewOptionalAssetWaves(),
		OrderPriceModeDefault, Attachment{})
	require.NoError(t, o4.Sign(TestNetScheme, k.sk))
	o4.Proofs.Proofs = append(o4.Proofs.Proofs, extra...)
	return []Order{o2, o3, o4}
}

func TestOrderProofsLegacyLimit(t *testing.T) {
	k := newTestOrderKeys(t)
	t.Run("signature only", func(t *testing.T) {
		for _, o := range newTestOrdersWithProofs(t, k, Buy) {
			ok, err := o.Valid()
			assert.NoError(t, err, "order version %d", o.GetVersion())
			assert.True(t, ok, "order version %d", o.GetVersion())
		}
	})
	t.Run("64-byte proof", func(t *testing.T) {
		for _, o := range newTestOrdersWithProofs(t, k, Buy, randomProof(t, LegacyMaxProofSize)) {
			ok, err := o.Valid()
			assert.NoError(t, err, "order version %d", o.GetVersion())
			assert.True(t, ok, "order version %d", o.GetVersion())
		}
	})
	t.Run("65-byte proof", func(t *testing.T) {
		for _, o := range newTestOrdersWithProofs(t, k, Buy, randomProof(t, LegacyMaxProofSize+1)) {
			ok, err := o.Valid()
			assert.EqualError(t, err, "invalid order proofs: too large proof (65), must be max 64 bytes",
				"order version %d", o.GetVersion())
			assert.False(t, ok, "order version %d", o.GetVersion())
		}
	})
	t.Run("9 proofs", func(t *testing.T) {
		extra := make([]B58Bytes, MaxProofsCount)
		for i := range extra {
			extra[i] = randomProof(t, crypto.SignatureSize)
		}
		for _, o := range newTestOrdersWithProofs(t, k, Buy, extra...) {
			ok, err := o.Valid()
			assert.EqualError(t, err, "invalid order proofs: too many proofs (9), only 8 allowed",
				"order version %d", o.GetVersion())
			assert.False(t, ok, "order version %d", o.GetVersion())
		}
	})
	t.Run("binary form parses but is invalid", func(t *testing.T) {
		for _, o := range newTestOrdersWithProofs(t, k, Buy, randomProof(t, LegacyMaxProofSize+1))[:2] {
			var ao Order
			switch to := o.(type) {
			case *OrderV2:
				b, err := to.MarshalBinary()
				require.NoError(t, err)
				o2 := new(OrderV2)
				require.NoError(t, o2.UnmarshalBinary(b))
				ao = o2
			case *OrderV3:
				b, err := to.MarshalBinary()
				require.NoError(t, err)
				o3 := new(OrderV3)
				require.NoError(t, o3.UnmarshalBinary(b))
				ao = o3
			default:
				require.FailNow(t, "unexpected order type")
			}
			_, err := ao.Valid()
			assert.EqualError(t, err, "invalid order proofs: too large proof (65), must be max 64 bytes")
		}
	})
}

func TestTransferWithProofsProtobufProofLimits(t *testing.T) {
	k := newTestOrderKeys(t)
	addr, err := NewAddressFromPublicKey(TestNetScheme, k.pk)
	require.NoError(t, err)
	newTx := func(t *testing.T, sizes ...int) []byte {
		tx := NewUnsignedTransferWithProofs(3, k.pk, NewOptionalAssetWaves(), NewOptionalAssetWaves(),
			1_700_000_000_000, 100, 100_000, NewRecipientFromAddress(addr), Attachment{})
		tx.Proofs = proofsOfSizes(t, sizes...)
		b, mErr := tx.MarshalSignedToProtobuf(TestNetScheme)
		require.NoError(t, mErr)
		return b
	}
	t.Run("max size proofs accepted", func(t *testing.T) {
		var tx TransferWithProofs
		require.NoError(t, tx.UnmarshalSignedFromProtobuf(newTx(t, RideV10MaxProofSize)))
		require.Len(t, tx.Proofs.Proofs, 1)
		assert.Len(t, tx.Proofs.Proofs[0], RideV10MaxProofSize)
		require.NoError(t, tx.UnmarshalSignedFromProtobuf(newTx(t, repeatSize(RideV10MaxProofSize, MaxProofsCount)...)))
		assert.Len(t, tx.Proofs.Proofs, MaxProofsCount)
	})
	t.Run("too large proof rejected", func(t *testing.T) {
		var tx TransferWithProofs
		assert.ErrorContains(t, tx.UnmarshalSignedFromProtobuf(newTx(t, 64, RideV10MaxProofSize+1)),
			"too large proof (4628), must be max 4627 bytes")
	})
	t.Run("too many proofs rejected", func(t *testing.T) {
		var tx TransferWithProofs
		assert.ErrorContains(t, tx.UnmarshalSignedFromProtobuf(newTx(t, repeatSize(64, MaxProofsCount+1)...)),
			"too many proofs (9), only 8 allowed")
	})
}

func TestExchangeWithProofsProtobufOrderProofLimit(t *testing.T) {
	k := newTestOrderKeys(t)
	seed, err := base58.Decode("8cLFt3NHL13H5JCBBgbJDkjjcPseZ1YNtqMWnZS1B2n9")
	require.NoError(t, err)
	msk, _, err := crypto.GenerateKeyPair(seed)
	require.NoError(t, err)
	newTx := func(t *testing.T, buy, sell Order) []byte {
		tx := NewUnsignedExchangeWithProofs(3, buy, sell, 12345, 100, 3, 3, 300_000, 1_700_000_000_000)
		require.NoError(t, tx.Sign(TestNetScheme, msk))
		b, mErr := tx.MarshalSignedToProtobuf(TestNetScheme)
		require.NoError(t, mErr)
		return b
	}
	okBuys := newTestOrdersWithProofs(t, k, Buy)
	okSells := newTestOrdersWithProofs(t, k, Sell)
	for _, sizes := range []struct {
		proof   B58Bytes
		wantErr string
	}{
		{randomProof(t, LegacyMaxProofSize), ""},
		{randomProof(t, LegacyMaxProofSize+1), "invalid order proofs: too large proof (65), must be max 64 bytes"},
	} {
		buys := newTestOrdersWithProofs(t, k, Buy, sizes.proof)
		sells := newTestOrdersWithProofs(t, k, Sell, sizes.proof)
		for i := range buys {
			for _, pair := range [][2]Order{{buys[i], okSells[i]}, {okBuys[i], sells[i]}} {
				var tx ExchangeWithProofs
				err = tx.UnmarshalSignedFromProtobuf(newTx(t, pair[0], pair[1]))
				if sizes.wantErr == "" {
					assert.NoError(t, err, "order version %d", buys[i].GetVersion())
					continue
				}
				assert.ErrorContains(t, err, sizes.wantErr, "order version %d", buys[i].GetVersion())
			}
		}
	}
}

// TestMaxSizeDataWithProofsProtobufRoundTrip checks the largest data transaction with the maximal number of proofs of
// the maximal size, see PBTransactionSpec.maxLength of Scala node.
func TestMaxSizeDataWithProofsProtobufRoundTrip(t *testing.T) {
	const (
		maxEntries = 5
		// PBTransactionSpec.maxLength: (DataTransaction.MaxBytes * 1.2).toInt +
		// Proofs.MaxProofs * (Proofs.MaxProofSizeRideV10 - Proofs.MaxProofSize + 1).
		scalaPBTransactionMaxLength = MaxDataWithProofsBytes*6/5 +
			MaxProofsCount*(RideV10MaxProofSize-LegacyMaxProofSize+1)
	)
	k := newTestOrderKeys(t)
	tx := NewUnsignedDataWithProofs(2, k.pk, 100*MinFee, 1_700_000_000_000)
	for i := range maxEntries {
		key := strings.Repeat(string(rune('a'+i)), MaxPBKeySize)
		require.NoError(t, tx.AppendEntry(&BinaryDataEntry{Key: key, Value: randomProof(t, MaxDataEntryValueSize)}))
	}
	require.Equal(t, MaxDataWithProofsV6PayloadBytes, tx.Entries.PayloadSize())
	tx.Proofs = proofsOfSizes(t, repeatSize(RideV10MaxProofSize, MaxProofsCount)...)

	b, err := tx.MarshalSignedToProtobuf(TestNetScheme)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(b), scalaPBTransactionMaxLength)

	msg := &PBTransactionMessage{Transaction: b}
	mb, err := msg.MarshalBinary()
	require.NoError(t, err)
	var received PBTransactionMessage
	_, err = received.ReadFrom(bytes.NewReader(mb))
	require.NoError(t, err)

	decoded, err := SignedTxFromProtobuf(received.Transaction)
	require.NoError(t, err)
	dtx, ok := decoded.(*DataWithProofs)
	require.True(t, ok, "unexpected transaction type %T", decoded)
	require.NoError(t, tx.GenerateID(TestNetScheme))
	require.NoError(t, dtx.GenerateID(TestNetScheme))
	assert.Equal(t, tx, dtx)
	assert.NoError(t, dtx.Proofs.Valid())

	again, err := dtx.MarshalSignedToProtobuf(TestNetScheme)
	require.NoError(t, err)
	assert.Equal(t, b, again)

	var direct DataWithProofs
	require.NoError(t, direct.UnmarshalSignedFromProtobuf(received.Transaction))
	require.NoError(t, direct.GenerateID(TestNetScheme))
	assert.Equal(t, tx, &direct)
}

// TestExchangeWithProofsBinaryOrderProofLimit checks that a binary exchange transaction, whose order proofs are parsed
// with the transaction proofs limit, is rejected by validation if an order proof is longer than 64 bytes.
func TestExchangeWithProofsBinaryOrderProofLimit(t *testing.T) {
	k := newTestOrderKeys(t)
	seed, err := base58.Decode("8cLFt3NHL13H5JCBBgbJDkjjcPseZ1YNtqMWnZS1B2n9")
	require.NoError(t, err)
	msk, _, err := crypto.GenerateKeyPair(seed)
	require.NoError(t, err)
	okBuys := newTestOrdersWithProofs(t, k, Buy)[:2] // Only OrderV2 and OrderV3 have binary form.
	okSells := newTestOrdersWithProofs(t, k, Sell)[:2]
	params := TransactionValidationParams{Scheme: TestNetScheme, CheckVersion: true}
	for _, tc := range []struct {
		proof   B58Bytes
		wantErr string
	}{
		{randomProof(t, LegacyMaxProofSize), ""},
		{randomProof(t, LegacyMaxProofSize+1), "invalid order proofs: too large proof (65), must be max 64 bytes"},
	} {
		buys := newTestOrdersWithProofs(t, k, Buy, tc.proof)[:2]
		sells := newTestOrdersWithProofs(t, k, Sell, tc.proof)[:2]
		for i := range buys {
			for j, pair := range [][2]Order{{buys[i], okSells[i]}, {okBuys[i], sells[i]}} {
				msg := fmt.Sprintf("order version %d, proof size %d, pair %d", buys[i].GetVersion(), len(tc.proof), j)
				tx := NewUnsignedExchangeWithProofs(2, pair[0], pair[1], 12345, 100, 3, 3, 300_000, 1_700_000_000_000)
				require.NoError(t, tx.Sign(TestNetScheme, msk), msg)
				b, mErr := tx.MarshalBinary(TestNetScheme)
				require.NoError(t, mErr, msg)
				var atx ExchangeWithProofs
				require.NoError(t, atx.UnmarshalBinary(b, TestNetScheme), msg)
				_, vErr := atx.Validate(params)
				if tc.wantErr == "" {
					assert.NoError(t, vErr, msg)
					continue
				}
				assert.ErrorContains(t, vErr, tc.wantErr, msg)
			}
		}
	}
}

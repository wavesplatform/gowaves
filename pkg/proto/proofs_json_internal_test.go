package proto

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/mr-tron/base58/base58"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
)

func proofsJSON(values ...string) string {
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = `"` + v + `"`
	}
	return "[" + strings.Join(quoted, ",") + "]"
}

func TestProofsV1JSONConstants(t *testing.T) {
	assert.Equal(t, 192, maxProofBase58Length)
	assert.Equal(t, 6172, maxProofBase64Length)
}

func TestProofsV1JSONRoundTrip(t *testing.T) {
	for _, sizes := range [][]int{
		{crypto.SignatureSize, RideV10MaxProofSize},
		{0, 1, 140, 1024, 2420},
		repeatSize(RideV10MaxProofSize, MaxProofsCount),
		{},
	} {
		p := proofsOfSizes(t, sizes...)
		js, err := json.Marshal(p)
		require.NoError(t, err)
		var ap ProofsV1
		require.NoError(t, json.Unmarshal(js, &ap), "sizes %v", sizes)
		assert.Equal(t, *p, ap, "sizes %v", sizes)
	}
}

func TestProofsV1MarshalJSONEncoding(t *testing.T) {
	p := proofsOfSizes(t, crypto.SignatureSize, 1023, 1024, RideV10MaxProofSize)
	js, err := json.Marshal(p)
	require.NoError(t, err)
	var values []string
	require.NoError(t, json.Unmarshal(js, &values))
	require.Len(t, values, 4)
	// Below 1024 bytes proofs are written in Base58, as Scala ByteStr.toString does.
	assert.Equal(t, base58.Encode(p.Proofs[0]), values[0])
	assert.Equal(t, base58.Encode(p.Proofs[1]), values[1])
	// From 1024 bytes on proofs are written in Base64 with the prefix.
	assert.Equal(t, "base64:"+base64.StdEncoding.EncodeToString(p.Proofs[2]), values[2])
	assert.Equal(t, "base64:"+base64.StdEncoding.EncodeToString(p.Proofs[3]), values[3])

	empty, err := json.Marshal(NewProofs())
	require.NoError(t, err)
	assert.JSONEq(t, "[]", string(empty))
}

func TestProofsV1UnmarshalJSONLimits(t *testing.T) {
	b64 := func(size int) string {
		return "base64:" + base64.StdEncoding.EncodeToString(make([]byte, size))
	}
	tests := []struct {
		name    string
		json    string
		sizes   []int
		wantErr string
	}{
		{name: "192 Base58 characters", json: proofsJSON(strings.Repeat("1", 192)), sizes: []int{192}},
		{name: "193 Base58 characters", json: proofsJSON(strings.Repeat("1", 193)),
			wantErr: "invalid proof #0: Base58 string is longer than 192 characters"},
		{name: "invalid Base58", json: proofsJSON("0OIl"),
			wantErr: "invalid proof #0: failed to decode Base58 string"},
		{name: "Base64 of max size", json: proofsJSON(b64(RideV10MaxProofSize)), sizes: []int{RideV10MaxProofSize}},
		{name: "Base64 too large", json: proofsJSON(b64(RideV10MaxProofSize + 1)),
			wantErr: "too large proof (4628), must be max 4627 bytes"},
		{name: "Base64 too long string", json: proofsJSON(b64(RideV10MaxProofSize + 3)),
			wantErr: "invalid proof #0: Base64 string is longer than 6172 characters"},
		{name: "short Base64", json: proofsJSON("base64:AQID"), sizes: []int{3}},
		{name: "empty Base64", json: proofsJSON("base64:"), sizes: []int{0}},
		{name: "unpadded Base64", json: proofsJSON("base64:AQI"), sizes: []int{2}},
		{name: "padded Base64", json: proofsJSON("base64:AQ=="), sizes: []int{1}},
		{name: "wrong Base64 padding", json: proofsJSON("base64:AQ="),
			wantErr: "invalid proof #0: failed to decode Base64 string"},
		{name: "Base64 with new line", json: proofsJSON(`base64:AQ\nID`),
			wantErr: "invalid proof #0: failed to decode Base64 string"},
		{name: "Base64 with carriage return", json: proofsJSON(`base64:AQ\rID`),
			wantErr: "invalid proof #0: failed to decode Base64 string"},
		// Scala Base64.decode strips the prefix once more.
		{name: "doubled Base64 prefix", json: proofsJSON("base64:base64:AQID"), sizes: []int{3}},
		{name: "doubled empty Base64 prefix", json: proofsJSON("base64:base64:"), sizes: []int{0}},
		{name: "tripled Base64 prefix", json: proofsJSON("base64:base64:base64:AQID"),
			wantErr: "invalid proof #0: failed to decode Base64 string"},
		{name: "invalid Base64", json: proofsJSON("base64:!!!!"),
			wantErr: "invalid proof #0: failed to decode Base64 string"},
		{name: "8 proofs", json: proofsJSON(repeatStrings("1", MaxProofsCount)...),
			sizes: repeatSize(1, MaxProofsCount)},
		{name: "9 proofs", json: proofsJSON(repeatStrings("1", MaxProofsCount+1)...),
			wantErr: "too many proofs (9), only 8 allowed"},
		{name: "not a string", json: "[1]", wantErr: "failed to unmarshal ProofsV1 from JSON"},
		{name: "not an array", json: `"1"`, wantErr: "failed to unmarshal ProofsV1 from JSON"},
		{name: "empty string", json: proofsJSON(""), sizes: []int{0}},
		{name: "empty array", json: "[]", sizes: []int{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var p ProofsV1
			err := json.Unmarshal([]byte(tc.json), &p)
			if tc.wantErr != "" {
				assert.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, proofsVersion, p.Version)
			require.NotNil(t, p.Proofs)
			require.Len(t, p.Proofs, len(tc.sizes))
			for i, s := range tc.sizes {
				assert.Len(t, p.Proofs[i], s, "proof #%d", i)
			}
		})
	}
}

func repeatStrings(s string, n int) []string {
	r := make([]string, n)
	for i := range r {
		r[i] = s
	}
	return r
}

// TestProofsV1JSONBase58Quirk pins the behaviour carried over from Scala: proofs shorter than 1024 bytes are written
// in Base58, but Base58 input is capped at 192 characters, so such a proof longer than about 140 bytes can't be read
// back. Before Ride V10 proofs were at most 64 bytes, so this never mattered.
func TestProofsV1JSONBase58Quirk(t *testing.T) {
	p := proofsOfSizes(t, 200)
	js, err := json.Marshal(p)
	require.NoError(t, err)
	var ap ProofsV1
	assert.ErrorContains(t, json.Unmarshal(js, &ap), "Base58 string is longer than 192 characters")
}

func TestExchangeWithProofsJSONOrderProofLimit(t *testing.T) {
	k := newTestOrderKeys(t)
	seed, err := base58.Decode("8cLFt3NHL13H5JCBBgbJDkjjcPseZ1YNtqMWnZS1B2n9")
	require.NoError(t, err)
	msk, _, err := crypto.GenerateKeyPair(seed)
	require.NoError(t, err)
	newTxJSON := func(t *testing.T, buy, sell Order) []byte {
		tx := NewUnsignedExchangeWithProofs(3, buy, sell, 12345, 100, 3, 3, 300_000, 1_700_000_000_000)
		require.NoError(t, tx.Sign(TestNetScheme, msk))
		js, mErr := json.Marshal(tx)
		require.NoError(t, mErr)
		return js
	}
	okBuys := newTestOrdersWithProofs(t, k, Buy)
	okSells := newTestOrdersWithProofs(t, k, Sell)
	for _, tc := range []struct {
		proof   B58Bytes
		wantErr string
	}{
		{randomProof(t, LegacyMaxProofSize), ""},
		{randomProof(t, LegacyMaxProofSize+1), "invalid order proofs: too large proof (65), must be max 64 bytes"},
		{randomProof(t, RideV10MaxProofSize), "invalid order proofs: too large proof (4627), must be max 64 bytes"},
	} {
		buys := newTestOrdersWithProofs(t, k, Buy, tc.proof)
		sells := newTestOrdersWithProofs(t, k, Sell, tc.proof)
		for i := range buys {
			for j, pair := range [][2]Order{{buys[i], okSells[i]}, {okBuys[i], sells[i]}} {
				msg := fmt.Sprintf("order version %d, proof size %d, pair %d", buys[i].GetVersion(), len(tc.proof), j)
				var tx ExchangeWithProofs
				err = json.Unmarshal(newTxJSON(t, pair[0], pair[1]), &tx)
				if tc.wantErr == "" {
					assert.NoError(t, err, msg)
					continue
				}
				assert.ErrorContains(t, err, tc.wantErr, msg)
			}
		}
	}
}

func TestExchangeWithProofsJSONLongTransactionProof(t *testing.T) {
	k := newTestOrderKeys(t)
	buys := newTestOrdersWithProofs(t, k, Buy)
	sells := newTestOrdersWithProofs(t, k, Sell)
	tx := NewUnsignedExchangeWithProofs(3, buys[2], sells[2], 12345, 100, 3, 3, 300_000, 1_700_000_000_000)
	tx.Proofs = proofsOfSizes(t, RideV10MaxProofSize)
	js, err := json.Marshal(tx)
	require.NoError(t, err)
	var atx ExchangeWithProofs
	require.NoError(t, json.Unmarshal(js, &atx))
	assert.Equal(t, *tx.Proofs, *atx.Proofs)
}

func TestExchangeWithProofsJSONNullOrder(t *testing.T) {
	k := newTestOrderKeys(t)
	buys := newTestOrdersWithProofs(t, k, Buy)
	sells := newTestOrdersWithProofs(t, k, Sell)
	tx := NewUnsignedExchangeWithProofs(3, buys[2], sells[2], 12345, 100, 3, 3, 300_000, 1_700_000_000_000)
	js, err := json.Marshal(tx)
	require.NoError(t, err)
	for _, field := range []string{"order1", "order2"} {
		// The duplicated key passes the order version recognition, but resets the order to nil.
		patched := append(bytes.Clone(bytes.TrimSuffix(js, []byte("}"))), fmt.Sprintf(`,%q:null}`, field)...)
		var atx ExchangeWithProofs
		assert.ErrorContains(t, json.Unmarshal(patched, &atx), field+" is missing")
	}
}

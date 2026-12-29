package state

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/mr-tron/base58"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/proto"
)

// Transactions of MainNet account 3P89Gonteikxhpup4ExAf5SaQyHVzeQqvNg, its public key 0100...00 is weak.
// The fixtures are responses of a public node to `/transactions/info/{id}`.
const (
	// Height 273834. The node returned this one, but several payments have the same signature, that is also their ID.
	wkMainNetPayment = "5jpwaJnERa8Gr1ChgrNYnmxm2EtZ4KHC5bW1ZLL7LCY1bUV9gFWFAGjpJaPDCawmFzguqGBgYDyeocpEsKWeYDM1"
	// Height 1164877, the account has no script yet.
	wkMainNetTransfer = "G28b6gsotZC16e47Ld1iDqw6GFrh3ywWXtjWvwNoQdio"
	// Height 1190238, sets the first script of the account, so it is still checked by the signature.
	wkMainNetFirstSetScript = "Bzfwcon2xB5uqbERQhTtMN82aaKsyWZfRBYL8W6M4pAE"
	// Height 1196193, replaces the script, so it is checked by the first script and not by the signature.
	wkMainNetSecondSetScript = "2WHmoxoKx5neQxMaQFvBQgRihoEF8YkxHiMETJNaYELb"
)

// loadWKMainNetTx reads the fixture to the transaction, the ID of which must be empty after the call of resetID.
// The ID is generated again, so the test fails if the fixture differs from the transaction in the blockchain.
func loadWKMainNetTx(t *testing.T, id string, tx proto.Transaction, resetID func()) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "weak_keys", id+".json"))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(data, tx))
	resetID()
	txID, err := tx.GetID(proto.MainNetScheme)
	require.NoError(t, err)
	require.Equal(t, id, base58.Encode(txID))
}

func loadWKMainNetSetScript(t *testing.T, id string) *proto.SetScriptWithProofs {
	t.Helper()
	tx := new(proto.SetScriptWithProofs)
	loadWKMainNetTx(t, id, tx, func() { tx.ID = nil })
	require.True(t, crypto.IsWeakPublicKey(tx.SenderPK))
	return tx
}

// TestCheckTxMainNetWeakKeys checks that the transactions with a weak key in the history of MainNet stay valid.
// All of them are far below the activation height of Ride V6, which is 3180000.
func TestCheckTxMainNetWeakKeys(t *testing.T) {
	params := proto.TransactionValidationParams{Scheme: proto.MainNetScheme}
	check := func(tx proto.Transaction, checkTxSig, rideV6Activated bool) error {
		return checkTx(tx, checkTxSig, true, true, rideV6Activated, params)
	}

	t.Run("transfer", func(t *testing.T) {
		tx := new(proto.TransferWithSig)
		loadWKMainNetTx(t, wkMainNetTransfer, tx, func() { tx.ID = nil })
		require.True(t, crypto.IsWeakPublicKey(tx.SenderPK))
		assert.NoError(t, check(tx, true, false))
		assert.ErrorContains(t, check(tx, true, true), wkWeakKeyError)
	})
	t.Run("set script of account without script", func(t *testing.T) {
		tx := loadWKMainNetSetScript(t, wkMainNetFirstSetScript)
		assert.NoError(t, check(tx, true, false))
		assert.ErrorContains(t, check(tx, true, true), wkWeakKeyError)
	})
	t.Run("set script of account with script", func(t *testing.T) {
		const checksumSize = 4
		tx := loadWKMainNetSetScript(t, wkMainNetSecondSetScript)
		// The script is `sigVerify(tx.bodyBytes, tx.proofs[0], key)`, the key is right before the checksum.
		script := loadWKMainNetSetScript(t, wkMainNetFirstSetScript).Script
		require.Greater(t, len(script), crypto.PublicKeySize+checksumSize)
		end := len(script) - checksumSize
		scriptPK, err := crypto.NewPublicKeyFromBytes(script[end-crypto.PublicKeySize : end])
		require.NoError(t, err)
		require.False(t, crypto.IsWeakPublicKey(scriptPK))
		ok, err := tx.Verify(proto.MainNetScheme, scriptPK)
		require.NoError(t, err)
		require.True(t, ok)

		for _, rideV6Activated := range []bool{false, true} {
			assert.NoError(t, check(tx, false, rideV6Activated))
			assert.Error(t, check(tx, true, rideV6Activated), "it is not a signature of the account")
		}
	})
	t.Run("payment is never checked", func(t *testing.T) {
		tx := new(proto.Payment)
		loadWKMainNetTx(t, wkMainNetPayment, tx, func() {
			tx.Signature = tx.ID // The node returns the signature of a payment only as its ID and proof.
			tx.ID = nil
		})
		require.True(t, crypto.IsWeakPublicKey(tx.SenderPK))
		for _, rideV6Activated := range []bool{false, true} {
			assert.NoError(t, check(tx, true, rideV6Activated))
		}
	})
}

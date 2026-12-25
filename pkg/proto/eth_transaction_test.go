package proto

import (
	"encoding/json"
	"fmt"
	"math/big"
	"strings"
	"testing"

	"github.com/mr-tron/base58"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/proto/ethabi"
)

func TestEthereumTransaction_GetID(t *testing.T) {
	tests := []struct {
		canonicalTxHex string
		expectedIDHex  string
	}{
		{"0x02f86b010284b6ed1ad4856e3c18e22d82520894b69f3f0f21d129d91fc739e0479196bc7f40707e8080c001a02e9ef96d454f7be05ea62c0eb0fac824b6e6161b748c3331c13d988912359ef4a04981e8f8de5be878fa908f8ab128f630caec9eacfa30a2aa06a6be91a0e7db8c", "0xf5e939a88de581f164ac8308d49665d2694ed39b0ce31bfadb4f647d063153be"},
		{"0x02f8b501831fbbb48501cda3524085e8d4a5100083011e7294dac17f958d2ee523a2206206994597c13d831ec780b844a9059cbb000000000000000000000000dcdfe867dcc12d3b33be19fad8c6fe8dca945788000000000000000000000000000000000000000000000000000000000a60e5b0c001a040af00637d5e9365b6caeda07fb9645c3748ba276d59e6fe8abd73192b466deaa06400d246969a37b555bbba8de4d1dabf567548d4530a6be12441004f5400b9e2", "0x9add008e75c5d42297e8c95525715e6c740d18c9dc663a0c44ddde8847c79fc4"},
		{"0x02f902330181d7846f75ef80850df8475800830286ab94ba12222222228d8ba445958a75a0704d566bf2c880b901c452bbbe2900000000000000000000000000000000000000000000000000000000000000e00000000000000000000000006c8ed7774b061c9ea95e5826b57070ce19811f4e00000000000000000000000000000000000000000000000000000000000000000000000000000000000000006c8ed7774b061c9ea95e5826b57070ce19811f4e0000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000001d1ced3dd30fc9d26ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff6aa8a7b23f7b3875a966ddcc83d5b675cc9af54b00020000000000000000008e0000000000000000000000000000000000000000000000000000000000000000000000000000000000000000a0b86991c6218b36c1d19d4a2e9eb0ce3606eb480000000000000000000000006b4d5e9ec2acea23d4110f4803da99e25443c5df00000000000000000000000000000000000000000000000000000002540be40000000000000000000000000000000000000000000000000000000000000000c00000000000000000000000000000000000000000000000000000000000000000c080a0bd39f7d952aed3559cc10804691cebe8075d0d710a16c58a9cdfd01bccd52cf0a03c971b321685f0095510da734fbd778fe92237267c3d415cb402a5e01ca82e0c", "0x8050e257f11d1b5aa4fbc370a08413b0860d6bc20fd2bb8965a554f5df307e18"},
		{"0xf86e82146f8513532f83b3825208949c4c39e3cd2f3d0d930e4c065af5ea4a1fcb4a6e880342e341423780008025a086bd7bec8019f17fe77be36468656c9ede915514f1fc158a4eee8a36264b8315a0205b9fa92365441fd7c06fdce3f9d431007bfeb0253032fc1f6364683bff37c5", "0x17594cb0532b464031f794a87296efe4bf8f69d8a80ca024ca2b7b6634021004"},
		{"0xf9066d8233ff851514022c80830dbba094deeb86214606ccd4ccc908c302466485c6643ffa80b90604f4acd7e8000000000000000000000000000000000000000000000000000000000000004000000000000000000000000000000000000000000000000000000000000005800000000000000000000000000000000000000000000000000000000000000520000000000000000000000000000000000000000000000000000000000000006000000000000000000000000000000000000000000000000000000000000004a00000000000000000000000002bee0effe7bf36a7de87476b42f03b4be15212880000000000000000000000000000000000000000000000000000000000000420000000000000000000000000000000000000000000000000000000000000004000000000000000000000000000000000000000000000000000000000000003a00000000000000000000000000000000000000000000000000000000000000340000000000000000000000000000000000000000000000000000000000000010000000000000000000000000000000000000000000000000000000000000002c0000000000000000000000000000000000000000000000000000000006077c46700000000000000000000000000000000000000000000008567c3426fda2ddc300000000000000000000000000000000000000000000000000de0b6b3a764000000000000000000000000000000000000000000000000000598e94928efa010df0000000000000000000000000000000000000000000000859a06ee465d72c5e700000000000000000000000000000000000000000000001e13f735d38e82800000000000000000000000000000000000000000000000000000000000000001a0000000000000000000000000000000000000000000000085d84212ad677400000000000000000000000000000000000000000000000000000de0b6b3a76400000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000006077c45e0000000000000000000000000000000000000000000000000000000000000003be606dbe281fd7d1c7b0022054377ea9fc70e908f4339af7d47408af278e80010000000000000000000000008fa7490cedb7207281a5ceabee12773046de664e000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000001200000000000000000000000000000000000000000000000000000000000000060000000000000000000000000000000000000000000000d0dffbd959968a400000000000000000000000000000000000000000000000000000000000000000004000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000414c33b5ebdd7e016864590b0502d7b491caaabfb8c3324d5710a8657257e4a145163d290e0f4a6e6c7c7f32bd123e658e3d47358a1f885a53ff21ae4a34d8c3da1b000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000041ea246374b5c774b7b9941aab595cb9342b1cead78b5d9083fdc636f0b4f448dc4805b47fce465bf204f2434b546368c7bdd370d9e9ca7d59d2e72c2fc43428e81c000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000041c038f1bc783c5dd9dd0a5f29f9c3c98d5b8e090c558ab95d01e6460ac192c04e5999f6b96e255b90a335b6b244389e104cddcbd4208642d30196fd0be36a13191b0000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000419ed5e90dcae2583f9d010530a7cb3f2a64472c0aee87e97ad5cc0abc6a584c3044c5aedc3a6d8ec6b86bc282c19df5174b2fe15b66e68dd1dd169e6081d0f9851b0000000000000000000000000000000000000000000000000000000000000026a0aeeb2fc81a6a27d1ecd0a321caed2012abcda1f95b461066bdad39006759ac30a04d6a015a42ac497908909ea58144e29c4489c2e3881910ac0ce6cba66e8cf85f", "0xb6423291ae04df21fc8f85b00800418912982410c99fa56abc30b24d704dc4b7"},
	}
	for _, tc := range tests {
		canonical, err := DecodeFromHexString(tc.canonicalTxHex)
		require.NoError(t, err)

		var ethTx EthereumTransaction
		err = ethTx.DecodeCanonical(canonical)
		require.NoError(t, err)

		// dummy scheme argument
		actualID, err := ethTx.GetID(0)
		require.NoError(t, err, "failed to generate transaction ID")

		actualIDHex := EncodeToHexString(actualID)
		require.Equal(t, tc.expectedIDHex, actualIDHex, "ids don't equal")
	}
}

func TestEthereumTransaction_MerkleBytes(t *testing.T) {
	tests := []struct {
		canonicalTxHex string
	}{
		{"0x02f86b010284b6ed1ad4856e3c18e22d82520894b69f3f0f21d129d91fc739e0479196bc7f40707e8080c001a02e9ef96d454f7be05ea62c0eb0fac824b6e6161b748c3331c13d988912359ef4a04981e8f8de5be878fa908f8ab128f630caec9eacfa30a2aa06a6be91a0e7db8c"},
		{"0x02f8b501831fbbb48501cda3524085e8d4a5100083011e7294dac17f958d2ee523a2206206994597c13d831ec780b844a9059cbb000000000000000000000000dcdfe867dcc12d3b33be19fad8c6fe8dca945788000000000000000000000000000000000000000000000000000000000a60e5b0c001a040af00637d5e9365b6caeda07fb9645c3748ba276d59e6fe8abd73192b466deaa06400d246969a37b555bbba8de4d1dabf567548d4530a6be12441004f5400b9e2"},
		{"0x02f902330181d7846f75ef80850df8475800830286ab94ba12222222228d8ba445958a75a0704d566bf2c880b901c452bbbe2900000000000000000000000000000000000000000000000000000000000000e00000000000000000000000006c8ed7774b061c9ea95e5826b57070ce19811f4e00000000000000000000000000000000000000000000000000000000000000000000000000000000000000006c8ed7774b061c9ea95e5826b57070ce19811f4e0000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000001d1ced3dd30fc9d26ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff6aa8a7b23f7b3875a966ddcc83d5b675cc9af54b00020000000000000000008e0000000000000000000000000000000000000000000000000000000000000000000000000000000000000000a0b86991c6218b36c1d19d4a2e9eb0ce3606eb480000000000000000000000006b4d5e9ec2acea23d4110f4803da99e25443c5df00000000000000000000000000000000000000000000000000000002540be40000000000000000000000000000000000000000000000000000000000000000c00000000000000000000000000000000000000000000000000000000000000000c080a0bd39f7d952aed3559cc10804691cebe8075d0d710a16c58a9cdfd01bccd52cf0a03c971b321685f0095510da734fbd778fe92237267c3d415cb402a5e01ca82e0c"},
		{"0xf86e82146f8513532f83b3825208949c4c39e3cd2f3d0d930e4c065af5ea4a1fcb4a6e880342e341423780008025a086bd7bec8019f17fe77be36468656c9ede915514f1fc158a4eee8a36264b8315a0205b9fa92365441fd7c06fdce3f9d431007bfeb0253032fc1f6364683bff37c5"},
		{"0xf9066d8233ff851514022c80830dbba094deeb86214606ccd4ccc908c302466485c6643ffa80b90604f4acd7e8000000000000000000000000000000000000000000000000000000000000004000000000000000000000000000000000000000000000000000000000000005800000000000000000000000000000000000000000000000000000000000000520000000000000000000000000000000000000000000000000000000000000006000000000000000000000000000000000000000000000000000000000000004a00000000000000000000000002bee0effe7bf36a7de87476b42f03b4be15212880000000000000000000000000000000000000000000000000000000000000420000000000000000000000000000000000000000000000000000000000000004000000000000000000000000000000000000000000000000000000000000003a00000000000000000000000000000000000000000000000000000000000000340000000000000000000000000000000000000000000000000000000000000010000000000000000000000000000000000000000000000000000000000000002c0000000000000000000000000000000000000000000000000000000006077c46700000000000000000000000000000000000000000000008567c3426fda2ddc300000000000000000000000000000000000000000000000000de0b6b3a764000000000000000000000000000000000000000000000000000598e94928efa010df0000000000000000000000000000000000000000000000859a06ee465d72c5e700000000000000000000000000000000000000000000001e13f735d38e82800000000000000000000000000000000000000000000000000000000000000001a0000000000000000000000000000000000000000000000085d84212ad677400000000000000000000000000000000000000000000000000000de0b6b3a76400000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000006077c45e0000000000000000000000000000000000000000000000000000000000000003be606dbe281fd7d1c7b0022054377ea9fc70e908f4339af7d47408af278e80010000000000000000000000008fa7490cedb7207281a5ceabee12773046de664e000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000001200000000000000000000000000000000000000000000000000000000000000060000000000000000000000000000000000000000000000d0dffbd959968a400000000000000000000000000000000000000000000000000000000000000000004000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000414c33b5ebdd7e016864590b0502d7b491caaabfb8c3324d5710a8657257e4a145163d290e0f4a6e6c7c7f32bd123e658e3d47358a1f885a53ff21ae4a34d8c3da1b000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000041ea246374b5c774b7b9941aab595cb9342b1cead78b5d9083fdc636f0b4f448dc4805b47fce465bf204f2434b546368c7bdd370d9e9ca7d59d2e72c2fc43428e81c000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000041c038f1bc783c5dd9dd0a5f29f9c3c98d5b8e090c558ab95d01e6460ac192c04e5999f6b96e255b90a335b6b244389e104cddcbd4208642d30196fd0be36a13191b0000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000419ed5e90dcae2583f9d010530a7cb3f2a64472c0aee87e97ad5cc0abc6a584c3044c5aedc3a6d8ec6b86bc282c19df5174b2fe15b66e68dd1dd169e6081d0f9851b0000000000000000000000000000000000000000000000000000000000000026a0aeeb2fc81a6a27d1ecd0a321caed2012abcda1f95b461066bdad39006759ac30a04d6a015a42ac497908909ea58144e29c4489c2e3881910ac0ce6cba66e8cf85f"},
	}
	for _, tc := range tests {
		canonical, err := DecodeFromHexString(tc.canonicalTxHex)
		require.NoError(t, err)

		var ethTx EthereumTransaction
		err = ethTx.DecodeCanonical(canonical)
		require.NoError(t, err)

		expectedMerkleBytes := canonical
		actualMerkleBytes, err := ethTx.MerkleBytes(0)
		require.NoError(t, err)

		require.Equal(t, expectedMerkleBytes, actualMerkleBytes)
	}
}

func TestEthereumTransaction_DecodeCanonical_EncodeCanonical(t *testing.T) {
	const hexTxData = "0xf9011186017ca38c6ddf8502540be4008307a120942ad9f1f20af320b1bb556a4932bf964ed9b4fb0180b8a43e08c2280000000000000000000000000000000000000000000000000000000000000040000000000000000000000000000000000000000000000000000000000000008000000000000000000000000000000000000000000000000000000000000000057361666473000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000081c9a0b5cd5ec65e933de94eddcf49e88441cb8c332e0c8f40439b7405d09e4300e6b4a07ccb30028aa8da93242bdc734860c8209f6f3b8fd0e40419f54fcb28db1d4a1c"

	txData, err := DecodeFromHexString(hexTxData)
	require.NoError(t, err)

	var tx EthereumTransaction
	err = tx.DecodeCanonical(txData)
	require.NoError(t, err)
	require.Equal(t, EthereumLegacyTxType, tx.EthereumTxType())

	encodedTxData, err := tx.EncodeCanonical()
	require.NoError(t, err)
	encodedHexTxData := EncodeToHexString(encodedTxData)
	require.Equal(t, hexTxData, encodedHexTxData)
}

func TestEthereumTransactionFromScalaJSON(t *testing.T) {
	const js = `{
        "type": 18,
        "id": "2Mk4jcXFuN1mDzMeXdLGCMnfL3hhVKXLhYCdzt5MthKk",
        "fee": 100000,
        "feeAssetId": null,
        "timestamp": 1653299401495,
        "version": 1,
        "chainId": 84,
        "bytes": "0xf8b1860180f052d3178502540be400830186a094f776eaf7f783ca65db6e13ee023bcf582995a9c180b844a9059cbb000000000000000000000000779fab3c8bf30f1cea7ac195596232372638344d0000000000000000000000000000000000000000000000000000000000004e2081cca054e074c4d97a283f4b4d41c97fc48d5dcb65ae18ab07501c5e842560f39aaeffa05a65c374be6138195d768a077ea7c15d3831e71af2058071e924a199009e72ac",
        "sender": "3N81NwRm3r9h7tWFq2QufbCQCc9ajieC33s",
        "senderPublicKey": "49KhYiWgG2MRRqYBVKY1ZNhwMoCS52BeuHhdcCVnGvuA4fMHYMKL3pUZ3JRe51trPSBPmyiFVzAwtyXCvcPK3Xj7",
        "applicationStatus": "succeeded"
      }`
	tx := &EthereumTransaction{}
	err := json.Unmarshal([]byte(js), tx)
	require.NoError(t, err)
	assert.Equal(t, 1, int(tx.GetVersion()))
	expID, err := base58.Decode("2Mk4jcXFuN1mDzMeXdLGCMnfL3hhVKXLhYCdzt5MthKk")
	require.NoError(t, err)
	id, err := tx.GetID(TestNetScheme)
	require.NoError(t, err)
	assert.Equal(t, expID, id)
	assert.Equal(t, 100000, int(tx.GetFee()))
	assert.Equal(t, 1653299401495, int(tx.GetTimestamp()))
	assert.Equal(t, 1, int(tx.GetVersion()))
	expSender, err := base58.Decode("3N81NwRm3r9h7tWFq2QufbCQCc9ajieC33s")
	require.NoError(t, err)
	ethSender, err := tx.GetSender(TestNetScheme)
	require.NoError(t, err)
	sender, err := ethSender.ToWavesAddress(TestNetScheme)
	require.NoError(t, err)
	assert.Equal(t, expSender, sender.Bytes())
	expSenderPK, err := base58.Decode("49KhYiWgG2MRRqYBVKY1ZNhwMoCS52BeuHhdcCVnGvuA4fMHYMKL3pUZ3JRe51trPSBPmyiFVzAwtyXCvcPK3Xj7")
	require.NoError(t, err)
	senderPK, err := tx.Verify()
	require.NoError(t, err)
	pk, err := senderPK.MarshalBinary()
	require.NoError(t, err)
	assert.Equal(t, expSenderPK, pk)
}

func TestEthABIDataTypeToArgument(t *testing.T) {
	hugeInt, ok := new(big.Int).SetString("123454323456434285767546723400991456870502323864587234659828639850098161345465903596567", 10)
	require.True(t, ok)

	tests := []struct {
		inputDataType    ethabi.DataType
		expectedRideType Argument
		err              string
	}{
		{ethabi.Int(5345345), &IntegerArgument{Value: 5345345}, ""},
		{ethabi.Bool(true), &BooleanArgument{Value: true}, ""},
		{ethabi.Bool(false), &BooleanArgument{Value: false}, ""},
		{ethabi.Bytes("#This is Test bytes!"), &BinaryArgument{Value: []byte("#This is Test bytes!")}, ""},
		{ethabi.String("This is @ Test string!"), &StringArgument{Value: "This is @ Test string!"}, ""},
		{
			inputDataType: ethabi.List{
				ethabi.Int(453),
				ethabi.Bool(true),
				ethabi.String("the best test string ever!"),
				ethabi.Bytes("command and conquer!"),
				ethabi.List{
					ethabi.Bytes("one more"),
					ethabi.Bool(false),
				},
			},
			expectedRideType: &ListArgument{Items: Arguments{
				&IntegerArgument{Value: 453},
				&BooleanArgument{Value: true},
				&StringArgument{Value: "the best test string ever!"},
				&BinaryArgument{Value: []byte("command and conquer!")},
				&ListArgument{Items: Arguments{
					&BinaryArgument{Value: []byte("one more")},
					&BooleanArgument{Value: false},
				}},
			}},
			err: "",
		},
		{ethabi.BigInt{V: hugeInt}, nil, "ethabi.DataType (ethabi.BigInt) to Argument conversion is not supported"},
	}
	for _, tc := range tests {
		actualRideType, err := ethABIDataTypeToArgument(tc.inputDataType)
		if tc.err == "" {
			assert.NoError(t, err)
			assert.Equal(t, tc.expectedRideType, actualRideType)
		} else {
			assert.EqualError(t, err, tc.err)
		}
	}
}

func TestEthereumInvokeScriptTxKind_ValidateCallData(t *testing.T) {
	exampleDapp := MustAddressFromString("3MXLD5eVtKEswHWD5p841dKSzqYgBBV1jeA")
	repeatArg := func(arg ethabi.DecodedArg, cnt int) []ethabi.DecodedArg {
		args := make([]ethabi.DecodedArg, cnt)
		for i := range args {
			args[i] = arg
		}
		return args
	}
	tests := []struct {
		callData ethabi.DecodedCallData
		err      string
	}{
		{
			callData: ethabi.DecodedCallData{
				Name: "ok",
				Inputs: []ethabi.DecodedArg{
					{Soltype: ethabi.Argument{}, Value: ethabi.Int(100500)},
					{Soltype: ethabi.Argument{}, Value: ethabi.Bool(true)},
					{Soltype: ethabi.Argument{}, Value: ethabi.Bool(false)},
					{Soltype: ethabi.Argument{}, Value: ethabi.String("kekekekek")},
					{Soltype: ethabi.Argument{}, Value: ethabi.Bytes([]byte{1, 2, 3, 42, 21})},
					{Soltype: ethabi.Argument{}, Value: ethabi.List{ethabi.Int(100500), ethabi.Bool(true)}},
				},
				Payments: []ethabi.Payment{{Amount: 21}, {PresentAssetID: true, AssetID: crypto.Digest{1, 2, 3}, Amount: 42}},
			},
			err: "",
		},
		{
			callData: ethabi.DecodedCallData{
				Name: "fail",
				Inputs: []ethabi.DecodedArg{
					{Soltype: ethabi.Argument{}, Value: ethabi.Bool(true)},
					{Soltype: ethabi.Argument{}, Value: ethabi.Bool(false)},
					{Soltype: ethabi.Argument{}, Value: ethabi.BigInt{V: big.NewInt(100500)}},
				},
				Payments: []ethabi.Payment{{Amount: 42}, {PresentAssetID: true, AssetID: crypto.Digest{1, 2, 3}, Amount: 21}},
			},
			err: "failed to convert decoded data inputs: failed to convert ethabi.DataType (ethabi.BigInt) to Argument at 2 inputs position: ethabi.DataType (ethabi.BigInt) to Argument conversion is not supported",
		},
		{
			callData: ethabi.DecodedCallData{
				Name:     "fail",
				Inputs:   []ethabi.DecodedArg{{Soltype: ethabi.Argument{}, Value: ethabi.String(strings.Repeat("F", 5050))}},
				Payments: []ethabi.Payment{{Amount: 11}, {PresentAssetID: true, AssetID: crypto.Digest{1, 2, 3}, Amount: 22}},
			},
			err: "ethereum tx calldata too big: max 5120, got 5139",
		},
		{
			callData: ethabi.DecodedCallData{
				Name:     strings.Repeat("F", maxFunctionNameBytes+1),
				Inputs:   []ethabi.DecodedArg{{Soltype: ethabi.Argument{}, Value: ethabi.String(strings.Repeat("F", 5050))}},
				Payments: []ethabi.Payment{{Amount: 11}, {PresentAssetID: true, AssetID: crypto.Digest{1, 2, 3}, Amount: 22}},
			},
			err: "function call validation failed: function name is too big",
		},
		{
			callData: ethabi.DecodedCallData{
				Name:     "fail",
				Inputs:   repeatArg(ethabi.DecodedArg{Soltype: ethabi.Argument{}, Value: ethabi.String(strings.Repeat("F", 5050))}, maxArguments+1),
				Payments: []ethabi.Payment{{Amount: 11}, {PresentAssetID: true, AssetID: crypto.Digest{1, 2, 3}, Amount: 22}},
			},
			err: "function call validation failed: too many arguments",
		},
	}
	for i, tc := range tests {
		t.Run(fmt.Sprintf("%d", i+1), func(t *testing.T) {
			kind := NewEthereumInvokeScriptTxKind(tc.callData)
			err := kind.ValidateCallData(exampleDapp)
			if tc.err == "" {
				assert.NoError(t, err)
			} else {
				assert.EqualError(t, err, tc.err)
			}
		})
	}
}

// TestEthereumTransactionValidateRejectsAnotherChainID checks that an Ethereum transaction with another chain ID
// is rejected unconditionally. Scala does it only with `Blockchain.strictEthSignatureChecks` on, but every
// such transaction on the Waves networks would fail it, so Gowaves has always rejected them.
func TestEthereumTransactionValidateRejectsAnotherChainID(t *testing.T) {
	data, err := DecodeFromHexString(legacyTxTransfer) // Ethereum mainnet transaction, chain ID 1
	require.NoError(t, err)
	var tx EthereumTransaction
	require.NoError(t, tx.DecodeCanonical(data))
	require.Zero(t, tx.ChainId().Cmp(big.NewInt(1)))

	_, err = tx.Validate(TransactionValidationParams{Scheme: TestNetScheme, CheckVersion: true})
	assert.EqualError(t, err, "Address belongs to another network: expected: 84(T), actual: 1(\x01)")
}

// TestEthereumTransactionVerifyRejectsNonCanonicalSignature checks that an Ethereum transaction signature with
// the upper range S value (ECDSA malleability) is rejected unconditionally. Scala does it only with
// `Blockchain.strictEthSignatureChecks` on, Gowaves has always rejected such signatures.
func TestEthereumTransactionVerifyRejectsNonCanonicalSignature(t *testing.T) {
	data, err := DecodeFromHexString(legacyTxTransfer)
	require.NoError(t, err)

	var canonical EthereumTransaction
	require.NoError(t, canonical.DecodeCanonical(data))
	pk, err := canonical.Verify()
	require.NoError(t, err)

	var malleable EthereumTransaction
	require.NoError(t, malleable.DecodeCanonical(data))
	inner, ok := malleable.inner.(*EthereumLegacyTx)
	require.True(t, ok)
	require.LessOrEqual(t, inner.S.Cmp(secp256k1halfN), 0, "original S must be canonical")
	// (R, N-S) with the flipped recovery ID is the same signature in its other, non-canonical form.
	inner.S = new(big.Int).Sub(secp256k1N, inner.S)
	switch inner.V.Uint64() {
	case 37:
		inner.V = big.NewInt(38)
	case 38:
		inner.V = big.NewInt(37)
	default:
		require.FailNow(t, "unexpected V value", "V=%s", inner.V.String())
	}
	_, err = malleable.Verify()
	require.ErrorIs(t, err, ErrInvalidSig)

	// Sanity check: without the malleability check the flipped signature recovers the same key.
	recID := byte(inner.V.Uint64() - 37)
	var sig [EthereumSignatureLength]byte
	inner.R.FillBytes(sig[:32])
	inner.S.FillBytes(sig[32:64])
	sig[64] = recID
	signer := MakeEthereumSigner(malleable.ChainId())
	hash := signer.Hash(&malleable)
	recovered, err := crypto.ECDSARecoverPublicKey(hash[:], sig[:])
	require.NoError(t, err)
	assert.Equal(t, pk.SerializeXYCoordinates(), (*EthereumPublicKey)(recovered).SerializeXYCoordinates())
}

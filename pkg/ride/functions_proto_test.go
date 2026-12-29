package ride

import (
	"bytes"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	stderrs "errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mr-tron/base58"
	"github.com/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/crypto/cryptotest"
	"github.com/wavesplatform/gowaves/pkg/keyvalue"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/proto/ethabi"
	"github.com/wavesplatform/gowaves/pkg/ride/ast"
	ridec "github.com/wavesplatform/gowaves/pkg/ride/compiler"

	"github.com/wavesplatform/gowaves/pkg/ride/meta"
	"github.com/wavesplatform/gowaves/pkg/types"
	"github.com/wavesplatform/gowaves/pkg/util/byte_helpers"
)

func TestAddressFromString(t *testing.T) {
	te := NewMockEnvironment(t)
	te.EXPECT().scheme().Return(byte('W')).Maybe()
	te.EXPECT().rideV6Activated().Return(false).Maybe()
	ma, err := proto.NewAddressFromString("3PJaDyprvekvPXPuAtxrapacuDJopgJRaU3")
	require.NoError(t, err)
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideString(ma.String())}, false, rideAddress(ma)},
		{[]rideType{rideString("3MpV2xvvcWUcv8FLDKJ9ZRrQpEyF8nFwRUM")}, false, rideUnit{}},
		{[]rideType{rideString("fake address")}, false, rideUnit{}},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{}, true, nil},
		{[]rideType{rideInt(12345)}, true, nil},
		{[]rideType{rideString("dsfjsadfl"), rideInt(12345)}, true, nil},
	} {
		r, err := addressFromString(te, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestAddressValueFromString(t *testing.T) {
	te := NewMockEnvironment(t)
	te.EXPECT().scheme().Return(byte('W')).Maybe()
	ma, err := proto.NewAddressFromString("3PJaDyprvekvPXPuAtxrapacuDJopgJRaU3")
	require.NoError(t, err)
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideString(ma.String())}, false, rideAddress(ma)},
		{[]rideType{rideString("3MpV2xvvcWUcv8FLDKJ9ZRrQpEyF8nFwRUM")}, true, nil},
		{[]rideType{rideString("fake address")}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{}, true, nil},
		{[]rideType{rideInt(12345)}, true, nil},
		{[]rideType{rideString("dsfjsadfl"), rideInt(12345)}, true, nil},
	} {
		r, err := addressValueFromString(te, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestTransactionByID(t *testing.T) {
	t.SkipNow()
}

func TestTransactionHeightByID(t *testing.T) {
	t.SkipNow()
}

func TestAssetBalanceV3(t *testing.T) {
	ss := types.NewMockSmartState(t)
	ss.EXPECT().NewestAssetBalance(mock.Anything, mock.Anything).RunAndReturn(
		func(_ proto.Recipient, _ crypto.Digest) (uint64, error) {
			return 42, nil
		}).Maybe()
	ss.EXPECT().NewestWavesBalance(mock.Anything).RunAndReturn(func(_ proto.Recipient) (uint64, error) {
		return 21, nil
	}).Maybe()
	te := NewMockEnvironment(t)
	te.EXPECT().state().Return(ss).Maybe()
	testCases := []struct {
		expectedBalance rideType
		assetID         rideType
		expectErr       bool
	}{
		{expectedBalance: rideInt(21), assetID: rideUnit{}, expectErr: false},
		{expectedBalance: rideInt(42), assetID: make(rideByteVector, crypto.DigestSize), expectErr: false},
		{expectedBalance: rideInt(0), assetID: rideByteVector(nil), expectErr: false},
		{expectedBalance: rideInt(0), assetID: rideByteVector([]byte{}), expectErr: false},
		{expectedBalance: rideInt(0), assetID: make(rideByteVector, 7), expectErr: false},
		{expectedBalance: rideInt(0), assetID: make(rideByteVector, 33), expectErr: false},
		{expectedBalance: nil, assetID: rideInt(0), expectErr: true},
	}
	for _, tc := range testCases {
		balance, err := assetBalanceV3(te, rideAddress{}, tc.assetID)
		if tc.expectErr {
			require.Error(t, err)
		} else {
			require.NoError(t, err)
		}
		require.Equal(t, tc.expectedBalance, balance)
	}
}

func TestAssetBalanceV4(t *testing.T) {
	ss := types.NewMockSmartState(t)
	ss.EXPECT().NewestAssetBalance(mock.Anything, mock.Anything).RunAndReturn(
		func(_ proto.Recipient, _ crypto.Digest) (uint64, error) {
			return 42, nil
		}).Maybe()
	ss.EXPECT().NewestWavesBalance(mock.Anything).RunAndReturn(func(_ proto.Recipient) (uint64, error) {
		return 21, nil
	}).Maybe()
	te := NewMockEnvironment(t)
	te.EXPECT().state().Return(ss).Maybe()
	testCases := []struct {
		expectedBalance rideType
		assetID         rideType
		expectErr       bool
	}{
		{expectedBalance: rideInt(42), assetID: make(rideByteVector, crypto.DigestSize), expectErr: false},
		{expectedBalance: rideInt(0), assetID: make(rideByteVector, 7), expectErr: false},
		{expectedBalance: rideInt(0), assetID: make(rideByteVector, 33), expectErr: false},
		{expectedBalance: rideInt(0), assetID: rideByteVector(nil), expectErr: false},
		{expectedBalance: rideInt(0), assetID: rideByteVector([]byte{}), expectErr: false},
		{expectedBalance: nil, assetID: rideInt(0), expectErr: true},
	}
	for _, tc := range testCases {
		balance, err := assetBalanceV4(te, rideAddress{}, tc.assetID)
		if tc.expectErr {
			require.Error(t, err)
		} else {
			require.NoError(t, err)
		}
		require.Equal(t, tc.expectedBalance, balance)
	}
}

func TestIntFromState(t *testing.T) {
	notFoundErr := errors.New("not found")
	correctAddress := proto.MustAddressFromString("3Myqjf1D44wR8Vko4Tr5CwSzRNo2Vg9S7u7")
	correctAlias := proto.NewAlias('T', "good")
	incorrectAddress := proto.MustAddressFromString("3N3isZTp6tchjYox99bpxFkqxxySKY6FQsi")
	incorrectAlias := proto.NewAlias('T', "bad")
	correctAddressRecipient := proto.NewRecipientFromAddress(correctAddress)
	correctAliasRecipient := proto.NewRecipientFromAlias(*correctAlias)
	incorrectAddressRecipient := proto.NewRecipientFromAddress(incorrectAddress)
	incorrectAliasRecipient := proto.NewRecipientFromAlias(*incorrectAlias)
	ss := types.NewMockSmartState(t)
	ss.EXPECT().RetrieveNewestIntegerEntry(mock.Anything, mock.Anything).RunAndReturn(
		func(account proto.Recipient, key string) (*proto.IntegerDataEntry, error) {
			if (account.Eq(correctAddressRecipient) || account.Eq(correctAliasRecipient)) && key == "key" {
				return &proto.IntegerDataEntry{Key: "key", Value: 100500}, nil
			}
			return nil, notFoundErr
		}).Maybe()
	ss.EXPECT().IsNotFound(mock.Anything).RunAndReturn(func(err error) bool {
		return errors.Is(err, notFoundErr)
	}).Maybe()
	env := NewMockEnvironment(t)
	env.EXPECT().state().Return(ss).Maybe()
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{recipientToObject(correctAddressRecipient), rideString("key")}, false, rideInt(100500)},
		{[]rideType{recipientToObject(correctAliasRecipient), rideString("key")}, false, rideInt(100500)},
		{[]rideType{recipientToObject(correctAddressRecipient), rideString("xxx")}, false, rideUnit{}},
		{[]rideType{recipientToObject(correctAliasRecipient), rideString("xxx")}, false, rideUnit{}},
		{[]rideType{recipientToObject(incorrectAddressRecipient), rideString("key")}, false, rideUnit{}},
		{[]rideType{recipientToObject(incorrectAliasRecipient), rideString("key")}, false, rideUnit{}},
		{[]rideType{}, false, rideUnit{}},
		{[]rideType{rideUnit{}}, false, rideUnit{}},
		{[]rideType{recipientToObject(correctAddressRecipient)}, false, rideUnit{}},
		{[]rideType{recipientToObject(correctAliasRecipient)}, false, rideUnit{}},
		{[]rideType{rideString("xxx"), rideInt(12345)}, false, rideUnit{}},
		{[]rideType{recipientToObject(correctAddressRecipient), rideInt(12345)}, false, rideUnit{}},
		{[]rideType{recipientToObject(correctAliasRecipient), rideInt(12345)}, false, rideUnit{}},
	} {
		r, err := intFromState(env, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestBytesFromState(t *testing.T) {
	notFoundErr := errors.New("not found")
	correctAddress := proto.MustAddressFromString("3Myqjf1D44wR8Vko4Tr5CwSzRNo2Vg9S7u7")
	correctAlias := proto.NewAlias('T', "good")
	incorrectAddress := proto.MustAddressFromString("3N3isZTp6tchjYox99bpxFkqxxySKY6FQsi")
	incorrectAlias := proto.NewAlias('T', "bad")
	correctAddressRecipient := proto.NewRecipientFromAddress(correctAddress)
	correctAliasRecipient := proto.NewRecipientFromAlias(*correctAlias)
	incorrectAddressRecipient := proto.NewRecipientFromAddress(incorrectAddress)
	incorrectAliasRecipient := proto.NewRecipientFromAlias(*incorrectAlias)
	ss := types.NewMockSmartState(t)
	ss.EXPECT().RetrieveNewestBinaryEntry(mock.Anything, mock.Anything).RunAndReturn(
		func(account proto.Recipient, key string) (*proto.BinaryDataEntry, error) {
			if (account.Eq(correctAddressRecipient) || account.Eq(correctAliasRecipient)) && key == "key" {
				return &proto.BinaryDataEntry{Key: "key", Value: []byte("value")}, nil
			}
			return nil, notFoundErr
		}).Maybe()
	ss.EXPECT().IsNotFound(mock.Anything).RunAndReturn(func(err error) bool {
		return errors.Is(err, notFoundErr)
	}).Maybe()
	env := NewMockEnvironment(t)
	env.EXPECT().state().Return(ss).Maybe()
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{recipientToObject(correctAddressRecipient), rideString("key")}, false, rideByteVector("value")},
		{[]rideType{recipientToObject(correctAliasRecipient), rideString("key")}, false, rideByteVector("value")},
		{[]rideType{recipientToObject(correctAddressRecipient), rideString("xxx")}, false, rideUnit{}},
		{[]rideType{recipientToObject(correctAliasRecipient), rideString("xxx")}, false, rideUnit{}},
		{[]rideType{recipientToObject(incorrectAddressRecipient), rideString("key")}, false, rideUnit{}},
		{[]rideType{recipientToObject(incorrectAliasRecipient), rideString("key")}, false, rideUnit{}},
		{[]rideType{}, false, rideUnit{}},
		{[]rideType{rideUnit{}}, false, rideUnit{}},
		{[]rideType{recipientToObject(correctAddressRecipient)}, false, rideUnit{}},
		{[]rideType{recipientToObject(correctAliasRecipient)}, false, rideUnit{}},
		{[]rideType{rideString("xxx"), rideInt(12345)}, false, rideUnit{}},
		{[]rideType{recipientToObject(correctAddressRecipient), rideInt(12345)}, false, rideUnit{}},
		{[]rideType{recipientToObject(correctAliasRecipient), rideInt(12345)}, false, rideUnit{}},
	} {
		r, err := bytesFromState(env, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestStringFromState(t *testing.T) {
	notFoundErr := errors.New("not found")
	correctAddress := proto.MustAddressFromString("3Myqjf1D44wR8Vko4Tr5CwSzRNo2Vg9S7u7")
	correctAlias := proto.NewAlias('T', "good")
	incorrectAddress := proto.MustAddressFromString("3N3isZTp6tchjYox99bpxFkqxxySKY6FQsi")
	incorrectAlias := proto.NewAlias('T', "bad")
	correctAddressRecipient := proto.NewRecipientFromAddress(correctAddress)
	correctAliasRecipient := proto.NewRecipientFromAlias(*correctAlias)
	incorrectAddressRecipient := proto.NewRecipientFromAddress(incorrectAddress)
	incorrectAliasRecipient := proto.NewRecipientFromAlias(*incorrectAlias)
	ss := types.NewMockSmartState(t)
	ss.EXPECT().RetrieveNewestStringEntry(mock.Anything, mock.Anything).RunAndReturn(
		func(account proto.Recipient, key string) (*proto.StringDataEntry, error) {
			if (account.Eq(correctAddressRecipient) || account.Eq(correctAliasRecipient)) && key == "key" {
				return &proto.StringDataEntry{Key: "key", Value: "value"}, nil
			}
			return nil, notFoundErr
		}).Maybe()
	ss.EXPECT().IsNotFound(mock.Anything).RunAndReturn(func(err error) bool {
		return errors.Is(err, notFoundErr)
	}).Maybe()
	env := NewMockEnvironment(t)
	env.EXPECT().state().Return(ss).Maybe()
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{recipientToObject(correctAddressRecipient), rideString("key")}, false, rideString("value")},
		{[]rideType{recipientToObject(correctAliasRecipient), rideString("key")}, false, rideString("value")},
		{[]rideType{recipientToObject(correctAddressRecipient), rideString("xxx")}, false, rideUnit{}},
		{[]rideType{recipientToObject(correctAliasRecipient), rideString("xxx")}, false, rideUnit{}},
		{[]rideType{recipientToObject(incorrectAddressRecipient), rideString("key")}, false, rideUnit{}},
		{[]rideType{recipientToObject(incorrectAliasRecipient), rideString("key")}, false, rideUnit{}},
		{[]rideType{}, false, rideUnit{}},
		{[]rideType{rideUnit{}}, false, rideUnit{}},
		{[]rideType{recipientToObject(correctAddressRecipient)}, false, rideUnit{}},
		{[]rideType{recipientToObject(correctAliasRecipient)}, false, rideUnit{}},
		{[]rideType{rideString("xxx"), rideInt(12345)}, false, rideUnit{}},
		{[]rideType{recipientToObject(correctAddressRecipient), rideInt(12345)}, false, rideUnit{}},
		{[]rideType{recipientToObject(correctAliasRecipient), rideInt(12345)}, false, rideUnit{}},
	} {
		r, err := stringFromState(env, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestBooleanFromState(t *testing.T) {
	notFoundErr := errors.New("not found")
	correctAddress := proto.MustAddressFromString("3Myqjf1D44wR8Vko4Tr5CwSzRNo2Vg9S7u7")
	correctAlias := proto.NewAlias('T', "good")
	incorrectAddress := proto.MustAddressFromString("3N3isZTp6tchjYox99bpxFkqxxySKY6FQsi")
	incorrectAlias := proto.NewAlias('T', "bad")
	correctAddressRecipient := proto.NewRecipientFromAddress(correctAddress)
	correctAliasRecipient := proto.NewRecipientFromAlias(*correctAlias)
	incorrectAddressRecipient := proto.NewRecipientFromAddress(incorrectAddress)
	incorrectAliasRecipient := proto.NewRecipientFromAlias(*incorrectAlias)
	ss := types.NewMockSmartState(t)
	ss.EXPECT().RetrieveNewestBooleanEntry(mock.Anything, mock.Anything).RunAndReturn(
		func(account proto.Recipient, key string) (*proto.BooleanDataEntry, error) {
			if (account.Eq(correctAddressRecipient) || account.Eq(correctAliasRecipient)) && key == "key" {
				return &proto.BooleanDataEntry{Key: "key", Value: true}, nil
			}
			return nil, notFoundErr
		}).Maybe()
	ss.EXPECT().IsNotFound(mock.Anything).RunAndReturn(func(err error) bool {
		return errors.Is(err, notFoundErr)
	}).Maybe()
	env := NewMockEnvironment(t)
	env.EXPECT().state().Return(ss).Maybe()
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{recipientToObject(correctAddressRecipient), rideString("key")}, false, rideBoolean(true)},
		{[]rideType{recipientToObject(correctAliasRecipient), rideString("key")}, false, rideBoolean(true)},
		{[]rideType{recipientToObject(correctAddressRecipient), rideString("xxx")}, false, rideUnit{}},
		{[]rideType{recipientToObject(correctAliasRecipient), rideString("xxx")}, false, rideUnit{}},
		{[]rideType{recipientToObject(incorrectAddressRecipient), rideString("key")}, false, rideUnit{}},
		{[]rideType{recipientToObject(incorrectAliasRecipient), rideString("key")}, false, rideUnit{}},
		{[]rideType{}, false, rideUnit{}},
		{[]rideType{rideUnit{}}, false, rideUnit{}},
		{[]rideType{recipientToObject(correctAddressRecipient)}, false, rideUnit{}},
		{[]rideType{recipientToObject(correctAliasRecipient)}, false, rideUnit{}},
		{[]rideType{rideString("xxx"), rideInt(12345)}, false, rideUnit{}},
		{[]rideType{recipientToObject(correctAddressRecipient), rideInt(12345)}, false, rideUnit{}},
		{[]rideType{recipientToObject(correctAliasRecipient), rideInt(12345)}, false, rideUnit{}},
	} {
		r, err := booleanFromState(env, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestIntFromSelfState(t *testing.T) {
	notFoundErr := errors.New("not found")
	correctAddress := proto.MustAddressFromString("3Myqjf1D44wR8Vko4Tr5CwSzRNo2Vg9S7u7")
	ss := types.NewMockSmartState(t)
	ss.EXPECT().RetrieveNewestIntegerEntry(mock.Anything, mock.Anything).RunAndReturn(
		func(account proto.Recipient, key string) (*proto.IntegerDataEntry, error) {
			if *account.Address() == correctAddress && key == "key" {
				return &proto.IntegerDataEntry{Key: "key", Value: 100500}, nil
			}
			return nil, notFoundErr
		}).Maybe()
	ss.EXPECT().IsNotFound(mock.Anything).RunAndReturn(func(err error) bool {
		return errors.Is(err, notFoundErr)
	}).Maybe()
	env := NewMockEnvironment(t)
	env.EXPECT().state().Return(ss).Maybe()
	env.EXPECT().this().Return(rideAddress(correctAddress)).Maybe()
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideString("key")}, false, rideInt(100500)},
		{[]rideType{rideString("xxx")}, false, rideUnit{}},
		{[]rideType{}, false, rideUnit{}},
		{[]rideType{rideUnit{}}, false, rideUnit{}},
		{[]rideType{rideString("xxx"), rideInt(12345)}, false, rideUnit{}},
	} {
		r, err := intFromSelfState(env, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestBytesFromSelfState(t *testing.T) {
	notFoundErr := errors.New("not found")
	correctAddress := proto.MustAddressFromString("3Myqjf1D44wR8Vko4Tr5CwSzRNo2Vg9S7u7")
	ss := types.NewMockSmartState(t)
	ss.EXPECT().RetrieveNewestBinaryEntry(mock.Anything, mock.Anything).RunAndReturn(
		func(account proto.Recipient, key string) (*proto.BinaryDataEntry, error) {
			if *account.Address() == correctAddress && key == "key" {
				return &proto.BinaryDataEntry{Key: "key", Value: []byte("value")}, nil
			}
			return nil, notFoundErr
		}).Maybe()
	ss.EXPECT().IsNotFound(mock.Anything).RunAndReturn(func(err error) bool {
		return errors.Is(err, notFoundErr)
	}).Maybe()
	env := NewMockEnvironment(t)
	env.EXPECT().state().Return(ss).Maybe()
	env.EXPECT().this().Return(rideAddress(correctAddress)).Maybe()
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideString("key")}, false, rideByteVector("value")},
		{[]rideType{rideString("xxx")}, false, rideUnit{}},
		{[]rideType{}, false, rideUnit{}},
		{[]rideType{rideUnit{}}, false, rideUnit{}},
		{[]rideType{rideString("xxx"), rideInt(12345)}, false, rideUnit{}},
	} {
		r, err := bytesFromSelfState(env, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestStringFromSelfState(t *testing.T) {
	notFoundErr := errors.New("not found")
	correctAddress := proto.MustAddressFromString("3Myqjf1D44wR8Vko4Tr5CwSzRNo2Vg9S7u7")
	ss := types.NewMockSmartState(t)
	ss.EXPECT().RetrieveNewestStringEntry(mock.Anything, mock.Anything).RunAndReturn(
		func(account proto.Recipient, key string) (*proto.StringDataEntry, error) {
			if *account.Address() == correctAddress && key == "key" {
				return &proto.StringDataEntry{Key: "key", Value: "value"}, nil
			}
			return nil, notFoundErr
		}).Maybe()
	ss.EXPECT().IsNotFound(mock.Anything).RunAndReturn(func(err error) bool {
		return errors.Is(err, notFoundErr)
	}).Maybe()
	env := NewMockEnvironment(t)
	env.EXPECT().state().Return(ss).Maybe()
	env.EXPECT().this().Return(rideAddress(correctAddress)).Maybe()
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideString("key")}, false, rideString("value")},
		{[]rideType{rideString("xxx")}, false, rideUnit{}},
		{[]rideType{}, false, rideUnit{}},
		{[]rideType{rideUnit{}}, false, rideUnit{}},
		{[]rideType{rideString("xxx"), rideInt(12345)}, false, rideUnit{}},
	} {
		r, err := stringFromSelfState(env, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestBooleanFromSelfState(t *testing.T) {
	notFoundErr := errors.New("not found")
	correctAddress := proto.MustAddressFromString("3Myqjf1D44wR8Vko4Tr5CwSzRNo2Vg9S7u7")
	ss := types.NewMockSmartState(t)
	ss.EXPECT().RetrieveNewestBooleanEntry(mock.Anything, mock.Anything).RunAndReturn(
		func(account proto.Recipient, key string) (*proto.BooleanDataEntry, error) {
			if *account.Address() == correctAddress && key == "key" {
				return &proto.BooleanDataEntry{Key: "key", Value: true}, nil
			}
			return nil, notFoundErr
		}).Maybe()
	ss.EXPECT().IsNotFound(mock.Anything).RunAndReturn(func(err error) bool {
		return errors.Is(err, notFoundErr)
	}).Maybe()
	env := NewMockEnvironment(t)
	env.EXPECT().state().Return(ss).Maybe()
	env.EXPECT().this().Return(rideAddress(correctAddress)).Maybe()
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideString("key")}, false, rideBoolean(true)},
		{[]rideType{rideString("xxx")}, false, rideUnit{}},
		{[]rideType{}, false, rideUnit{}},
		{[]rideType{rideUnit{}}, false, rideUnit{}},
		{[]rideType{rideString("xxx"), rideInt(12345)}, false, rideUnit{}},
	} {
		r, err := booleanFromSelfState(env, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestAddressFromRecipient(t *testing.T) {
	addr, err := proto.NewAddressFromString("3N9WtaPoD1tMrDZRG26wA142Byd35tLhnLU")
	require.NoError(t, err)
	ss := types.NewMockSmartState(t)
	ss.EXPECT().NewestAddrByAlias(mock.Anything).RunAndReturn(func(alias proto.Alias) (proto.WavesAddress, error) {
		if alias.Alias == "correct" {
			return addr, nil
		}
		return proto.WavesAddress{}, errors.New("unexpected test address")
	}).Maybe()
	alias := proto.NewAlias('T', "correct")
	e := NewMockEnvironment(t)
	e.EXPECT().scheme().Return(byte('T')).Maybe()
	e.EXPECT().state().Return(ss).Maybe()
	e.EXPECT().validateInternalPayments().Return(false).Maybe()
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideAddress(addr)}, false, rideAddress(addr)},
		{[]rideType{rideAlias(*alias)}, false, rideAddress(addr)},
		{[]rideType{recipientToObject(proto.NewRecipientFromAddress(addr))}, false, rideAddress(addr)},
		{[]rideType{recipientToObject(proto.NewRecipientFromAlias(*alias))}, false, rideAddress(addr)},
		{[]rideType{}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{rideString("xxx"), rideInt(12345)}, true, nil},
	} {
		r, err := addressFromRecipient(e, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestSigVerify(t *testing.T) {
	msg, err := hex.DecodeString("135212a9cf00d0a05220be7323bfa4a5ba7fc5465514007702121a9c92e46bd473062f00841af83cb7bc4b2cd58dc4d5b151244cc8293e795796835ed36822c6e09893ec991b38ada4b21a06e691afa887db4e9d7b1d2afc65ba8d2f5e6926ff53d2d44d55fa095f3fad62545c714f0f3f59e4bfe91af8")
	require.NoError(t, err)
	sig, err := hex.DecodeString("d971ec27c5bfc384804c8d8d6a2de9edc3d957b25e488e954a71ef4c4a87f5fb09cfdf6bd26cffc49d03048e8edb0c918061be158d737c2e11cc7210263efb85")
	require.NoError(t, err)
	bad, err := hex.DecodeString("44164f23a95ed2662c5b1487e8fd688be9032efa23dd2ef29b018d33f65d0043df75f3ac1d44b4bda50e8b07e0b49e2898bec80adbf7604e72ef6565bd2f8189")
	require.NoError(t, err)
	pk, err := hex.DecodeString("ba9e7203ca62efbaa49098ec408bdf8a3dfed5a7fa7c200ece40aade905e535f")
	require.NoError(t, err)
	large := bytes.Repeat([]byte{0xCA, 0xFE, 0xBA, 0xBE, 0xDE, 0xAD, 0xBE, 0xEF}, 19201)
	for _, test := range []struct {
		args  []rideType
		check func(int) bool
		fail  bool
		r     rideType
	}{
		{[]rideType{rideByteVector(msg), rideByteVector(sig), rideByteVector(pk)}, bytesSizeCheckV1V2,
			false, rideBoolean(true)},
		{[]rideType{rideByteVector(msg), rideByteVector(bad), rideByteVector(pk)}, bytesSizeCheckV1V2,
			false, rideBoolean(false)},
		{[]rideType{rideByteVector(msg), rideByteVector(sig), rideByteVector(pk[:10])}, bytesSizeCheckV1V2,
			false, rideBoolean(false)},
		{[]rideType{rideString("MESSAGE"), rideByteVector(sig), rideByteVector(pk)}, bytesSizeCheckV1V2,
			true, nil},
		{[]rideType{rideByteVector(large), rideByteVector(sig), rideByteVector(pk)}, bytesSizeCheckV1V2,
			false, rideBoolean(false)},
		{[]rideType{rideByteVector(large), rideByteVector(sig), rideByteVector(pk)}, bytesSizeCheckV3V6,
			true, nil},
		{[]rideType{rideByteVector(msg), rideString("SIGNATURE"), rideByteVector(pk)}, bytesSizeCheckV1V2,
			true, nil},
		{[]rideType{rideByteVector(msg), rideByteVector(sig), rideString("PUBLIC KEY")}, bytesSizeCheckV1V2,
			true, nil},
		{[]rideType{rideUnit{}}, bytesSizeCheckV1V2, true, nil},
		{[]rideType{}, bytesSizeCheckV1V2, true, nil},
		{[]rideType{rideInt(12345)}, bytesSizeCheckV1V2, true, nil},
		{[]rideType{rideString("dsfjsadfl"), rideInt(12345)}, bytesSizeCheckV1V2, true, nil},
	} {
		te := NewMockEnvironment(t)
		te.EXPECT().checkMessageLength(mock.Anything).RunAndReturn(test.check).Maybe()
		te.EXPECT().libVersion().Return(ast.LibV3, nil).Maybe()
		r, err := sigVerify(te, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

// TestSigVerifyAcceptsWeakPublicKeys checks that the function doesn't reject weak public keys, as in the Scala node.
// If it did, the results of scripts would differ.
func TestSigVerifyAcceptsWeakPublicKeys(t *testing.T) {
	msg := []byte("message that nobody signed")
	pk := crypto.PublicKey{} // The key of zeros is a weak one.
	require.True(t, crypto.IsWeakPublicKey(pk))
	sig := cryptotest.ForgeWeakKeySignature(t, pk, msg)
	for _, test := range []struct {
		name string
		f    func(environment, ...rideType) (rideType, error)
	}{
		{"sigVerify", sigVerify},
		{"sigVerify_8", sigVerify_8},
		{"sigVerify_16", sigVerify_16},
		{"sigVerify_32", sigVerify_32},
		{"sigVerify_64", sigVerify_64},
		{"sigVerify_128", sigVerify_128},
	} {
		t.Run(test.name, func(t *testing.T) {
			te := NewMockEnvironment(t)
			te.EXPECT().checkMessageLength(mock.Anything).Return(true).Maybe()
			te.EXPECT().libVersion().Return(ast.LibV6, nil).Maybe()
			r, err := test.f(te, rideByteVector(msg), rideByteVector(sig.Bytes()), rideByteVector(pk.Bytes()))
			require.NoError(t, err)
			assert.Equal(t, rideBoolean(true), r)
		})
	}
}

func TestKeccak256(t *testing.T) {
	data, err := hex.DecodeString("64617461")
	require.NoError(t, err)
	digest1, err := hex.DecodeString("8f54f1c2d0eb5771cd5bf67a6689fcd6eed9444d91a39e5ef32a9b4ae5ca14ff")
	require.NoError(t, err)
	digest2, err := hex.DecodeString("64e604787cbf194841e7b68d7cd28786f6c9a0a3ab9f8b0a0e87cb4387ab0107")
	require.NoError(t, err)
	digest3, err := hex.DecodeString("fe0a57a797d6cb60a92548f2b43bd5e425212f55e0b7adb772ddabd85d21943e")
	require.NoError(t, err)
	large := bytes.Repeat([]byte{0xCA, 0xFE, 0xBA, 0xBE, 0xDE, 0xAD, 0xBE, 0xEF}, 19201)
	for _, test := range []struct {
		args  []rideType
		check func(int) bool
		fail  bool
		r     rideType
	}{
		{[]rideType{rideByteVector(data)}, bytesSizeCheckV1V2, false, rideByteVector(digest1)},
		{[]rideType{rideString("123")}, bytesSizeCheckV1V2, false, rideByteVector(digest2)},
		{[]rideType{rideByteVector(large)}, bytesSizeCheckV1V2, false, rideByteVector(digest3)},
		{[]rideType{rideByteVector(large)}, bytesSizeCheckV3V6, true, nil},
		{[]rideType{rideUnit{}}, bytesSizeCheckV1V2, true, nil},
		{[]rideType{}, bytesSizeCheckV1V2, true, nil},
		{[]rideType{rideInt(12345)}, bytesSizeCheckV1V2, true, nil},
		{[]rideType{rideString("dsfjsadfl"), rideInt(12345)}, bytesSizeCheckV1V2, true, nil},
	} {
		me := NewMockEnvironment(t)
		me.EXPECT().checkMessageLength(mock.Anything).RunAndReturn(test.check).Maybe()
		r, kErr := keccak256(me, test.args...)
		if test.fail {
			assert.Error(t, kErr)
		} else {
			require.NoError(t, kErr)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestBlake2b256(t *testing.T) {
	data, err := hex.DecodeString("64617461")
	require.NoError(t, err)
	digest1, err := hex.DecodeString("a035872d6af8639ede962dfe7536b0c150b590f3234a922fb7064cd11971b58e")
	require.NoError(t, err)
	digest2, err := hex.DecodeString("f5d67bae73b0e10d0dfd3043b3f4f100ada014c5c37bd5ce97813b13f5ab2bcf")
	require.NoError(t, err)
	digest3, err := hex.DecodeString("336bccfd826a5bf6a5c2c07a289e39b05cb68447c379fb1acdaf9afd3b3d8c67")
	require.NoError(t, err)
	large := bytes.Repeat([]byte{0xCA, 0xFE, 0xBA, 0xBE, 0xDE, 0xAD, 0xBE, 0xEF}, 19201)
	for _, test := range []struct {
		args  []rideType
		check func(int) bool
		fail  bool
		r     rideType
	}{
		{[]rideType{rideByteVector(data)}, bytesSizeCheckV1V2, false, rideByteVector(digest1)},
		{[]rideType{rideString("123")}, bytesSizeCheckV1V2, false, rideByteVector(digest2)},
		{[]rideType{rideByteVector(large)}, bytesSizeCheckV1V2, false, rideByteVector(digest3)},
		{[]rideType{rideByteVector(large)}, bytesSizeCheckV3V6, true, nil},
		{[]rideType{rideUnit{}}, bytesSizeCheckV1V2, true, nil},
		{[]rideType{}, bytesSizeCheckV1V2, true, nil},
		{[]rideType{rideInt(12345)}, bytesSizeCheckV1V2, true, nil},
		{[]rideType{rideString("dsfjsadfl"), rideInt(12345)}, bytesSizeCheckV1V2, true, nil},
	} {
		me := NewMockEnvironment(t)
		me.EXPECT().checkMessageLength(mock.Anything).RunAndReturn(test.check).Maybe()
		r, bErr := blake2b256(me, test.args...)
		if test.fail {
			assert.Error(t, bErr)
		} else {
			require.NoError(t, bErr)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestSha256(t *testing.T) {
	data1, err := hex.DecodeString("64617461")
	require.NoError(t, err)
	digest1, err := hex.DecodeString("3a6eb0790f39ac87c94f3856b2dd2c5d110e6811602261a9a923d3bb23adc8b7")
	require.NoError(t, err)
	digest2, err := hex.DecodeString("A665A45920422F9D417E4867EFDC4FB8A04A1F3FFF1FA07E998E86F7F7A27AE3")
	require.NoError(t, err)
	digest3, err := hex.DecodeString("956731b38f852244d2d20f8ae618f1f916a6d0694062f90f7a2d9eec9c2ece4e")
	require.NoError(t, err)
	large := bytes.Repeat([]byte{0xCA, 0xFE, 0xBA, 0xBE, 0xDE, 0xAD, 0xBE, 0xEF}, 19201)
	for _, test := range []struct {
		args  []rideType
		check func(int) bool
		fail  bool
		r     rideType
	}{
		{[]rideType{rideByteVector(data1)}, bytesSizeCheckV1V2, false, rideByteVector(digest1)},
		{[]rideType{rideString("123")}, bytesSizeCheckV1V2, false, rideByteVector(digest2)},
		{[]rideType{rideByteVector(large)}, bytesSizeCheckV1V2, false, rideByteVector(digest3)},
		{[]rideType{rideByteVector(large)}, bytesSizeCheckV3V6, true, nil},
		{[]rideType{rideUnit{}}, bytesSizeCheckV1V2, true, nil},
		{[]rideType{}, bytesSizeCheckV1V2, true, nil},
		{[]rideType{rideInt(12345)}, bytesSizeCheckV1V2, true, nil},
		{[]rideType{rideString("dsfjsadfl"), rideInt(12345)}, bytesSizeCheckV1V2, true, nil},
	} {
		me := NewMockEnvironment(t)
		me.EXPECT().checkMessageLength(mock.Anything).RunAndReturn(test.check).Maybe()
		r, sErr := sha256(me, test.args...)
		if test.fail {
			assert.Error(t, sErr)
		} else {
			require.NoError(t, sErr)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestAddressFromPublicKey(t *testing.T) {
	t.SkipNow()
}

func TestWavesBalanceV3(t *testing.T) {
	t.SkipNow()
}

func TestWavesBalanceV4(t *testing.T) {
	t.SkipNow()
}

func TestAssetInfoV3(t *testing.T) {
	t.SkipNow()
}

func TestAssetInfoV4(t *testing.T) {
	t.SkipNow()
}

func TestBlockInfoByHeight(t *testing.T) {
	gen := newTestAccount(t, "GENERATOR")
	rewards := proto.Rewards{proto.NewReward(gen.address(), 12345)}
	bi := protobufBlockBuilder().withHeight(2).withGenerator(gen).withRewards(rewards)
	env := newTestEnv(t).withLibVersion(ast.LibV6).withBlock(bi.toBlockInfo())
	obj, err := blockInfoToObject(bi.toBlockInfo(), ast.LibV6)
	require.NoError(t, err)
	for _, test := range []struct {
		te   *testEnv
		args []rideType
		fail bool
		r    rideType
	}{
		{env, []rideType{rideInt(0)}, false, rideUnit{}},
		{env, []rideType{rideInt(-1)}, false, rideUnit{}},
		{env, []rideType{rideInt(2)}, false, obj},
		{env, []rideType{rideInt(3)}, true, nil},
	} {
		r, err := blockInfoByHeight(test.te.toEnv(), test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestTransferByID(t *testing.T) {
	dApp1 := newTestAccount(t, "DAPP1")   // 3MzDtgL5yw73C2xVLnLJCrT5gCL4357a4sz
	sender := newTestAccount(t, "SENDER") // 3N8CkZAyS4XcDoJTJoKNuNk2xmNKmQj7myW
	txID, err := crypto.NewDigestFromBase58("GemGCop1arCvTY447FLH8tDQF7knvzNCocNTHqKQBus9")
	require.NoError(t, err)
	assetID := txID
	stubEthPK := new(proto.EthereumPublicKey)
	ethTo := new(proto.EthereumAddress(assetID[:proto.EthereumAddressSize]))

	erc20HexData := "0xa9059cbb0000000000000000000000009a1989946ae4249aac19ac7a038d24aab03c3d8c00000000000000000000000000000000000000000000000000001cc92ad60000" //nolint:lll
	erc20Data, err := hex.DecodeString(strings.TrimPrefix(erc20HexData, "0x"))
	require.NoError(t, err)
	callData, err := ethabi.NewErc20MethodsMap().ParseCallDataRide(erc20Data, true)
	require.NoError(t, err)

	rideFunctionMeta := meta.Function{
		Name:      "call",
		Arguments: []meta.Type{meta.String},
	}
	callHexData := "0x3e08c22800000000000000000000000000000000000000000000000000000000000000400000000000000000000000000000000000000000000000000000000000000080000000000000000000000000000000000000000000000000000000000000000573616664730000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000" //nolint:lll
	invokeData, err := hex.DecodeString(strings.TrimPrefix(callHexData, "0x"))
	require.NoError(t, err)
	mm, err := ethabi.NewMethodsMapFromRideDAppMeta(meta.DApp{Functions: []meta.Function{rideFunctionMeta}})
	require.NoError(t, err)
	invokeCallData, err := mm.ParseCallDataRide(invokeData, true)
	require.NoError(t, err)

	testCases := []struct {
		tx   proto.Transaction
		unit bool
	}{
		{
			tx:   byte_helpers.TransferWithProofs.Transaction.Clone(),
			unit: false,
		},
		{
			tx:   byte_helpers.TransferWithSig.Transaction.Clone(),
			unit: false,
		},
		{
			tx: new(proto.NewEthereumTransaction(
				&proto.EthereumLegacyTx{To: ethTo, Value: big.NewInt(100500)},
				proto.NewEthereumTransferWavesTxKind(),
				&txID,
				stubEthPK,
				0,
			)),
			unit: false,
		},
		{
			tx: new(proto.NewEthereumTransaction(
				&proto.EthereumLegacyTx{
					To:   ethTo,
					Data: erc20Data,
				},
				proto.NewEthereumTransferAssetsErc20TxKind(
					*callData,
					proto.NewOptionalAsset(true, assetID),
					ethabi.ERC20TransferArguments{Recipient: sender.address().ID(), Amount: 100500},
				),
				&txID,
				stubEthPK,
				0,
			)),
			unit: false,
		},
		{
			tx: new(proto.NewEthereumTransaction(
				&proto.EthereumLegacyTx{
					To:   ethTo,
					Data: invokeData,
				},
				proto.NewEthereumInvokeScriptTxKind(*invokeCallData),
				&txID,
				stubEthPK,
				0,
			)),
			unit: true,
		},
		{
			tx:   byte_helpers.InvokeScriptWithProofs.Transaction.Clone(),
			unit: true,
		},
	}

	for i, testCase := range testCases {
		t.Run(fmt.Sprintf("%d", i+1), func(t *testing.T) {
			env := newTestEnv(t).withLibVersion(ast.LibV5).withComplexityLimit(26000).
				withBlockV5Activated().withProtobufTx().
				withDataEntriesSizeV2().withMessageLengthV3().
				withValidateInternalPayments().withThis(dApp1).
				withDApp(dApp1).withSender(sender).
				withInvocation("call").
				withWavesBalance(dApp1, 1_00000000).withWavesBalance(sender, 1_00000000).
				withTransaction(testCase.tx).
				withAsset(&proto.FullAssetInfo{
					ID: txID,
				}).
				withWrappedState()

			txIDBytes := txID.Bytes()
			res, tErr := transferByID(env.me, rideByteVector(txIDBytes))
			assert.NoError(t, tErr)
			assert.NotNil(t, res)
			if testCase.unit {
				assert.Equal(t, rideUnit{}, res)
			} else {
				assert.NotEqual(t, rideUnit{}, res)
			}
		})
	}
}

func TestAddressToString(t *testing.T) {
	addr, err := proto.NewAddressFromString("3P2HNUd5VUPLMQkJmctTPEeeHumiPN2GkTb")
	require.NoError(t, err)
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideAddress(addr)}, false, rideString("3P2HNUd5VUPLMQkJmctTPEeeHumiPN2GkTb")},
		{[]rideType{rideAddress(addr), rideString("xxx")}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{}, true, nil},
		{[]rideType{rideString("x")}, true, nil},
	} {
		r, err := addressToString(nil, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestRSAVerify(t *testing.T) {
	pk, err := base64.StdEncoding.DecodeString("MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAkDg8m0bCDX7fTbBlHZm+BZIHVOfC2I4klRbjSqwFi/eCdfhGjYRYvu/frpSO0LIm0beKOUvwat6DY4dEhNt2PW3UeQvT2udRQ9VBcpwaJlLreCr837sn4fa9UG9FQFaGofSww1O9eBBjwMXeZr1jOzR9RBIwoL1TQkIkZGaDXRltEaMxtNnzotPfF3vGIZZuZX4CjiitHaSC0zlmQrEL3BDqqoLwo3jq8U3Zz8XUMyQElwufGRbZqdFCeiIs/EoHiJm8q8CVExRoxB0H/vE2uDFK/OXLGTgfwnDlrCa/qGt9Zsb8raUSz9IIHx72XB+kOXTt/GOuW7x2dJvTJIqKTwIDAQAB")
	require.NoError(t, err)
	for i, test := range []struct {
		msg string
		alg rideType
		sig string
		ok  bool
	}{
		{"dj06WSU3LW53OGM9flBEODZTcSZFcXxVdiB3Y0lxUyUufmdVLnxwYXEkPXF6WH5EKCd1Kw==", newNoAlg(nil), "SjNvKuuJ8AnBjX8dIx3ums231M5AsVTIPrdonwvcH2lWqAOip8Bv3+hoYjt5jxPwtHxYylEJpJVXyL7q/uaxO8TATok1n/5gPd7ZzvuhuIpABe8Ot/MjcGmeI1Xdz6R6Mb+9QtSugXmy5zHqcqs4kpqQQfGSOwENktxPXqHZFKps9aR5rX945vjGbUV62EKeo76ItOdXMV+ZCN8M1denJTpEtl+Q29uEjaaCvsdwNPIR4JYqb56IjevhAt8kTXpfIypTvEKaeoMpbZaZDbIxtii2Qu+/6+HX4Mog4Bvid/FSj3qSIoPWs6UgqKnNLpMLoc3S2Foh7ZhedSDUvIH4eg==", true},
		{"dj06WSU3LW53OGM9flBEODZTcSZFcXxVdiB3Y0lxUyUufmdVLnxwYXEkPXF6WH5EKCd1Kw==", newMd5(nil), "Ab0sqqZApwpKOr/remFI5YxSpYEQfowygO31vDdlfCyFqPVg9zxgR6Vh0dMlZodD5cejEP91Jo1yPM4pB4BdyhAVe5EtbmT+ofDy5O2X3LGJbpGOMRyRL7Y2yr4kjDfJ3E7I+55OrThYgsv3taIliAgMV+3ZIqW9QGy4uxSLJaYbvSiLs5t26RHsm1f8pafT2QGZHDfn1KKRhCeYqtEcJIYbO92mXLUQQqFe4OCy4EayqhzEQblibAYJ14CHLfSrnabbRhvacy1RWkcchzYY3nJvyHznyNyBaYiGPgjVgeE2ZgPcIFwHEsCF7zLBzpS3gdbHk0OmhgI7LX9N5f2G0A==", true},
		{"dj06WSU3LW53OGM9flBEODZTcSZFcXxVdiB3Y0lxUyUufmdVLnxwYXEkPXF6WH5EKCd1Kw==", newSha1(nil), "IzCKTx0UY7t1+GZovIdDKRxe3NUvobJ7fRzcnC5rVrUdY6hZaL5Djg5M7tKG1C19BjmgzgQEZc4oSMXU1BbNJUsggXZ7XWNSi8QAZ3bvXoN2qzF2DsFoxqb6lb6nAU2Vh+oazE0tXSfVjEiN3i7q6LoZPfSdsY8Cc6WdvIQqTqYRB1H25AWVO7I3IniR/qG+5S66yD3fzIRwo/XsFLuHIkoT4Yhj2VXwnrogXvoIG1opNAGtO/ddWxSb3Ac7zJlmLdSPMZjr6SUYH+g+eKM8H3d8fU8hLuLd/0R3JKvClbGyRZI+IfszLoMlowyt3A4hjfP8EXXDXhVX0VyBNHryoA==", true},
		{"dj06WSU3LW53OGM9flBEODZTcSZFcXxVdiB3Y0lxUyUufmdVLnxwYXEkPXF6WH5EKCd1Kw==", newSha224(nil), "d6m/5WuSQbU2vOlFf74AS9zNRZEyuYBJ+CrLBSuqjIQdj74ewZtB32lfmBJxGQtABrPIl8cdlRE4sTugSc6Jcd8IpwNouNVeCRrwH90IlASOxt+3GlnNwSY2OTB7JOfn7zjLF2wbSMzBq0/qT+VmmpDFkcw7ibRAR8fYmBIQjHL9vH7WWILRJ+sF/JF2SUUkm1+dEEjq6Z6Xi0STDHcyTmBbq0ZFVOt8QRqxUVmIXq27laYjYpwtn+yQok7CT9ci3AyWYUbL4U+G+tMHEIlwBp13ItGOpkxprNKYnozdsuJvJM1XKSCN4fGKFJIlRgpRy06O6kZrIxAkQj2lDLLz+Q==", true},
		{"dj06WSU3LW53OGM9flBEODZTcSZFcXxVdiB3Y0lxUyUufmdVLnxwYXEkPXF6WH5EKCd1Kw==", newSha256(nil), "ajH3CIH9T/nfrtwK3OPlPqz4CG6cz/cZXxQ/EIYJSUYVsGFft7edg/VhWC/vvIINFeJXues5z5VoRkw79p9akFnd8yjLv1O2X4tkp4v4l0raQZmVwJ/+Be8GfFkNi0vMcYCRBZqHaVMAeEdiXfOS3df20SZyN4IAOyOZhY4JB2phAPZDFjqK/wU1hDL1JXl1v7xAkUeMSk+Sbpmw9XqaI/ntZ4t+VDwWAqs+aVKs65X5OKXMDLSNZZLocR6uul55n74DrmHn7VojYy4LQGDKMCAu9N/nome2vvZRmETXOZUX9zHGXuuQGGNuG+r+BiMDRTHVRIogGbjfMzWQMBwLgw==", true},
		{"dj06WSU3LW53OGM9flBEODZTcSZFcXxVdiB3Y0lxUyUufmdVLnxwYXEkPXF6WH5EKCd1Kw==", newSha384(nil), "UvoU7qoOFUmKB1P+mX2ddbPILfY0+9eLk3wtahkCPrWsnI4Bwf9yihi88erJNKyWbdhlYP7dVCcYBHOxCyDVuyoLSERimLrwoRD7aFKcwQdtQqIFInbxCenPOMS1QofjVAE0x1Vy+r6n9uh8hzKsDAP59zX2QE53BVZm0hXtRYykKxrm1hWxZdsQ90nncZ4gxb9Gp9M2TRiw1NFaRWungbbV5py64akqC9bJlLKBm5OXWkIrmoEubNJpJORo5IYS5c0Mi4f6nVn9l3UTCKP0lbjTc9LJPt8/UTASiQseaN8KfJTvRwHJkOOVIT0FFk96nBfo+lH1nCO8UW7m8n9Xvg==", true},
		{"dj06WSU3LW53OGM9flBEODZTcSZFcXxVdiB3Y0lxUyUufmdVLnxwYXEkPXF6WH5EKCd1Kw==", newSha512(nil), "cSV8v78EUUxnV9Z69jmsffjGfmtY5xVQt2W5i2MHZSIM9MQWhPdPTRGT4FmgfeyJZLn2AFNfBA61eR40PeSOyuSLGgrUuUERZEoYxdyl/9KQ7D9NT5K8JRBTtHowm5/zD7qhCPR+bJ4NiD9pRxTZb7MvmBRdJ0jeKRZYTBXTS6FULjxaEGB09Xr/gPQ7i0yGWjqYj52LzkLOErnTTPzTvhQssOmFU1mrQxFOqPFo++YYd48OLIMP0p4q3Swbxx+Em1PpisDRKW5i58UhIEPdveGyGgd3BDgTBAQ8rSkUIPQFgVtgDpgLJaTFvuT1E6v5xNzhS52mi7PhhMgeX1KIVg==", true},
		{"dj06WSU3LW53OGM9flBEODZTcSZFcXxVdiB3Y0lxUyUufmdVLnxwYXEkPXF6WH5EKCd1Kw==", newSha3224(nil), "L3jASa1P4HJ1XpnpZ3+ZfGxUEA20ApIXiiBWBUU9AoBkJIDx9WP1IjEQOR+4nkguqSvw7SXggH4YYzePwyOxiE1kZLM7U20tXZp/oJ/TqZVrcaMtiHpxWZBYZvTHCnTRjktflXy6Mxr6HVDuaVJaXVLrX6tPcqdw8/e/Cs7vcPdZdVCBGY4/LlQ46HUZQrEOApdCwcER8l3Bz2v7toTLjAnIGEbINuJ7+ye4zksw42WZG8eK2EvjOO8EylPbtWNmoqsED9O81y/HvDAY8419U9XUd/HOd7weKGNOYGZ+S3Rh0bPr7GvKQS5GvGWSxFPq3zmKyzBF7rXqBvv5vzBQ6Q==", true},
		{"dj06WSU3LW53OGM9flBEODZTcSZFcXxVdiB3Y0lxUyUufmdVLnxwYXEkPXF6WH5EKCd1Kw==", newSha3256(nil), "GsYnxcmQOOAZthDfPjKvU1z+F7SUKGRfpNiWNpjoj6Vf6vdbP8fk9votEvVyXWd13lHZgv2lgaPG5Bd/I8Yt+/H8GPhcr/M7H0/eiZ/1yWag7O0SDdQnOAYINVGaogjuI9GdmSt33BkrPaXWjt+Li1UggT4Zgj8M2uEFvkwkpM1XDHXZChM8wHi8RNHOOfbqcPomm9qai2B1kSlw6eVjaZEEJ3SKuMdvzcsEP1P/P3pOz3/7j4uSXR9T87U0nlY8n1QXBkfMc5LggnoX5XlEvTF7jT8vsSNBYXgpBcQ3farQxdAt+qXhnFj4dttZjPMvFQHDCUxgW4zcubLmcB8/rg==", true},
		{"dj06WSU3LW53OGM9flBEODZTcSZFcXxVdiB3Y0lxUyUufmdVLnxwYXEkPXF6WH5EKCd1Kw==", newSha3384(nil), "X7rTLJTY/ohbnOLG8hF9QqAPDzi5KCNxn1J3vQrslvTSCaNsQeI/CsVvmlusCfOqx5dI+X9cqQWLedHpxiMCbY3d+8OHKuIBd1Bs6oQuTNCnCVs9p/cyxiP2ZTbdZo5nACMW0F6DGnkLXGA1IPEBpKHTFCjhwZY+KHIwadLbtYOjqH0FfAuXytEA21IDgZIRvh0GdgbDQmzt88EPwcoUxSv+UQ99/5FMsedhrgS/fMmupmAG+DnX82xKGSRNtFe73gokrPEsXK0ldWsJhnIcTUCHXalFvYQo4HrYE8g3XBpuLC7iqHtngtk5dIZyv7nA7oT/H79OsXYXxCp8bMMs4A==", true},
		{"dj06WSU3LW53OGM9flBEODZTcSZFcXxVdiB3Y0lxUyUufmdVLnxwYXEkPXF6WH5EKCd1Kw==", newSha3512(nil), "bEJA5Ktjst5WLugaWh81QG31PzpJkpFkLkguiAkhEZKFWS/QRsK9Um6MHliLYqzVc3w/EvKVZkfCqLuANwHai2nuYplUwQYyBTdmIb/LuxIvuW0fL3ehajblDyQ2WhQrMBbiPgmgl6DeyeTFPqBSJSkIgT63A/J2yEUWN8iBXeqy80I8ulpHAT6NBfY/ThqSlpJbLuSN761LOkJhM3s2YxUg2O2ZZ/6DT4EnVN51vqioHfPqRxtWHCiTSV+/vXHD7UdiSwYsQC9432FtDpgsN5Fn0ndASUaMpsrpg5EgUk+rak4WwfgG3SZ1MRwBuE4iG9dk4w6tek48L32+sgqSpQ==", true},

		{"REIiN2hDQUxIJVQzdk1zQSpXclRRelExVWd+YGQoOyx0KHduPzFmcU8zUWosWiA7aFloOWplclAxPCU=", newNoAlg(nil), "UpuBmo7cfUhjIcaN4A0kwciZWZCp3dYqsxLT4uZkJ8t+yqxDkr5BIiGTG7lbSHEqGZd6aIYWgpoOfvGUt5bgISYWysriFjMHI6FH0ObNPjj+ORyrPAzT1KTPzq5UkwC18VhmK1ZwTGtPfVPTjUagH5YRYHFD0c8uztt4QUIU3GB78l3ScjvYNpdiCsZAxcNFFF/wTfhALMr6KQwYGiWYAQCqzfErK70uqV6F9tZYs1JsZpN3y3OCAboZBzg1QvwBfzhttVwhmGNQrgYaMZmHFwyxzDz5abD/w3bpn2N7OGRApFQPXZLd74nI5H3xJS/9zW45cyv+qdPnMC5sP64epQ==", true},
		{"REIiN2hDQUxIJVQzdk1zQSpXclRRelExVWd+YGQoOyx0KHduPzFmcU8zUWosWiA7aFloOWplclAxPCU=", newMd5(nil), "hXYw1IaK6N0WVIOtzBOpZzaEQi/GW6CQaLW7mDYd1B1EnclE7Yd2wCVvmBs/DYQl+qtL4K4EnR0eQoI54L7S7m/0obN7tRz16f0ObLpGmra5JNlTifJRwLfz8ABoqecm271YOD1cDOScGcoEjC9ZTNJnBMCkHuAxsosk4WrxuOwrQ8cmBIpKq0rG88oHVMNlC8jT/d9ThIE5xxoLZF7Wek6mOhiB8vXhawXtd47SS4JSnAZg5oCuW+CHrlUy/CVy/IS7fvwAa/U/Sodg4pbHX/UKPSPBUCTeUIUDfiYyOBMbcL9WdgcdGFrHh7lnmzd+9reBDRk0aStl4klpe1WFDQ==", true},
		{"REIiN2hDQUxIJVQzdk1zQSpXclRRelExVWd+YGQoOyx0KHduPzFmcU8zUWosWiA7aFloOWplclAxPCU=", newSha1(nil), "KcGWAnsvh2uZbmeedd4dsq+MznQwmZEQ3VO3/HyW4+RMGfBemv0LYCjxMHqs6ztag7aJm/7kL+Rq+9YUol9KsnTx8HuwdDeBtzPBf4HrVKfcvxO20KRDmufq1B6Xy6QLN9dWSDnxjTxl0TFO9s/kbG9fdat84LP5Tl3EfEVA2Nm+lz97dt+foocz8iWWYVnd7g8yVkTB8iW8LPveW/mJvG1q5Agb4mfZIkqkptWtsbsfENBW7je3e/X1b4weJVGTuGN7CYImgMCzUpWpuhHcHs67EqMdFlc01i4w26oDD6WhxwTl+zgu7nA6/cjW+9qFhgPwDJFZM8hg7s4QtpsX1Q==", true},
		{"REIiN2hDQUxIJVQzdk1zQSpXclRRelExVWd+YGQoOyx0KHduPzFmcU8zUWosWiA7aFloOWplclAxPCU=", newSha224(nil), "g9n05IPksL54sQVEx1hd29mhFQ/Qb4ecNIZtm7Sk1c4O8CI0CwXfRRNL59Gk+V9oYk/14jCmgpdC0QdUjpjlEjgV7c7SjgIw7AEWP22+sLlBXpNI5uZ9stGep8aKm3fAeBjmEV3xmfvSuxxvJNC2gy0I4jtkGugrVpxul/euEhzFwWqUbbSG8fRizEsn8rUBLdsHMC9sH0rNq28UmuREgHiljNYK3G+PFMYOsgD/2u8YvgDy1vu59LOKX/2gNDmxELaPv4GZie0OmitEP4y5oufF0O4MZMtWEK1FACQvZoaZVVOPhZPwOaswauvGO7SIFSRzPLGQjORlsr+G4ZuTIg==", true},
		{"REIiN2hDQUxIJVQzdk1zQSpXclRRelExVWd+YGQoOyx0KHduPzFmcU8zUWosWiA7aFloOWplclAxPCU=", newSha256(nil), "DLJzXp0uFISoTFT5n8h914YXEHhAsqSv5UAP52YOOWueJugYchwMFXFP+joFE2KetmF5D7htnEZFAI6j1UShuaTlZzmsrybmLOVOSvk2TYApbj1Rus1ZkRIchjDepvrNFOz6K3uE4PZ47uF6zjX1K5kDN+bD8nWULDZvx5p4P4xWGAF4Y2Aczce6yZRDq6cwTrMA4xCJr21cDlVS7URpdfemDweLIXY9NXU0PcbKc6tkL1LD0ZDRtA/3DAzqy/ae1ObyPE14yC+6+++aXYR5qIOE6CqFb8sd+WLJgbIazgfJ5unIM6kcMMl4UzpeNHhekD4gjfw/r/XWCMsjSq/Hlg==", true},
		{"REIiN2hDQUxIJVQzdk1zQSpXclRRelExVWd+YGQoOyx0KHduPzFmcU8zUWosWiA7aFloOWplclAxPCU=", newSha384(nil), "VvgkOdf62PI9YTUT2VydTdYu9JUdag4UXJiG0gjg3z1xQf+651quqLINB0FC2yN4WL+xZhdlsSuoOVcug0FtM2wxMdWfSpMfSpGerG/u1nsc13MxRdyZLQkNOi8enxowxZGvmNFdOgppQaq9LD9a2ni2rWrQ1Fl+PWAfBIlv23PtQqM9uPJdw+IZTW/5N74TOPWhYMf0sa3oFuTjKr6S76pDKLPxfOzwrXu0oBH1g+CG8wIhxAt13khr2mtJIpu06biEaR/rKp7nBtdAiyDFB1CyNnPozAd0UcJEwXfL1k3+bR4hOknJ6D8BaqRNovICAl1knjf+ZWmt65rVeJX+CQ==", true},
		{"REIiN2hDQUxIJVQzdk1zQSpXclRRelExVWd+YGQoOyx0KHduPzFmcU8zUWosWiA7aFloOWplclAxPCU=", newSha512(nil), "GW4XYgmm8H8e+GWRpTcjouTD2l2oub43iT78fCkraobK+/tzWDAE8nxI05U2/9GHXHC68qLG2SdLyauXJA9YmAQBL/2Yh285YgBa5uSsBaswxuHxf82IxQ73nOj9Ek4zhi8Z32BSc46V2Kn9HFQdI3xMnbAQ1Cz+/uwfA1FeEyH3Q3sVNaE9IZheqFVopIVRV+jcma43fAPNls6ZCavQfv8MAdFsY+8SfhiifjeF+yH3vYKDWX5aG3qfFG15RTavUX2fV66OCLYhG0sGdyuirsn5cpbhVs2G+Pt1hkbs5hF59vTbLiDC+fU2gayTA4odImuyaKl35H5NO8t2h0JnoA==", true},
		{"REIiN2hDQUxIJVQzdk1zQSpXclRRelExVWd+YGQoOyx0KHduPzFmcU8zUWosWiA7aFloOWplclAxPCU=", newSha3224(nil), "PjKn0VMEyzqXwf/zTgbZfrCR3XSfHABwEY+cK+EURwScWxdnsQ8B/KFrmg6U1a5vj5DfdI7x2luHTUi3/UAhKvZiHAxCE+AT4o4QtIXKXn425fikQz8RyrFVAYcMEJIHOzGzaclVQaAuNKMQM44peIHxFVlGRL1ZuFzdlwPWSXTDT/LMIFxrH3IOSNiDnXPZxzjLIoC0TVVZLgNVJmypdLd9TYM5FB6mg/loBd9EuIbOLDVhZXrUuJfAk28ojhdYZWM+CLFh09UbByTZhYLT/6vs8xakA45+84GjAT5VZQOzLK7uR4OAzzMLYXpUTkZHa7x7+nnWjEn2zzVjrBV9SA==", true},
		{"REIiN2hDQUxIJVQzdk1zQSpXclRRelExVWd+YGQoOyx0KHduPzFmcU8zUWosWiA7aFloOWplclAxPCU=", newSha3256(nil), "OXVKJwtSoenRmwizPtpjh3sCNmOpU1tnXUnyzl+PEI1P9Rx20GkxkIXlysFT2WdbPn/HsfGMwGJW7YhrVkDXy4uAQxUxSgQouvfZoqGSPp1NtM8iVJOGyKiepgB3GxRzQsev2G8Ik47eNkEDVQa47ct9j198Wvnkf88yjSkK0KxR057MWAi20ipNLirW4ZHDAf1giv68mniKfKxsPWahOA/7JYkv18sxcsISQqRXM8nGI1UuSLt9ER7kIzyAk2mgPCiVlj0hoPGUytmbiUqvEM4QaJfCpR0wVO4f/fob6jwKkGT6wbtia+5xCD7bESIHH8ISDrdexZ01QyNP2r4enw==", true},
		{"REIiN2hDQUxIJVQzdk1zQSpXclRRelExVWd+YGQoOyx0KHduPzFmcU8zUWosWiA7aFloOWplclAxPCU=", newSha3384(nil), "BagFS/QgaVFTKGKpI+eMh+nMXCpI33y8jmatR6ap4fVPHtWY5+63vku3Q9uzr+4XPDclhNK3rtf+r6duZ0y4GU6M9bJuiYWPEYsq/M/M2BQ0pZVqBzYbCps2vDucaehOWS6ivU4Y9tfq+q1VOgZDZYzh9XiWfBL6pL1eIuPk/RMB11tcD91gpa0hKCD5yRzcHxmF+OVqdnyr9RT79TnR8yQ8Zf7qwBws/bPqMwvEmQsssK67wA+3vTrx8Gqgq1RfYqvIjY2llqrkeohld3O75wHAtbUFMXu8HbI4+fq1Jp3Jr/riVCScIQNv2TyPnPcWO0yfqCj+D86LGYoHoEOXrg==", true},
		{"REIiN2hDQUxIJVQzdk1zQSpXclRRelExVWd+YGQoOyx0KHduPzFmcU8zUWosWiA7aFloOWplclAxPCU=", newSha3512(nil), "cSsxjrYkwfagdcwmA+5emRGspA6132BE/zU/QiG0pXOcaJCFE/DQaz0zPFUv/+D4BBdTx/7T/fUKFA4b3oU9KQ3RvUWaUGruwURsQ10rbmVleQdh8eODSuW38r9Vf2n/qq6VvE/2LBTM8Kamd3/czE/5RAJyCcywFmOKMKkkV96asZlb/bBeBtRSz8ZDpbyGbjm2k/cC5sxuEYgR6X1veH0wmANIsrM04+Dj6AZ4LtpUfG7hNCDUpiONmeO5KpBGvN+3bHwxuNXz311CtpJZcsr5ONvtD4l7vPv7ggQB+C1x9VvZXuJaieyk8Gm5F4oGXXfgmKsve6vAlfonpl4pmg==", true},

		{"Z0gxI00zZzNkMmkjYFxCXDg0K2Yhek9Se0hTRnR3cypSMjQmWUc=", newNoAlg(nil), "SjNvKuuJ8AnBjX8dIx3ums231M5AsVTIPrdonwvcH2lWqAOip8Bv3+hoYjt5jxPwtHxYylEJpJVXyL7q/uaxO8TATok1n/5gPd7ZzvuhuIpABe8Ot/MjcGmeI1Xdz6R6Mb+9QtSugXmy5zHqcqs4kpqQQfGSOwENktxPXqHZFKps9aR5rX945vjGbUV62EKeo76ItOdXMV+ZCN8M1denJTpEtl+Q29uEjaaCvsdwNPIR4JYqb56IjevhAt8kTXpfIypTvEKaeoMpbZaZDbIxtii2Qu+/6+HX4Mog4Bvid/FSj3qSIoPWs6UgqKnNLpMLoc3S2Foh7ZhedSDUvIH4eg==", false},
		{"REIiN2hDQUxIJVQzdk1zQSpXclRRelExVWd+YGQoOyx0KHduPzFmcU8zUWosWiA7aFloOWplclAxPCU=", newSha3512(nil), "hXYw1IaK6N0WVIOtzBOpZzaEQi/GW6CQaLW7mDYd1B1EnclE7Yd2wCVvmBs/DYQl+qtL4K4EnR0eQoI54L7S7m/0obN7tRz16f0ObLpGmra5JNlTifJRwLfz8ABoqecm271YOD1cDOScGcoEjC9ZTNJnBMCkHuAxsosk4WrxuOwrQ8cmBIpKq0rG88oHVMNlC8jT/d9ThIE5xxoLZF7Wek6mOhiB8vXhawXtd47SS4JSnAZg5oCuW+CHrlUy/CVy/IS7fvwAa/U/Sodg4pbHX/UKPSPBUCTeUIUDfiYyOBMbcL9WdgcdGFrHh7lnmzd+9reBDRk0aStl4klpe1WFDQ==", false},
		{"REIiN2hDQUxIJVQzdk1zQSpXclRRelExVWd+YGQoOyx0KHduPzFmcU8zUWosWiA7aFloOWplclAxPCU=", newSha512(nil), "cSV8v78EUUxnV9Z69jmsffjGfmtY5xVQt2W5i2MHZSIM9MQWhPdPTRGT4FmgfeyJZLn2AFNfBA61eR40PeSOyuSLGgrUuUERZEoYxdyl/9KQ7D9NT5K8JRBTtHowm5/zD7qhCPR+bJ4NiD9pRxTZb7MvmBRdJ0jeKRZYTBXTS6FULjxaEGB09Xr/gPQ7i0yGWjqYj52LzkLOErnTTPzTvhQssOmFU1mrQxFOqPFo++YYd48OLIMP0p4q3Swbxx+Em1PpisDRKW5i58UhIEPdveGyGgd3BDgTBAQ8rSkUIPQFgVtgDpgLJaTFvuT1E6v5xNzhS52mi7PhhMgeX1KIVg==", false},
	} {
		msg, err := base64.StdEncoding.DecodeString(test.msg)
		require.NoError(t, err)
		sig, err := base64.StdEncoding.DecodeString(test.sig)
		require.NoErrorf(t, err, "#%d", i)
		r, err := rsaVerify(nil, test.alg, rideByteVector(msg), rideByteVector(sig), rideByteVector(pk))
		require.NoErrorf(t, err, "#%d", i)
		assert.Equalf(t, rideBoolean(test.ok), r, "#%d", i)
	}
}

func TestCheckMerkleProof(t *testing.T) {
	for _, test := range []struct {
		root   string
		proof  string
		leaf   string
		result bool
	}{
		{"eh9fm3HeHZ3XA/UfMpC9HSwLVMyBLgkAJL0MIVBIoYk=", "ACCP8jyg8Rv62mE4IMD4FGATnUXEIoCIK0LMoQCjAGpl5AEg16lhBiAz+xB8hwUs8U7dTJeGmJQyWVfXmHqzA+b2YuUBICJEors9RDiMZNeWp2yIlJrpf/a4rZxTvI7yIx3D5pihACAaVrwYIveDbOb3uE+Hj1w+Tl0vornHqPT9pCja/TmfPgAgxGoHWeIYY3RDkfAyYD99LA6OXdiXaB9a86EifTMS728AINbkCaDKCXEc5i61+c3ewBPFoCCYMCyvIrDbmHAThKt4ACAUkUex5ycLaviKxbHHkaC563PXFUWouAlN7c1xjz98Sw==", "AAAdIQ==", true},
		{"eh9fm3HeHZ3XA/UfMpC9HSwLVMyBLgkAJL0MIVBIoYk=", "ACDdSC04SpOqrUb7PbWs5NaLSSm/k6d1eG0MgFwTDEeJXAAg0iC2Dfqsu4tJUQt+xiDjvHyxUVu664rKruVL8zs6c60AIKLhp/AFQkokTe/NMQnKFL5eTMvDlFejApmJxPY6Rp8XACAWrdgB8DwvPA8D04E9HgUjhKghAn5aqtZnuKcmpLHztQAgd2OG15WYz90r1WipgXwjdq9WhvMIAtvGlm6E3WYY12oAIJXPPVIdbwOTdUJvCgMI4iape2gvR55vsrO2OmJJtZUNASAya23YyBl+EpKytL9+7cPdkeMMWSjk0Bc0GNnqIisofQ==", "AAAc6w==", true},
		{"eh9fm3HeHZ3XA/UfMpC9HSwLVMyBLgkAJL0MIVBIoYk=", "ASADLSXbJGHQ7MMNaAqIfuLAwkvd7pQNnSQKcRnd3TYA0gAgNqksHYDS1xq5mKOpcWhxdM9KtzAJwVlJ8RECYsm9PMkAIEYOaapf0SZM4wZS8nZ95byib0SgjBLy1XG676X6lvoAASBOVhj3XzjWhqziBwKr/2M6v9VYF026vuWwXieZWMUdSwEgPqfL+ywsEjtOpywTh+k4zz23LGD2KGWHqfJvD8/9WdgBICdQYY0pkNys0gKNdIzTMj3Ou1Ags2EgP237fvxZqR9yACAUkUex5ycLaviKxbHHkaC563PXFUWouAlN7c1xjz98Sw==", "AAAc+w==", true},
		{"eh9fm3HeHZ3XA/UfMpC9HSwLVMyBLgkAJL0MIVBIoYk=", "ACBlQ+wlERW7AiK0dPotu7wLCCaMcH+X2D9XEU+D8TSNbwEgld8vUreEqWpiFo0nMwUsiP6LPhi8XWpV6Gge/3edo5MBIFCGuyg86lVn9ga7hNacZPBNd6T5gtMk+5OWpO8HthAmASDPIhoSPwQ9YL5aa+S6MjaLNe74dY3/Mq/OrpP7C46/8wAg1FSDEXwBdMgQkmK245kByRV39HfsgpmTdbbYd85GqI0BICdQYY0pkNys0gKNdIzTMj3Ou1Ags2EgP237fvxZqR9yACAUkUex5ycLaviKxbHHkaC563PXFUWouAlN7c1xjz98Sw==", "AAAIVw==", true},
		{"eh9fm3HeHZ3XA/UfMpC9HSwLVMyBLgkAJL0MIVBIoYk=", "ACBlQ+wlERW7AiK0dPotu7wLCCaMcH+X2D9XEU+D8TSNbwEgld8vUreEqWpiFo0nMwUsiP6LPhi8XWpV6Gge/3edo5MBIFCGuyg86lVn9ga7hNacZPBNd6T5gtMk+5OWpO8HthAmASDPIhoSPwQ9YL5aa+S6MjaLNe74dY3/Mq/OrpP7C46/8wAg1FSDEXwBdMgQkmK245kByRV39HfsgpmTdbbYd85GqI0BICdQYY0pkNys0gKNdIzTMj3Ou1Ags2EgP237fvxZqR9yACAUkUex5ycLaviKxbHHkaC563PXFUWouAlN7c1xjz98Sw==", "AAAdIQ==", false},
		{"AYzKgOs9ARx/ulwB5wBMAAsB//8Aj381Wv8lvRA8gMR/owBwlU8BsQD//7jAnABQ", "ACCtPAMekYsdrprYYtydmNgluQzuW4v8vw2V96ufptzLRAEgkZVHs/yAFKm+dzB6zGol3RqipV9n8J5tkgiA/xGxfIUBIIWgSXngwWlUvpTBVbUM9D2zGEcaLio1PlZNAgkUcpgtASBIvie1RD4kOXIEWFHyWKxGyXR+NAr1r/GX5huq/HOV+gAgHdWZ4xwPTlrgQjIL1M0aOephVd9bOEK4nO08qmyR54oAIJFT7UAb6kacEYQPYORHoMEUwF6hhVbuI3RBPcsMyg9SASCNjzIYs57ugoE56TuTjnSbtkKnJL2c0qxZ/NxEfVAf4w==", "AAASIA==", false},
		{"", "ACBx7RO4K2tuSrrQ+OG3jn8uAT2qKUlxAR1bEz/ucQEsWgAgLFOaa1LHOwhqzFou9Tece3AUeC0izlUraXyfAxnyLGMBIG/cdbO2OvahmTl/38TlRqUKZEhygqlov1KuxYPDLnPhACBUIRPanY7B4wSCGIQr8rifqw1PYIUwJB9Xj/ZFWpSRzwAgTzGXR+KVcknm5jJzJxZocqdtF14Hd8nJliISmI8lrLsAIDwdXWHBoJDzVc31XmVUOPJjgf4oezXhydg8W5nPU5NgACCVh+rJdfzMBUxlzl5N+EJ07X6/REWE8jmB4v319R0L9Q==", "AAAkig==", false},
		{"+YJ4xei2Zj95SyUgDAKivHRtZmtp9k1dex3r3MUO+qE=", "AAA=", "b25l", true},
		{"+YJ4xei2Zj95SyUgDAKivHRtZmtp9k1dex3r3MUO+qE=", "AAAA", "b25l", false},
		{"BvdlUdF6mChCHP/oLvVz2XXq9nBjTIivx8ekUxyv4Jc=", "AA==", "b25l", false},
		{"+YJ4xei2Zj95SyUgDAKivHRtZmtp9k1dex3r3MUO+qE=", "AAE=", "b25l", false},
		{"+YJ4xei2Zj95SyUgDAKivHRtZmtp9k1dex3r3MUO+qE=", "", "b25l", false},
		{"d9bgB9if3XVM9fe+48c4/VSEdfmqTSMTWkpJxUqLsVw=", "ACCTBUdXB60nbh3qIIdmjvj2HMyhJ5RBlNuSzRxDjsXfPQ==", "b25l", true},
		{"d9bgB9if3XVM9fe+48c4/VSEdfmqTSMTWkpJxUqLsVw=", "ASAG92VR0XqYKEIc/+gu9XPZder2cGNMiK/Hx6RTHK/glw==", "dHdv", true},
		{"r25IskaiOuKSJVv+YVyCTHqy+GUCWxnTSSVjP7YjRms=", "ACCTBUdXB60nbh3qIIdmjvj2HMyhJ5RBlNuSzRxDjsXfPQAgqV3r5um7EyOBsrm5cNxe166J2UTv0ecd4YAjwYvhw9gAIBkZnGsnn99LWW5ibWKO9dbcDa95qlCwdMUAZnQ0zsSHACBFc08tWQBIDwhWu2zaUlkBuGP/BOJBwEa0TDaPTTDq1A==", "b25l", true},
		{"r25IskaiOuKSJVv+YVyCTHqy+GUCWxnTSSVjP7YjRms=", "ASAG92VR0XqYKEIc/+gu9XPZder2cGNMiK/Hx6RTHK/glwAgqV3r5um7EyOBsrm5cNxe166J2UTv0ecd4YAjwYvhw9gAIBkZnGsnn99LWW5ibWKO9dbcDa95qlCwdMUAZnQ0zsSHACBFc08tWQBIDwhWu2zaUlkBuGP/BOJBwEa0TDaPTTDq1A==", "dHdv", true},
		{"r25IskaiOuKSJVv+YVyCTHqy+GUCWxnTSSVjP7YjRms=", "ACDFNqa4s+qMMjyHDkd3wALrBuWlReRrEMUhEGINmPxBtgEgd9bgB9if3XVM9fe+48c4/VSEdfmqTSMTWkpJxUqLsVwAIBkZnGsnn99LWW5ibWKO9dbcDa95qlCwdMUAZnQ0zsSHACBFc08tWQBIDwhWu2zaUlkBuGP/BOJBwEa0TDaPTTDq1A==", "dGhyZWU=", true},
		{"r25IskaiOuKSJVv+YVyCTHqy+GUCWxnTSSVjP7YjRms=", "ASD+Q5E4EjGnbX2bOLx4VAUOFsTMAxlunOYRHktspTHaWAEgd9bgB9if3XVM9fe+48c4/VSEdfmqTSMTWkpJxUqLsVwAIBkZnGsnn99LWW5ibWKO9dbcDa95qlCwdMUAZnQ0zsSHACBFc08tWQBIDwhWu2zaUlkBuGP/BOJBwEa0TDaPTTDq1A==", "Zm91cg==", true},
		{"r25IskaiOuKSJVv+YVyCTHqy+GUCWxnTSSVjP7YjRms=", "ACDmklNa/tWyRtlwDn9zniHF5UlBCWg4j9ac0zB7Uyt3jQAgZc5JlfwzRL+/zvy0UBFYn2KH9ucvfM6EfLoDxYHADZ8BIL0hz1FSQpvkYrqjh6T7U8T1pX0qXnoMMatb5C/rlgxOACBFc08tWQBIDwhWu2zaUlkBuGP/BOJBwEa0TDaPTTDq1A==", "Zml2ZQ==", true},
		{"r25IskaiOuKSJVv+YVyCTHqy+GUCWxnTSSVjP7YjRms=", "ASBouwl99wCYVUNxalwv92EdY8VyCLzE6fDBtENWPnQEdgAgZc5JlfwzRL+/zvy0UBFYn2KH9ucvfM6EfLoDxYHADZ8BIL0hz1FSQpvkYrqjh6T7U8T1pX0qXnoMMatb5C/rlgxOACBFc08tWQBIDwhWu2zaUlkBuGP/BOJBwEa0TDaPTTDq1A==", "c2l4", true},
		{"r25IskaiOuKSJVv+YVyCTHqy+GUCWxnTSSVjP7YjRms=", "ACD7UfkUEaMeNZ2K/nNt7gpZ8NClGYsfOkZPIT+jdw5oUAEgCxgJy40nSZ8FFaSvkLG2q9zFSGCMZRVIhIp8Mq6pAHMBIL0hz1FSQpvkYrqjh6T7U8T1pX0qXnoMMatb5C/rlgxOACBFc08tWQBIDwhWu2zaUlkBuGP/BOJBwEa0TDaPTTDq1A==", "c2V2ZW4=", true},
		{"r25IskaiOuKSJVv+YVyCTHqy+GUCWxnTSSVjP7YjRms=", "ASCzQhdi1jyM+eQd3s7/zZYRvpiI4uuHcRSHwsHIvIly+AEgCxgJy40nSZ8FFaSvkLG2q9zFSGCMZRVIhIp8Mq6pAHMBIL0hz1FSQpvkYrqjh6T7U8T1pX0qXnoMMatb5C/rlgxOACBFc08tWQBIDwhWu2zaUlkBuGP/BOJBwEa0TDaPTTDq1A==", "ZWlnaHQ=", true},
		{"r25IskaiOuKSJVv+YVyCTHqy+GUCWxnTSSVjP7YjRms=", "AAAAAAAAASBm6bRiUqWGohBhYktqMWoCLx/rxN/pzAD6Q1PyAj4H9w==", "bmluZQ==", true},
	} {
		root, err := base64.StdEncoding.DecodeString(test.root)
		require.NoError(t, err)
		proof, err := base64.StdEncoding.DecodeString(test.proof)
		require.NoError(t, err)
		leaf, err := base64.StdEncoding.DecodeString(test.leaf)
		require.NoError(t, err)
		r, err := checkMerkleProof(nil, rideByteVector(root), rideByteVector(proof), rideByteVector(leaf))
		require.NoError(t, err)
		assert.Equal(t, rideBoolean(test.result), r)
	}
}

func TestIntValueFromState(t *testing.T) {
	notFoundErr := errors.New("not found")
	correctAddress := proto.MustAddressFromString("3Myqjf1D44wR8Vko4Tr5CwSzRNo2Vg9S7u7")
	correctAlias := proto.NewAlias('T', "good")
	incorrectAddress := proto.MustAddressFromString("3N3isZTp6tchjYox99bpxFkqxxySKY6FQsi")
	incorrectAlias := proto.NewAlias('T', "bad")
	correctAddressRecipient := proto.NewRecipientFromAddress(correctAddress)
	correctAliasRecipient := proto.NewRecipientFromAlias(*correctAlias)
	incorrectAddressRecipient := proto.NewRecipientFromAddress(incorrectAddress)
	incorrectAliasRecipient := proto.NewRecipientFromAlias(*incorrectAlias)
	ss := types.NewMockSmartState(t)
	ss.EXPECT().RetrieveNewestIntegerEntry(mock.Anything, mock.Anything).RunAndReturn(
		func(account proto.Recipient, key string) (*proto.IntegerDataEntry, error) {
			if (account.Eq(correctAddressRecipient) || account.Eq(correctAliasRecipient)) && key == "key" {
				return &proto.IntegerDataEntry{Key: "key", Value: 100500}, nil
			}
			return nil, notFoundErr
		}).Maybe()
	ss.EXPECT().IsNotFound(mock.Anything).RunAndReturn(func(err error) bool {
		return errors.Is(err, notFoundErr)
	}).Maybe()
	env := NewMockEnvironment(t)
	env.EXPECT().state().Return(ss).Maybe()
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{recipientToObject(correctAddressRecipient), rideString("key")}, false, rideInt(100500)},
		{[]rideType{recipientToObject(correctAliasRecipient), rideString("key")}, false, rideInt(100500)},
		{[]rideType{recipientToObject(correctAddressRecipient), rideString("xxx")}, true, nil},
		{[]rideType{recipientToObject(correctAliasRecipient), rideString("xxx")}, true, nil},
		{[]rideType{recipientToObject(incorrectAddressRecipient), rideString("key")}, true, nil},
		{[]rideType{recipientToObject(incorrectAliasRecipient), rideString("key")}, true, nil},
		{[]rideType{}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{recipientToObject(correctAddressRecipient)}, true, nil},
		{[]rideType{recipientToObject(correctAliasRecipient)}, true, nil},
		{[]rideType{rideString("xxx"), rideInt(12345)}, true, nil},
		{[]rideType{recipientToObject(correctAddressRecipient), rideInt(12345)}, true, nil},
		{[]rideType{recipientToObject(correctAliasRecipient), rideInt(12345)}, true, nil},
	} {
		r, err := intValueFromState(env, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestBytesValueFromState(t *testing.T) {
	notFoundErr := errors.New("not found")
	correctAddress := proto.MustAddressFromString("3Myqjf1D44wR8Vko4Tr5CwSzRNo2Vg9S7u7")
	correctAlias := proto.NewAlias('T', "good")
	incorrectAddress := proto.MustAddressFromString("3N3isZTp6tchjYox99bpxFkqxxySKY6FQsi")
	incorrectAlias := proto.NewAlias('T', "bad")
	correctAddressRecipient := proto.NewRecipientFromAddress(correctAddress)
	correctAliasRecipient := proto.NewRecipientFromAlias(*correctAlias)
	incorrectAddressRecipient := proto.NewRecipientFromAddress(incorrectAddress)
	incorrectAliasRecipient := proto.NewRecipientFromAlias(*incorrectAlias)
	ss := types.NewMockSmartState(t)
	ss.EXPECT().RetrieveNewestBinaryEntry(mock.Anything, mock.Anything).RunAndReturn(
		func(account proto.Recipient, key string) (*proto.BinaryDataEntry, error) {
			if (account.Eq(correctAddressRecipient) || account.Eq(correctAliasRecipient)) && key == "key" {
				return &proto.BinaryDataEntry{Key: "key", Value: []byte("value")}, nil
			}
			return nil, notFoundErr
		}).Maybe()
	ss.EXPECT().IsNotFound(mock.Anything).RunAndReturn(func(err error) bool {
		return errors.Is(err, notFoundErr)
	}).Maybe()
	env := NewMockEnvironment(t)
	env.EXPECT().state().Return(ss).Maybe()
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{recipientToObject(correctAddressRecipient), rideString("key")}, false, rideByteVector("value")},
		{[]rideType{recipientToObject(correctAliasRecipient), rideString("key")}, false, rideByteVector("value")},
		{[]rideType{recipientToObject(correctAddressRecipient), rideString("xxx")}, true, nil},
		{[]rideType{recipientToObject(correctAliasRecipient), rideString("xxx")}, true, nil},
		{[]rideType{recipientToObject(incorrectAddressRecipient), rideString("key")}, true, nil},
		{[]rideType{recipientToObject(incorrectAliasRecipient), rideString("key")}, true, nil},
		{[]rideType{}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{recipientToObject(correctAddressRecipient)}, true, nil},
		{[]rideType{recipientToObject(correctAliasRecipient)}, true, nil},
		{[]rideType{rideString("xxx"), rideInt(12345)}, true, nil},
		{[]rideType{recipientToObject(correctAddressRecipient), rideInt(12345)}, true, nil},
		{[]rideType{recipientToObject(correctAliasRecipient), rideInt(12345)}, true, nil},
	} {
		r, err := bytesValueFromState(env, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestStringValueFromState(t *testing.T) {
	notFoundErr := errors.New("not found")
	correctAddress := proto.MustAddressFromString("3Myqjf1D44wR8Vko4Tr5CwSzRNo2Vg9S7u7")
	correctAlias := proto.NewAlias('T', "good")
	incorrectAddress := proto.MustAddressFromString("3N3isZTp6tchjYox99bpxFkqxxySKY6FQsi")
	incorrectAlias := proto.NewAlias('T', "bad")
	correctAddressRecipient := proto.NewRecipientFromAddress(correctAddress)
	correctAliasRecipient := proto.NewRecipientFromAlias(*correctAlias)
	incorrectAddressRecipient := proto.NewRecipientFromAddress(incorrectAddress)
	incorrectAliasRecipient := proto.NewRecipientFromAlias(*incorrectAlias)
	ss := types.NewMockSmartState(t)
	ss.EXPECT().RetrieveNewestStringEntry(mock.Anything, mock.Anything).RunAndReturn(
		func(account proto.Recipient, key string) (*proto.StringDataEntry, error) {
			if (account.Eq(correctAddressRecipient) || account.Eq(correctAliasRecipient)) && key == "key" {
				return &proto.StringDataEntry{Key: "key", Value: "value"}, nil
			}
			return nil, notFoundErr
		}).Maybe()
	ss.EXPECT().IsNotFound(mock.Anything).RunAndReturn(func(err error) bool {
		return errors.Is(err, notFoundErr)
	}).Maybe()
	env := NewMockEnvironment(t)
	env.EXPECT().state().Return(ss).Maybe()
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{recipientToObject(correctAddressRecipient), rideString("key")}, false, rideString("value")},
		{[]rideType{recipientToObject(correctAliasRecipient), rideString("key")}, false, rideString("value")},
		{[]rideType{recipientToObject(correctAddressRecipient), rideString("xxx")}, true, nil},
		{[]rideType{recipientToObject(correctAliasRecipient), rideString("xxx")}, true, nil},
		{[]rideType{recipientToObject(incorrectAddressRecipient), rideString("key")}, true, nil},
		{[]rideType{recipientToObject(incorrectAliasRecipient), rideString("key")}, true, nil},
		{[]rideType{}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{recipientToObject(correctAddressRecipient)}, true, nil},
		{[]rideType{recipientToObject(correctAliasRecipient)}, true, nil},
		{[]rideType{rideString("xxx"), rideInt(12345)}, true, nil},
		{[]rideType{recipientToObject(correctAddressRecipient), rideInt(12345)}, true, nil},
		{[]rideType{recipientToObject(correctAliasRecipient), rideInt(12345)}, true, nil},
	} {
		r, err := stringValueFromState(env, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestBooleanValueFromState(t *testing.T) {
	notFoundErr := errors.New("not found")
	correctAddress := proto.MustAddressFromString("3Myqjf1D44wR8Vko4Tr5CwSzRNo2Vg9S7u7")
	correctAlias := proto.NewAlias('T', "good")
	incorrectAddress := proto.MustAddressFromString("3N3isZTp6tchjYox99bpxFkqxxySKY6FQsi")
	incorrectAlias := proto.NewAlias('T', "bad")
	correctAddressRecipient := proto.NewRecipientFromAddress(correctAddress)
	correctAliasRecipient := proto.NewRecipientFromAlias(*correctAlias)
	incorrectAddressRecipient := proto.NewRecipientFromAddress(incorrectAddress)
	incorrectAliasRecipient := proto.NewRecipientFromAlias(*incorrectAlias)
	ss := types.NewMockSmartState(t)
	ss.EXPECT().RetrieveNewestBooleanEntry(mock.Anything, mock.Anything).RunAndReturn(
		func(account proto.Recipient, key string) (*proto.BooleanDataEntry, error) {
			if (account.Eq(correctAddressRecipient) || account.Eq(correctAliasRecipient)) && key == "key" {
				return &proto.BooleanDataEntry{Key: "key", Value: true}, nil
			}
			return nil, notFoundErr
		}).Maybe()
	ss.EXPECT().IsNotFound(mock.Anything).RunAndReturn(func(err error) bool {
		return errors.Is(err, notFoundErr)
	}).Maybe()
	env := NewMockEnvironment(t)
	env.EXPECT().state().Return(ss).Maybe()
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{recipientToObject(correctAddressRecipient), rideString("key")}, false, rideBoolean(true)},
		{[]rideType{recipientToObject(correctAliasRecipient), rideString("key")}, false, rideBoolean(true)},
		{[]rideType{recipientToObject(correctAddressRecipient), rideString("xxx")}, true, nil},
		{[]rideType{recipientToObject(correctAliasRecipient), rideString("xxx")}, true, nil},
		{[]rideType{recipientToObject(incorrectAddressRecipient), rideString("key")}, true, nil},
		{[]rideType{recipientToObject(incorrectAliasRecipient), rideString("key")}, true, nil},
		{[]rideType{}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{recipientToObject(correctAddressRecipient)}, true, nil},
		{[]rideType{recipientToObject(correctAliasRecipient)}, true, nil},
		{[]rideType{rideString("xxx"), rideInt(12345)}, true, nil},
		{[]rideType{recipientToObject(correctAddressRecipient), rideInt(12345)}, true, nil},
		{[]rideType{recipientToObject(correctAliasRecipient), rideInt(12345)}, true, nil},
	} {
		r, err := booleanValueFromState(env, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}
func TestIntValueFromSelfState(t *testing.T) {
	notFoundErr := errors.New("not found")
	correctAddress := proto.MustAddressFromString("3Myqjf1D44wR8Vko4Tr5CwSzRNo2Vg9S7u7")
	ss := types.NewMockSmartState(t)
	ss.EXPECT().RetrieveNewestIntegerEntry(mock.Anything, mock.Anything).RunAndReturn(
		func(account proto.Recipient, key string) (*proto.IntegerDataEntry, error) {
			if *account.Address() == correctAddress && key == "key" {
				return &proto.IntegerDataEntry{Key: "key", Value: 100500}, nil
			}
			return nil, notFoundErr
		}).Maybe()
	ss.EXPECT().IsNotFound(mock.Anything).RunAndReturn(func(err error) bool {
		return errors.Is(err, notFoundErr)
	}).Maybe()
	env := NewMockEnvironment(t)
	env.EXPECT().state().Return(ss).Maybe()
	env.EXPECT().this().Return(rideAddress(correctAddress)).Maybe()
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideString("key")}, false, rideInt(100500)},
		{[]rideType{rideString("xxx")}, true, nil},
		{[]rideType{}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{rideString("xxx"), rideInt(12345)}, true, nil},
	} {
		r, err := intValueFromSelfState(env, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestBytesValueFromSelfState(t *testing.T) {
	notFoundErr := errors.New("not found")
	correctAddress := proto.MustAddressFromString("3Myqjf1D44wR8Vko4Tr5CwSzRNo2Vg9S7u7")
	ss := types.NewMockSmartState(t)
	ss.EXPECT().RetrieveNewestBinaryEntry(mock.Anything, mock.Anything).RunAndReturn(
		func(account proto.Recipient, key string) (*proto.BinaryDataEntry, error) {
			if *account.Address() == correctAddress && key == "key" {
				return &proto.BinaryDataEntry{Key: "key", Value: []byte("value")}, nil
			}
			return nil, notFoundErr
		}).Maybe()
	ss.EXPECT().IsNotFound(mock.Anything).RunAndReturn(func(err error) bool {
		return errors.Is(err, notFoundErr)
	}).Maybe()
	env := NewMockEnvironment(t)
	env.EXPECT().state().Return(ss).Maybe()
	env.EXPECT().this().Return(rideAddress(correctAddress)).Maybe()
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideString("key")}, false, rideByteVector("value")},
		{[]rideType{rideString("xxx")}, true, nil},
		{[]rideType{}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{rideString("xxx"), rideInt(12345)}, true, nil},
	} {
		r, err := bytesValueFromSelfState(env, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestStringValueFromSelfState(t *testing.T) {
	notFoundErr := errors.New("not found")
	correctAddress := proto.MustAddressFromString("3Myqjf1D44wR8Vko4Tr5CwSzRNo2Vg9S7u7")
	ss := types.NewMockSmartState(t)
	ss.EXPECT().RetrieveNewestStringEntry(mock.Anything, mock.Anything).RunAndReturn(
		func(account proto.Recipient, key string) (*proto.StringDataEntry, error) {
			if *account.Address() == correctAddress && key == "key" {
				return &proto.StringDataEntry{Key: "key", Value: "value"}, nil
			}
			return nil, notFoundErr
		}).Maybe()
	ss.EXPECT().IsNotFound(mock.Anything).RunAndReturn(func(err error) bool {
		return errors.Is(err, notFoundErr)
	}).Maybe()
	env := NewMockEnvironment(t)
	env.EXPECT().state().Return(ss).Maybe()
	env.EXPECT().this().Return(rideAddress(correctAddress)).Maybe()
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideString("key")}, false, rideString("value")},
		{[]rideType{rideString("xxx")}, true, nil},
		{[]rideType{}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{rideString("xxx"), rideInt(12345)}, true, nil},
	} {
		r, err := stringValueFromSelfState(env, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestBooleanValueFromSelfState(t *testing.T) {
	notFoundErr := errors.New("not found")
	correctAddress := proto.MustAddressFromString("3Myqjf1D44wR8Vko4Tr5CwSzRNo2Vg9S7u7")
	ss := types.NewMockSmartState(t)
	ss.EXPECT().RetrieveNewestBooleanEntry(mock.Anything, mock.Anything).RunAndReturn(
		func(account proto.Recipient, key string) (*proto.BooleanDataEntry, error) {
			if *account.Address() == correctAddress && key == "key" {
				return &proto.BooleanDataEntry{Key: "key", Value: true}, nil
			}
			return nil, notFoundErr
		}).Maybe()
	ss.EXPECT().IsNotFound(mock.Anything).RunAndReturn(func(err error) bool {
		return errors.Is(err, notFoundErr)
	}).Maybe()
	env := NewMockEnvironment(t)
	env.EXPECT().state().Return(ss).Maybe()
	env.EXPECT().this().Return(rideAddress(correctAddress)).Maybe()
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideString("key")}, false, rideBoolean(true)},
		{[]rideType{rideString("xxx")}, true, nil},
		{[]rideType{}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{rideString("xxx"), rideInt(12345)}, true, nil},
	} {
		r, err := booleanValueFromSelfState(env, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestTransferFromProtobuf(t *testing.T) {
	var scheme byte = 'T'
	te := NewMockEnvironment(t)
	te.EXPECT().scheme().Return(byte('T')).Maybe()
	seed, err := base58.Decode("3TUPTbbpiM5UmZDhMmzdsKKNgMvyHwZQncKWfJrxk3bc")
	require.NoError(t, err)
	sk, pk, err := crypto.GenerateKeyPair(seed)
	require.NoError(t, err)
	ts := uint64(time.Now().UnixNano() / 1000000)
	addr, err := proto.NewAddressFromPublicKey(scheme, pk)
	require.NoError(t, err)
	rcp := proto.NewRecipientFromAddress(addr)
	att := []byte("some attachment")
	tx := proto.NewUnsignedTransferWithProofs(3, pk, proto.OptionalAsset{}, proto.OptionalAsset{}, ts, 1234500000000, 100000, rcp, att)
	err = tx.GenerateID(scheme)
	require.NoError(t, err)
	err = tx.Sign(scheme, sk)
	require.NoError(t, err)
	bts, err := tx.MarshalSignedToProtobuf(scheme)
	require.NoError(t, err)

	for _, test := range []struct {
		args []rideType
		fail bool
		inst rideType
		id   rideType
	}{
		{[]rideType{rideByteVector(bts)}, false, rideString("TransferTransaction"), rideByteVector(tx.ID.Bytes())},
		{[]rideType{rideUnit{}}, true, nil, nil},
		{[]rideType{}, true, nil, nil},
		{[]rideType{rideString("x")}, true, nil, nil},
	} {
		r, err := transferFromProtobuf(te, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			inst, err := r.get(instanceField)
			require.NoError(t, err)
			assert.Equal(t, test.inst, inst)
			id, err := r.get("id")
			require.NoError(t, err)
			assert.Equal(t, test.id, id)
		}
	}
}

func TestCalculateAssetID(t *testing.T) {
	t.SkipNow()
}

func TestSimplifiedIssue(t *testing.T) {
	t.SkipNow()
}

func TestFullIssue(t *testing.T) {
	t.SkipNow()
}

func TestRebuildMerkleRoot(t *testing.T) {
	t.Run("stagenet_tx_7Sdny5J2gq1JF5BNPWWdibMneGEQa7FSV9WFyBfU5yrL", func(t *testing.T) {
		var testData = struct {
			index  int
			root   string
			leaf   string
			proofs []string
		}{
			0,
			"2tbkpGTZgHdRySdzELT9ZzRSQ5bv25wisM8vWe2z3V3h",
			"DcasUHxyPk3bYLZs5h17SjZJAP4uUEzjkycboi4YAXGD",
			[]string{
				"D4bn122GiEqs99z526GdhYETJqctLHGSmWokypEo9qu",
				"DqspFkHCwkUdN8FsHkzVEGtfzhycFPgNNyi7YeMQunpR",
				"9YapWwCMpJaytFUaSnBwGpHsuGuixtnChpPyzSZeQCC7",
				"9CorA9cjXNdDQ3dxMk5aL4myMBELVdX1FH5RrJ6RTtG8",
				"J1ZLoKt7wsX2oCXtWYrtaCxKJZyL1ZyZXYgVBXPhXtKh",
				"Fm8onvGicJFTfPcBgRXMHY863HhPHHi3huHKCoBeyBFC",
				"9jvzHEcg5NTgXAxyxtbSS3Qq9Zp84gcZ5WJTJWSZeGNr",
				"32XGrpXv46NtBcHjaygGdwn1KqHqen3oNJSmRCAt7waN",
				"2FM86QERU97ewCicP3NiYPKEDYe7jrriHFn9NSKgo3mE",
				"6ze4HCcxj7gpjzAuE9Tco3nLU186mC6FAUZFbyuSVjaj",
			},
		}
		base58StringsToRideByteVectors := func(t *testing.T, base58Strings []string) rideList {
			res := make(rideList, len(base58Strings))
			for i, s := range base58Strings {
				b, err := base58.Decode(s)
				require.NoError(t, err)
				res[i] = rideByteVector(b)
			}
			return res
		}
		root, err := base58.Decode(testData.root)
		require.NoError(t, err)
		leaf, err := base58.Decode(testData.leaf)
		require.NoError(t, err)
		merkleProofs := base58StringsToRideByteVectors(t, testData.proofs)
		r, err := rebuildMerkleRoot(nil, merkleProofs, rideByteVector(leaf), rideInt(testData.index))
		assert.NoError(t, err)
		assert.Equal(t, "ByteVector", r.instanceOf())
		assert.Equal(t, rideType(rideByteVector(root)), r)
	})
	// Test cases taken from testnet transactions of dApp 3MwcM6Zj2VK5rX1AQ2Fd4R5Tj2dZXT5SNcL,
	// for example, "Dbc24jecws75zaMpyHkvtd3jJh95HWnkELYX82KNSCUB" at height 4338375.
	t.Run("testnet_negative_and_out_of_range_indices", func(t *testing.T) {
		b64 := func(t *testing.T, s string) rideByteVector {
			b, err := base64.StdEncoding.DecodeString(s)
			require.NoError(t, err)
			return b
		}
		proofs := rideList{
			b64(t, "TVqVhNmF6PtEAVqK/6m3bx/xb2XmHfcVbY6BWeFEiXg="),
			b64(t, "h+0Yo3iGz8KrVUxtI7siG5FzwkIr6wk/C7fKcV40FWU="),
		}
		leaf := b64(t, "0QPPteSZxWaQR4dTOvvexW+VSS1n/ADiwNAWG6mWU/E=")
		for _, tc := range []struct {
			index int64
			root  string
		}{
			{0, "WmR9qvKqM42W0Gk+uB5W82xx+KZ9gpO0ZWB+drHZYp4="},
			{1, "NHI3FtOvOtNbZbj/MDglKtls9PJg/V92twZjLUfCThM="},
			{-1, "NHI3FtOvOtNbZbj/MDglKtls9PJg/V92twZjLUfCThM="},
			{-2, "/N+08bGkRCSGmrSuXoosx5bBhF5zKvKJuyW0Hm4feBQ="},
			{-3, "2otz/0J2cy+mlGjKvZUHoEp9h5PwJOi/7AE0gj1SCWg="},
			{4, ""},
			{-4, ""},
			{math.MaxInt32 + 1, ""},
			{math.MinInt32 - 1, ""},
			{-1 << 40, ""},
		} {
			r, err := rebuildMerkleRoot(nil, proofs, leaf, rideInt(tc.index))
			if tc.root == "" {
				assert.Error(t, err, "index %d", tc.index)
				continue
			}
			require.NoError(t, err, "index %d", tc.index)
			assert.Equal(t, rideType(b64(t, tc.root)), r, "index %d", tc.index)
		}
	})
}

func TestBLS12Groth16Verify(t *testing.T) {
	t.SkipNow()
}

func TestBN256Groth16Verify(t *testing.T) {
	t.SkipNow()
}

func TestECRecover(t *testing.T) {
	te := NewMockEnvironment(t)
	t.Run("Positive", func(t *testing.T) {
		const (
			msg = "da74793f1299abeb213430596f281261355e29af0fdf5d359fe23cd9aca824c8"
			sig = "a57deea68952929239bd764d1f6966ea982af65fa6305f3bb71819a0376bd0ff42887b4496780434bd954af05f2b24ab54f10d63ba11e3ce0a2c73c6e25a77cd1c" //nolint:lll
			pub = "0x0c9af283046995d88527c7acc82dc7f7e5a29a3119d68b8903789541348e008f4d0b8d7d8047c23818ec2063f6299ba469f79245d07d78f2b55f500f5d953e4f" //nolint:lll
		)
		msgBytes, err := hex.DecodeString(msg)
		require.NoError(t, err)
		sigBytes, err := hex.DecodeString(sig)
		require.NoError(t, err)

		res, err := ecRecover(te, rideByteVector(msgBytes), rideByteVector(sigBytes))
		require.NoError(t, err)
		pkBytes, ok := res.(rideByteVector)
		require.True(t, ok)
		pk, err := proto.NewEthereumPublicKeyFromBytes(pkBytes)
		require.NoError(t, err)
		assert.Equal(t, pk.String(), pub)
	})
	t.Run("Negative", func(t *testing.T) {
		tests := []struct {
			msg string
			sig string
			err string
		}{
			{
				msg: "da74793f1299abeb213430596f281261355e29af0fdf5d359fe23cd9aca824c8",
				sig: "a57deea68952929239bd764d1f6966ea982af65fa6305f3bb71819a0376bd0ff42887b",
				err: "ecRecover: invalid signature size 35, expected 65 bytes",
			},
			{
				msg: "da74793f1299abeb213430596f281261355e29af0fdf5d359fe23cd9aca824",
				sig: "a57deea68952929239bd764d1f6966ea982af65fa6305f3bb71819a0376bd0ff42887b4496780434bd954af05f2b24ab54f10d63ba11e3ce0a2c73c6e25a77cd1c", //nolint:lll
				err: "ecRecover: invalid message digest size 31, expected 32 bytes",
			},
			{
				msg: "da74793f1299abeb213430596f281261355e29af0fdf5d359fe23cd9aca824c8",
				sig: "a57deea68952929239bd764d1f6966ea982af65fa6305f3bb71819a0376bd0ff42887b4496780434bd954af05f2b24ab54f10d63ba11e3ce0a2c73c6e25a77cd1e", //nolint:lll
				err: "ecRecover: invalid signature (v=30 is not 27 or 28)",
			},
		}
		for i, tc := range tests {
			t.Run(fmt.Sprintf("%d", i+1), func(t *testing.T) {
				msgBytes, err := hex.DecodeString(tc.msg)
				require.NoError(t, err)
				sigBytes, err := hex.DecodeString(tc.sig)
				require.NoError(t, err)
				_, rErr := ecRecover(te, rideByteVector(msgBytes), rideByteVector(sigBytes))
				assert.EqualError(t, rErr, tc.err)
			})
		}
	})
	t.Run("InvalidArgumentTypes", func(t *testing.T) {
		tests := []struct {
			msg rideType
			sig rideType
			err string
		}{
			{
				msg: rideUnit{},
				sig: rideByteVector{},
				err: "ecRecover: argument 1 is not of type 'ByteVector' but 'Unit'",
			},
			{
				msg: rideString(""),
				sig: rideByteVector{},
				err: "ecRecover: argument 1 is not of type 'ByteVector' but 'String'",
			},
			{
				msg: rideByteVector{},
				sig: rideUnit{},
				err: "ecRecover: argument 2 is not of type 'ByteVector' but 'Unit'",
			},
			{
				msg: rideByteVector{},
				sig: rideString(""),
				err: "ecRecover: argument 2 is not of type 'ByteVector' but 'String'",
			},
		}
		for i, tc := range tests {
			t.Run(fmt.Sprintf("%d", i+1), func(t *testing.T) {
				_, rErr := ecRecover(te, tc.msg, tc.sig)
				assert.EqualError(t, rErr, tc.err)
			})
		}
	})
}

func TestAddressFromPublicKeyStrict(t *testing.T) {
	te := NewMockEnvironment(t)
	te.EXPECT().scheme().Return(byte('T')).Maybe()
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideByteVector(guessBytesFromString(t, "qhZIsJQ2+At/RHmPBsLuG3sMSZJfQTDhJOgzPtisRUg="))}, false, rideAddress(proto.MustAddressFromString("3Mp5JgVSHA9iziujC9Kmnf2rCN5SYFE97yC"))},
		{[]rideType{rideByteVector(guessBytesFromString(t, "0QoVC6mlNRJUgeAXoJwqxqGrQ/xD96uPDURjUQZnLdfeT3dcBrcwSDhiy8Q3GmRtht93s4FVk6hGtycqzgCMQg=="))}, false, rideAddress(proto.MustAddressFromString("3N2sMJ78BuYwoLHreuwjbk6dZgsnudxecBR"))},
		{[]rideType{rideByteVector(guessBytesFromString(t, "yv6+vt6tvu/K/r6+3q2+78r+vr7erb7vyv6+vt6tvu8A/w=="))}, true, nil},
		{[]rideType{rideByteVector(guessBytesFromString(t, "yv6+vt6tvu/K/r6+3q2+78r+vr7erb7vyv6+vt6tvu/K/r6+3q2+78r+vr7erb7vyv6+vt6tvu/K/r6+3q2+7/8="))}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{}, true, nil},
		{[]rideType{rideString("x")}, true, nil},
	} {
		r, err := addressFromPublicKeyStrict(te, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			a, ok := r.(rideAddress)
			assert.True(t, ok)
			assert.Equal(t, test.r, a)
		}
	}
}

func TestHashScriptAtAddress(t *testing.T) {
	r1 := proto.NewRecipientFromAddress(proto.MustAddressFromString("3Mp5JgVSHA9iziujC9Kmnf2rCN5SYFE97yC"))
	r2 := proto.NewRecipientFromAlias(*proto.NewAlias('T', "test"))
	r3 := proto.NewRecipientFromAddress(proto.MustAddressFromString("3N2sMJ78BuYwoLHreuwjbk6dZgsnudxecBR"))
	r4 := proto.NewRecipientFromAlias(*proto.NewAlias('T', "empty"))
	r5 := proto.NewRecipientFromAddress(proto.MustAddressFromString("3Myqjf1D44wR8Vko4Tr5CwSzRNo2Vg9S7u7"))
	s1 := []byte("fake script bytes 1")
	d1, err := crypto.FastHash(s1)
	require.NoError(t, err)
	s2 := []byte("fake script bytes 2")
	d2, err := crypto.FastHash(s2)
	require.NoError(t, err)
	ss := types.NewMockSmartState(t)
	ss.EXPECT().NewestScriptBytesByAccount(mock.Anything).RunAndReturn(
		func(recipient proto.Recipient) (proto.Script, error) {
			switch {
			case recipient.Eq(r1):
				return s1, nil
			case recipient.Eq(r2):
				return s2, nil
			case recipient.Eq(r3), recipient.Eq(r4):
				return nil, errors.Wrap(keyvalue.ErrNotFound, "blah-blah")
			default:
				return nil, errors.New("other error")
			}
		}).Maybe()
	te := NewMockEnvironment(t)
	te.EXPECT().scheme().Return(byte('T')).Maybe()
	te.EXPECT().state().Return(ss).Maybe()
	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{recipientToObject(r1)}, false, rideByteVector(d1[:])},
		{[]rideType{recipientToObject(r2)}, false, rideByteVector(d2[:])},
		{[]rideType{recipientToObject(r3)}, false, rideUnit{}},
		{[]rideType{recipientToObject(r4)}, false, rideUnit{}},
		{[]rideType{recipientToObject(r5)}, true, nil},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{}, true, nil},
		{[]rideType{rideString("x")}, true, nil},
	} {
		r, err := hashScriptAtAddress(te, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			switch rr := r.(type) {
			case rideByteVector:
				assert.Equal(t, test.r, rr)
			case rideUnit:
				assert.Equal(t, test.r, rr)
			default:
				assert.Fail(t, "unexpected result type")
			}
		}
	}
}

func TestCalculateDelay(t *testing.T) {
	addr := proto.WavesAddress(bytes.Repeat([]byte{0x01}, 26))
	vrf := crypto.MustDigestFromBase58("5AFgQTfL1GhVUZr64N6tkmF8usX9QZsPcJbZmsX32VgK")
	te := NewMockEnvironment(t)
	te.EXPECT().block().Return(rideBlockInfoV7{baseTarget: 142244892, vrf: rideByteVector(vrf.Bytes())}).Maybe()

	for _, test := range []struct {
		args []rideType
		fail bool
		r    rideType
	}{
		{[]rideType{rideAddressLike([]byte{}), rideInt(1)}, false, rideInt(1418883)},
		{[]rideType{rideAddress(addr), rideInt(math.MaxInt32)}, false, rideInt(70064)},
		{[]rideType{rideAddress(addr), rideInt(math.MaxInt32 * 100_000)}, false, rideInt(1)},
		{[]rideType{rideAddress(addr), rideInt(math.MaxInt32 * 200_000)}, false, rideInt(0)},
		{[]rideType{rideUnit{}}, true, nil},
		{[]rideType{}, true, nil},
		{[]rideType{rideString("x")}, true, nil},
	} {
		r, err := calculateDelay(te, test.args...)
		if test.fail {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.r, r)
		}
	}
}

func TestGroth16VerifyInvalidArguments(t *testing.T) {
	te := NewMockEnvironment(t)
	large := rideByteVector(make([]byte, 1000))
	for i, tc := range []struct {
		args []rideType
		err  string
	}{
		{[]rideType{},
			"0 is invalid number of arguments, expected 3"},
		{[]rideType{rideByteVector{}},
			"1 is invalid number of arguments, expected 3"},
		{[]rideType{rideByteVector{}, rideByteVector{}},
			"2 is invalid number of arguments, expected 3"},
		{[]rideType{rideByteVector{}, rideByteVector{}, rideByteVector{}, rideByteVector{}},
			"4 is invalid number of arguments, expected 3"},
		{[]rideType{rideUnit{}, rideByteVector{}, rideByteVector{}},
			"unexpected argument type 'Unit'"},
		{[]rideType{rideByteVector{}, rideUnit{}, rideByteVector{}},
			"unexpected argument type 'Unit'"},
		{[]rideType{rideByteVector{}, rideByteVector{}, rideUnit{}},
			"unexpected argument type 'Unit'"},
		{[]rideType{rideByteVector{}, rideByteVector{}, large},
			"invalid inputs size 1000 bytes, must be not greater than 512 bytes"},
	} {
		t.Run(fmt.Sprintf("%d", i+1), func(t *testing.T) {
			_, err := bls12Groth16Verify(te, tc.args...)
			assert.ErrorContains(t, err, tc.err)
			_, err = bn256Groth16Verify(te, tc.args...)
			assert.ErrorContains(t, err, tc.err)
		})
	}
}

func TestSecP256VerifyNative(t *testing.T) {
	mustBase64ToRideByteVector := func(t *testing.T, s string) rideByteVector {
		b, err := base64.StdEncoding.DecodeString(s)
		require.NoError(t, err)
		return b
	}
	// Valid arguments taken from Scala implementation:
	// msg: lang/tests/src/test/resources/com/wavesplatform/lang/qe-report.bin
	// sig: lang/tests/src/test/resources/com/wavesplatform/lang/qe-report.sig.bin
	// Valid Public Key taken from TDX certificate chain: ../crypto/testdata/tdx-cert-chain.pem
	validArgs := struct{ msg, sig, pk string }{
		msg: "AgIZGwP/AAYAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAFQAAAAAAAADnAAAAAAAAALeumraedvd5" +
			"Slaw2xkVKB1DXUiMkdQG7TOnk5yvhzD4AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAADcnip8b5SPF0dONKf8Q+0DD" +
			"3wVY/G6vd9jQMguDlSoxQAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" +
			"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAIABwAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" +
			"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAADQ0PMxCMjQs6H9Ericuy2oMAj6fPa7h5C7H86EurUIgwAAAAAAAAAAAAAAAAA" +
			"AAAAAAAAAAAAAAAAAAAAAAAAA",
		sig: "90ctulEo2RFhfKMLLgT9WHnx+TnmytOCWNSNwEWsVTjkEhNEMU0lyOtP2XESdwTFUAlRJwryIkWjYZR53H4FyQ==",
		pk:  "KdU/1vG5aM0TC1WRHYmV8ByD6oabSRj7vHVvqIWYn0h60Ihc/FT/NvVgBTMG8rnVnEF+AeojruMo22LjhGDo7A==",
	}
	digest42 := rideByteVector(crypto.Digest{42}.Bytes())
	tests := []struct {
		args  []rideType
		err   string
		valid bool
	}{
		{args: []rideType{}, valid: false, err: "secP256Verify: 0 is invalid number of arguments, expected 3"},
		{
			args:  []rideType{rideByteVector{}, rideByteVector{}},
			valid: false,
			err:   "secP256Verify: 2 is invalid number of arguments, expected 3",
		},
		{
			args:  []rideType{rideByteVector{}, rideByteVector{}, rideByteVector{}, rideByteVector{}},
			valid: false,
			err:   "secP256Verify: 4 is invalid number of arguments, expected 3",
		},
		{
			args:  []rideType{rideByteVector{}, nil, rideByteVector{}},
			valid: false,
			err:   "secP256Verify: argument 2 is empty",
		},
		{
			args:  []rideType{rideUnit{}, rideByteVector{}, rideByteVector{}},
			valid: false,
			err:   "secP256Verify: unexpected type 'Unit' of first argument",
		},
		{
			args:  []rideType{rideByteVector{}, rideUnit{}, rideByteVector{}},
			valid: false,
			err:   "secP256Verify: unexpected type 'Unit' of second argument",
		},
		{
			args:  []rideType{rideByteVector{}, rideUnit{}, rideByteVector{}},
			valid: false,
			err:   "secP256Verify: unexpected type 'Unit' of second argument",
		},
		{
			args:  []rideType{rideUnit{}, digest42, digest42},
			valid: false,
			err:   "secP256Verify: unexpected type 'Unit' of first argument",
		},
		{
			args:  []rideType{digest42, rideUnit{}, digest42},
			valid: false,
			err:   "secP256Verify: unexpected type 'Unit' of second argument",
		},
		{
			args:  []rideType{digest42, digest42, rideUnit{}},
			valid: false,
			err:   "secP256Verify: unexpected type 'Unit' of third argument",
		},
		{
			args: []rideType{
				digest42, // Message size is not checked, but the message itself is not valid.
				mustBase64ToRideByteVector(t, validArgs.sig),
				mustBase64ToRideByteVector(t, validArgs.pk),
			},
			valid: false,
		},
		{
			args: []rideType{
				mustBase64ToRideByteVector(t, validArgs.msg),
				digest42, // Invalid signature size.
				mustBase64ToRideByteVector(t, validArgs.pk),
			},
			valid: false,
			err: "secP256Verify: failed to parse ECDSA signature: invalid signature size, " +
				"expected 64-byte P1363 signature (r||s)",
		},
		{
			args: []rideType{
				mustBase64ToRideByteVector(t, validArgs.msg),
				mustBase64ToRideByteVector(t, validArgs.sig),
				digest42, // Invalid public key size.
			},
			valid: false,
			err: "secP256Verify: failed to verify P-256 signature: invalid public key size, " +
				"expected 64-byte raw format (X||Y)",
		},
		{
			args: []rideType{ // Fully valid arguments.
				mustBase64ToRideByteVector(t, validArgs.msg),
				mustBase64ToRideByteVector(t, validArgs.sig),
				mustBase64ToRideByteVector(t, validArgs.pk),
			},
			valid: true,
		},
	}
	for i, tc := range tests {
		t.Run(fmt.Sprintf("%d", i+1), func(t *testing.T) {
			r, err := secP256Verify(nil, tc.args...)
			if tc.err != "" {
				assert.EqualError(t, err, tc.err)
				assert.Nil(t, r)
			} else {
				res, ok := r.(rideBoolean)
				require.True(t, ok)
				assert.Equal(t, tc.valid, bool(res))
			}
		})
	}
}

func TestSecP256VerifyRide(t *testing.T) {
	doTest := func(t *testing.T, expRes bool, msg, sig, pk string, ee string) {
		const (
			complexityLimit    = 600
			expectedComplexity = 43
			scriptTmpl         = `
			{-# STDLIB_VERSION 9 #-}
			{-# CONTENT_TYPE EXPRESSION #-}
			{-# SCRIPT_TYPE ACCOUNT #-}
			p256Verify(base64'%s', base64'%s', base64'%s')`
		)
		tree, errs := ridec.CompileToTree(fmt.Sprintf(scriptTmpl, msg, sig, pk))
		require.NoError(t, stderrs.Join(errs...))
		require.Equal(t, ast.LibV9, tree.LibVersion)
		env := newTestEnv(t).withProtobufTx().withLibVersion(tree.LibVersion).
			withComplexityLimit(complexityLimit).withRideV6Activated().toEnv()
		res, err := CallVerifier(env, tree)
		if ee != "" {
			require.ErrorContains(t, err, ee)
			return
		}
		require.NoError(t, err)
		assert.Equal(t, expectedComplexity, env.complexityCalculator().complexity())
		assert.Equal(t, expRes, res.Result())
	}
	// Valid arguments taken from Scala implementation:
	// msg: lang/tests/src/test/resources/com/wavesplatform/lang/qe-report.bin
	// sig: lang/tests/src/test/resources/com/wavesplatform/lang/qe-report.sig.bin
	// Valid Public Key taken from TDX certificate chain: ../crypto/testdata/tdx-cert-chain.pem
	validArgs := struct{ pk, sig, msg string }{
		pk:  "KdU/1vG5aM0TC1WRHYmV8ByD6oabSRj7vHVvqIWYn0h60Ihc/FT/NvVgBTMG8rnVnEF+AeojruMo22LjhGDo7A==",
		sig: "90ctulEo2RFhfKMLLgT9WHnx+TnmytOCWNSNwEWsVTjkEhNEMU0lyOtP2XESdwTFUAlRJwryIkWjYZR53H4FyQ==",
		msg: "AgIZGwP/AAYAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAFQAAAAAAAADnAAAAAAAAALeumraedvd5" +
			"Slaw2xkVKB1DXUiMkdQG7TOnk5yvhzD4AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAADcnip8b5SPF0dONKf8Q+0DD" +
			"3wVY/G6vd9jQMguDlSoxQAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" +
			"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAIABwAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" +
			"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAADQ0PMxCMjQs6H9Ericuy2oMAj6fPa7h5C7H86EurUIgwAAAAAAAAAAAAAAAAA" +
			"AAAAAAAAAAAAAAAAAAAAAAAAA",
	}
	digest42 := crypto.Digest{42}.Hex()
	t.Run("valid-arguments", func(t *testing.T) {
		doTest(t, true, validArgs.msg, validArgs.sig, validArgs.pk, "")
	})
	t.Run("invalid-msg", func(t *testing.T) {
		doTest(t, false, digest42, validArgs.sig, validArgs.pk, "")
	})
	t.Run("invalid-sig", func(t *testing.T) {
		doTest(t, false, validArgs.msg, digest42, validArgs.pk,
			"invalid signature size, expected 64-byte P1363 signature (r||s)")
	})
	t.Run("invalid-pk", func(t *testing.T) {
		doTest(t, false, validArgs.msg, validArgs.sig, digest42,
			"invalid public key size, expected 64-byte raw format (X||Y)")
	})
}

func TestValidateTDXCertificateChainNative(t *testing.T) {
	validChain := loadCertificates(t, "../crypto/testdata/tdx-cert-chain.pem")
	validCertificates := toRideByteVectorList(t, validChain)
	pk := extractPublicKeyBytesFromCertificate(t, validChain[0])
	invalidCertificates := toRideByteVectorList(t,
		loadCertificates(t, "../crypto/testdata/tdx-cert-chain-revoked.pem"))
	validCRLs := toRideByteVectorList(t, loadRevocations(t))
	validTS := rideInt(1770106534615)
	invalidTS := rideInt(1628576534615)
	for i, test := range []struct {
		name string
		args []rideType
		res  rideType
		err  string
	}{
		{
			"Valid Arguments",
			[]rideType{validCertificates, validCRLs, validTS},
			pk, "",
		},
		{
			"Invalid Certificates",
			[]rideType{invalidCertificates, validCRLs, validTS},
			rideUnit{},
			"validateCertChain: certificate 617541246249385134247112490868883435491767640079 is revoked",
		},
		{
			"Invalid Timestamp",
			[]rideType{validCertificates, validCRLs, invalidTS},
			rideUnit{},
			"validateCertChain: failed to verify certificate chain: x509: certificate has expired or is not yet valid",
		},
	} {
		t.Run(fmt.Sprintf("#%d: %s", i+1, test.name), func(t *testing.T) {
			r, err := validateCertChain(nil, test.args...)
			if test.err != "" {
				assert.ErrorContains(t, err, test.err)
			} else {
				require.NoError(t, err)
				res, ok := r.(rideByteVector)
				require.True(t, ok)
				assert.Equal(t, test.res, res)
			}
		})
	}
}

func TestValidateTDXCertificateChainRide(t *testing.T) {
	const template = `
			{-# STDLIB_VERSION 9 #-}
			{-# CONTENT_TYPE EXPRESSION #-}
			{-# SCRIPT_TYPE ACCOUNT #-}
			let cert = validateCertificateChain([base64'%s', base64'%s', base64'%s'], [base64'%s', base64'%s'], %d)
			cert == base64'%s'`
	const complexityLimit = 600
	const expectedComplexity = 49

	validChain := loadCertificates(t, "../crypto/testdata/tdx-cert-chain.pem")
	pk := extractPublicKeyBytesFromCertificate(t, validChain[0])
	invalidChain := loadCertificates(t, "../crypto/testdata/tdx-cert-chain-revoked.pem")
	validCRLs := loadRevocations(t)
	validTS := rideInt(1770106534615)
	invalidTS := rideInt(1628576534615)

	for i, test := range []struct {
		name         string
		certificates []string
		revocations  []string
		ts           int
		res          bool
		err          string
	}{
		{
			"Valid Arguments",
			[]string{validChain[0], validChain[1], validChain[2]},
			[]string{validCRLs[0], validCRLs[1]},
			int(validTS),
			true,
			"",
		},
		{
			"Invalid Certificates",
			[]string{invalidChain[0], invalidChain[1], invalidChain[2]},
			[]string{validCRLs[0], validCRLs[1]},
			int(validTS),
			false,
			"validateCertChain: certificate 617541246249385134247112490868883435491767640079 is revoked",
		},
		{
			"Invalid Timestamp",
			[]string{validChain[0], validChain[1], validChain[2]},
			[]string{validCRLs[0], validCRLs[1]},
			int(invalidTS),
			false,
			"validateCertChain: failed to verify certificate chain: x509: certificate has expired or is not yet valid",
		},
	} {
		t.Run(fmt.Sprintf("#%d: %s", i+1, test.name), func(t *testing.T) {
			script := fmt.Sprintf(template,
				test.certificates[0],
				test.certificates[1],
				test.certificates[2],
				test.revocations[0],
				test.revocations[1],
				int64(test.ts),
				base64.StdEncoding.EncodeToString(pk),
			)
			tree, errs := ridec.CompileToTree(script)
			require.NoError(t, stderrs.Join(errs...))
			require.Equal(t, ast.LibV9, tree.LibVersion)
			env := newTestEnv(t).withProtobufTx().withLibVersion(tree.LibVersion).
				withComplexityLimit(complexityLimit).withRideV6Activated().toEnv()
			res, err := CallVerifier(env, tree)
			if test.err != "" {
				require.ErrorContains(t, err, test.err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, expectedComplexity, env.complexityCalculator().complexity())
			assert.Equal(t, test.res, res.Result())
		})
	}
}

// sgxTimestamp is the reference timestamp of the Intel SGX fixtures taken from Scala SgxCertificateSmokeTest.
const sgxTimestamp = rideInt(1769499118300)

func readSGXFixture(t testing.TB, name string) []byte {
	d, err := os.ReadFile("../crypto/testdata/" + name)
	require.NoError(t, err)
	return d
}

func sgxFixtureList(t testing.TB, names ...string) rideList {
	r := make(rideList, len(names))
	for i, n := range names {
		r[i] = rideByteVector(readSGXFixture(t, n))
	}
	return r
}

// TestValidateSGXCertificateChainNative mirrors the cases of Scala SgxCertificateSmokeTest.
func TestValidateSGXCertificateChainNative(t *testing.T) {
	chain := sgxFixtureList(t, "sgx-cert.bin", "platform-cert.bin", "root-cert.bin")
	crls := sgxFixtureList(t, "IntelSGXRootCA.der", "pckcrl")
	pk := extractPublicKeyBytesFromCertificate(t, base64.StdEncoding.EncodeToString(readSGXFixture(t, "sgx-cert.bin")))
	replaced := func(l rideList, i int, v rideType) rideList {
		r := slices.Clone(l)
		r[i] = v
		return r
	}
	pckCRL := readSGXFixture(t, "pckcrl")
	pckCRL[len(pckCRL)-1] ^= 1
	staleCRLTS := rideInt(time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC).UnixMilli())

	t.Run("valid chain verifies QE report", func(t *testing.T) {
		r, err := validateCertChain(nil, chain, crls, sgxTimestamp)
		require.NoError(t, err)
		require.Equal(t, pk, r)
		ok, err := secP256Verify(nil,
			rideByteVector(readSGXFixture(t, "qe-report.bin")),
			rideByteVector(readSGXFixture(t, "qe-report.sig.bin")),
			r,
		)
		require.NoError(t, err)
		assert.Equal(t, rideBoolean(true), ok)
	})
	for _, test := range []struct {
		name  string
		certs rideList
		crls  rideList
		ts    rideInt
		err   string
	}{
		{"untrusted SGX intermediate as root", chain[:2], crls[1:], sgxTimestamp,
			"validateCertChain: certificate chain must end at the Intel SGX Root CA"},
		{"Intel SGX root without a leaf", chain[2:], rideList{}, sgxTimestamp,
			"validateCertChain: certificates chain must contain at least two certificates"},
		{"RSA-PSS certificate", replaced(chain, 0, rideByteVector(readSGXFixture(t, "rsa-pss-cert.der"))), crls,
			sgxTimestamp, "validateCertChain: certificate signatures must use ECDSA with SHA-256"},
		{"RSA CRL", chain, replaced(crls, 1, rideByteVector(readSGXFixture(t, "rsa-crl.der"))), sgxTimestamp,
			"validateCertChain: CRL signatures must use ECDSA with SHA-256"},
		{"malformed SGX certificate", replaced(chain, 0, rideByteVector{}), crls, sgxTimestamp,
			"validateCertChain: failed to parse certificate"},
		{"timestamp before validity period", chain, crls, 0,
			"validateCertChain: failed to verify certificate chain: x509: certificate has expired or is not yet valid"},
		{"timestamp after expiry", chain, crls, 2000000000000,
			"validateCertChain: failed to verify certificate chain: x509: certificate has expired or is not yet valid"},
		{"stale CRL", chain, crls, staleCRLTS, "validateCertChain: could not determine revocation status"},
		{"corrupted CRL", chain, replaced(crls, 1, rideByteVector(pckCRL)), sgxTimestamp,
			"validateCertChain: could not determine revocation status"},
		// Not in the Scala smoke test: Java PKIX needs a CRL of each certificate's own issuer.
		{"root CRL in place of PCK CRL", chain, replaced(crls, 1, crls[0]), sgxTimestamp,
			"validateCertChain: could not determine revocation status"},
		{"too many certificates", append(slices.Clone(chain), chain[2], chain[2], chain[2]),
			append(slices.Clone(crls), crls[0], crls[0], crls[0]), sgxTimestamp,
			"validateCertChain: certificates chain must not contain more than 5 certificates"},
		{"CRL count mismatch", chain, crls[:1], sgxTimestamp,
			"validateCertChain: CRL size must be one less than certificates chain size"},
	} {
		t.Run(test.name, func(t *testing.T) {
			r, err := validateCertChain(nil, test.certs, test.crls, test.ts)
			require.ErrorContains(t, err, test.err)
			assert.Nil(t, r)
		})
	}
}

func loadCertificates(t testing.TB, filename string) []string {
	f, err := os.Open(filename)
	require.NoError(t, err)
	defer func() {
		require.NoError(t, f.Close())
	}()
	d, err := io.ReadAll(f)
	require.NoError(t, err)
	r := make([]string, 0)
	for len(d) > 0 {
		var b *pem.Block
		b, d = pem.Decode(d)
		require.NotEmpty(t, b)
		require.Equal(t, "CERTIFICATE", b.Type)
		r = append(r, base64.StdEncoding.EncodeToString(b.Bytes))
	}
	return r
}

func loadRevocations(t testing.TB) []string {
	const filename = "../crypto/testdata/tdx-crl.pem"
	f, err := os.Open(filename)
	require.NoError(t, err)
	defer func() {
		require.NoError(t, f.Close())
	}()
	d, err := io.ReadAll(f)
	require.NoError(t, err)
	r := make([]string, 0)
	for len(d) > 0 {
		var b *pem.Block
		b, d = pem.Decode(d)
		require.NotEmpty(t, b)
		require.Equal(t, "X509 CRL", b.Type)
		r = append(r, base64.StdEncoding.EncodeToString(b.Bytes))
	}
	return r
}

func toRideByteVectorList(t testing.TB, strings []string) rideList {
	res := make(rideList, len(strings))
	for i, s := range strings {
		b, err := base64.StdEncoding.DecodeString(s)
		require.NoError(t, err)
		res[i] = rideByteVector(b)
	}
	return res
}

func extractPublicKeyBytesFromCertificate(t testing.TB, cert string) rideByteVector {
	b, err := base64.StdEncoding.DecodeString(cert)
	require.NoError(t, err)
	c, err := x509.ParseCertificate(b)
	require.NoError(t, err)
	pkb, err := crypto.CertificatePublicKeyToBytes(c)
	require.NoError(t, err)
	return pkb
}

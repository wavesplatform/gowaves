package state

import (
	"fmt"
	"math"

	"github.com/pkg/errors"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/errs"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/settings"
)

const (
	FeeUnit = 100000

	basicFeeInFeeUnits                  = 1
	exchangeFeeInFeeUnits               = 3
	invokeFeeInFeeUnits                 = 5
	scriptFeeInFeeUnits                 = 10
	CommitmentFeeInFeeUnits             = 100  // 0.1 Waves.
	oneWavesInFeeUnits                  = 1000 // 1 Waves.
	scriptExtraFeeInFeeUnits            = 4
	setScriptTransactionV6FeeInFeeUnits = 1
	// reducedFeeDivisor reduces the fee of NFT issue, and after BlockV5 activation of reissue and sponsorship.
	reducedFeeDivisor = 1000

	scriptExtraFee = scriptExtraFeeInFeeUnits * FeeUnit
)

var feeConstants = map[proto.TransactionType]uint64{
	proto.GenesisTransaction:            0, // Genesis transaction is free.
	proto.PaymentTransaction:            basicFeeInFeeUnits,
	proto.TransferTransaction:           basicFeeInFeeUnits,
	proto.IssueTransaction:              oneWavesInFeeUnits,
	proto.ReissueTransaction:            oneWavesInFeeUnits,
	proto.BurnTransaction:               basicFeeInFeeUnits,
	proto.ExchangeTransaction:           exchangeFeeInFeeUnits,
	proto.MassTransferTransaction:       basicFeeInFeeUnits,
	proto.LeaseTransaction:              basicFeeInFeeUnits,
	proto.LeaseCancelTransaction:        basicFeeInFeeUnits,
	proto.CreateAliasTransaction:        basicFeeInFeeUnits,
	proto.DataTransaction:               basicFeeInFeeUnits,
	proto.SetScriptTransaction:          scriptFeeInFeeUnits,
	proto.SponsorshipTransaction:        oneWavesInFeeUnits,
	proto.SetAssetScriptTransaction:     oneWavesInFeeUnits - scriptExtraFeeInFeeUnits,
	proto.InvokeScriptTransaction:       invokeFeeInFeeUnits,
	proto.UpdateAssetInfoTransaction:    basicFeeInFeeUnits,
	proto.EthereumMetamaskTransaction:   0, // Special case, should be handled with corresponding EthTxKind.
	proto.InvokeExpressionTransaction:   invokeFeeInFeeUnits,
	proto.CommitToGenerationTransaction: CommitmentFeeInFeeUnits,
}

type feeValidationParams struct {
	stor             *blockchainEntitiesStorage
	settings         *settings.BlockchainSettings
	txAssets         *txAssets
	rideV5Activated  bool
	rideV10Activated bool
}

type assetParams struct {
	quantity   int64
	decimals   int32
	reissuable bool
}

func isNFT(features featuresState, params assetParams) (bool, error) {
	nftAsset := params.quantity == 1 && params.decimals == 0 && !params.reissuable
	if !nftAsset {
		return false, nil
	}
	nftActivated, err := features.newestIsActivated(int16(settings.ReducedNFTFee))
	if err != nil {
		return false, err
	}
	return nftActivated, nil
}

func isSmartAssetsFree(tx proto.Transaction, rideV5Activated bool) (bool, error) {
	if !rideV5Activated {
		return false, nil
	}
	switch tx.GetTypeInfo().Type {
	case proto.InvokeScriptTransaction:
		return true, nil
	case proto.EthereumMetamaskTransaction:
		ethTx, ok := tx.(*proto.EthereumTransaction)
		if !ok {
			return false, errors.New("failed to convert interface to EthereumTransaction")
		}
		if _, okKind := ethTx.TxKind.(*proto.EthereumInvokeScriptTxKind); okKind {
			return true, nil
		}
		return false, nil
	case proto.InvokeExpressionTransaction:
		// TODO: Implement the case after this tx type supported.
		return false, nil
	case proto.GenesisTransaction, proto.PaymentTransaction, proto.IssueTransaction, proto.TransferTransaction,
		proto.ReissueTransaction, proto.BurnTransaction, proto.ExchangeTransaction, proto.LeaseTransaction,
		proto.LeaseCancelTransaction, proto.CreateAliasTransaction, proto.MassTransferTransaction,
		proto.DataTransaction, proto.SetScriptTransaction, proto.SponsorshipTransaction,
		proto.SetAssetScriptTransaction, proto.UpdateAssetInfoTransaction, proto.CommitToGenerationTransaction:
		return false, nil
	default:
		return false, fmt.Errorf("unexpected transaction type %T", tx)
	}
}

// minFeeInUnits returns minimal fee in units and error.
// It is the fee of the transaction type plus the fee for the size of transaction proofs after Ride V10 activation.
func minFeeInUnits(params *feeValidationParams, tx proto.Transaction) (uint64, error) {
	typeFee, err := typeFeeInUnits(params, tx)
	if err != nil {
		return 0, err
	}
	proofFee, err := proofFeeInUnits(tx, params.rideV10Activated)
	if err != nil {
		return 0, err
	}
	return typeFee + proofFee, nil
}

// proofFeeInUnits returns the additional fee in units for the transaction proofs. After Ride V10 activation, if the
// total size of the transaction proofs exceeds the size of 8 legacy 64-byte proofs (512 bytes), (total - 1) / 1024
// units are charged, i.e. one unit for each started KiB of proofs beyond the first one. Transactions without proofs
// are not charged. It mirrors Scala FeeValidation.proofFeeUnits.
func proofFeeInUnits(tx proto.Transaction, rideV10Activated bool) (uint64, error) {
	if !rideV10Activated {
		return 0, nil
	}
	proofs, ok, err := transactionProofs(tx)
	if err != nil {
		return 0, err
	}
	if !ok || proofs == nil {
		return 0, nil
	}
	total := 0
	for _, p := range proofs.Proofs {
		total += len(p)
	}
	const freeProofsSize = proto.MaxProofsCount * proto.LegacyMaxProofSize
	if total <= freeProofsSize {
		return 0, nil
	}
	return uint64((total - 1) / proto.KiB), nil
}

// typeFeeInUnits returns minimal fee in units for the transaction type, without the fee for the proofs.
func typeFeeInUnits(params *feeValidationParams, tx proto.Transaction) (uint64, error) {
	txType := tx.GetTypeInfo().Type
	baseFee, ok := feeConstants[txType]
	if !ok {
		return 0, errors.Errorf("bad tx type (%v)", txType)
	}
	fee := baseFee
	switch txType {
	case proto.IssueTransaction:
		return issueFeeInUnits(params, tx, baseFee)
	case proto.MassTransferTransaction:
		mtx, ok := tx.(*proto.MassTransferWithProofs)
		if !ok {
			return 0, errors.New("failed to convert interface to MassTransfer transaction")
		}
		fee += uint64((len(mtx.Transfers) + 1) / 2)
	case proto.DataTransaction:
		dataFee, err := dataFeeInUnits(params, tx)
		if err != nil {
			return 0, err
		}
		fee += dataFee
	case proto.ReissueTransaction, proto.SponsorshipTransaction:
		blockV5Activated, err := params.stor.features.newestIsActivated(int16(settings.BlockV5))
		if err != nil {
			return 0, err
		}
		if blockV5Activated {
			return fee / reducedFeeDivisor, nil
		}
	case proto.SetScriptTransaction:
		var err error
		fee, err = setScriptFeeInUnits(params, tx, baseFee)
		if err != nil {
			return 0, err
		}
	case proto.EthereumMetamaskTransaction:
		var err error
		fee, err = ethereumFeeInUnits(tx)
		if err != nil {
			return 0, err
		}
	case proto.GenesisTransaction, proto.PaymentTransaction, proto.TransferTransaction, proto.BurnTransaction,
		proto.ExchangeTransaction, proto.LeaseTransaction, proto.LeaseCancelTransaction, proto.CreateAliasTransaction,
		proto.SetAssetScriptTransaction, proto.InvokeScriptTransaction, proto.UpdateAssetInfoTransaction,
		proto.CommitToGenerationTransaction, proto.InvokeExpressionTransaction:
		// Do nothing, for other tx types fee is baseFee.
	default:
		return 0, fmt.Errorf("unexpected transaction type %T", tx)
	}
	if fee == 0 && txType != proto.GenesisTransaction {
		return 0, errors.Errorf("zero fee allowed only for genesis transaction, but not for tx with type (%d)", txType)
	}
	return fee, nil
}

// issueFeeInUnits returns the fee in units of an issue transaction, which is reduced for NFT.
func issueFeeInUnits(params *feeValidationParams, tx proto.Transaction, baseFee uint64) (uint64, error) {
	var ap assetParams
	switch itx := tx.(type) {
	case *proto.IssueWithSig:
		if itx.Quantity > math.MaxInt64 {
			return 0, errors.New("quantity is too big")
		}
		ap = assetParams{int64(itx.Quantity), int32(itx.Decimals), itx.Reissuable}
	case *proto.IssueWithProofs:
		if itx.Quantity > math.MaxInt64 {
			return 0, errors.New("quantity is too big")
		}
		ap = assetParams{int64(itx.Quantity), int32(itx.Decimals), itx.Reissuable}
	default:
		return 0, errors.New("failed to convert interface to Issue transaction")
	}
	nft, err := isNFT(params.stor.features, ap)
	if err != nil {
		return 0, err
	}
	if nft {
		return baseFee / reducedFeeDivisor, nil
	}
	return baseFee, nil
}

// dataFeeInUnits returns the additional fee in units for the payload of a data transaction.
func dataFeeInUnits(params *feeValidationParams, tx proto.Transaction) (uint64, error) {
	dtx, ok := tx.(*proto.DataWithProofs)
	if !ok {
		return 0, errors.New("failed to convert interface to DataTransaction")
	}
	smartAccountsActive, err := params.stor.features.newestIsActivated(int16(settings.SmartAccounts))
	if err != nil {
		return 0, err
	}
	isRideV6Activated, err := params.stor.features.newestIsActivated(int16(settings.RideV6))
	if err != nil {
		return 0, err
	}
	var (
		scheme         = params.settings.AddressSchemeCharacter
		dtxBytesForFee int
	)
	switch {
	case isRideV6Activated:
		dtxBytesForFee = dtx.Entries.PayloadSize()
	case proto.IsProtobufTx(tx):
		dtxBytesForFee = dtx.ProtoPayloadSize()
	case smartAccountsActive:
		dtxBytes, mErr := proto.MarshalTxBody(scheme, dtx)
		if mErr != nil {
			return 0, mErr
		}
		dtxBytesForFee = len(dtxBytes)
	default:
		dtxBytes, mErr := dtx.MarshalBinary(scheme)
		if mErr != nil {
			return 0, mErr
		}
		dtxBytesForFee = len(dtxBytes)
	}
	if dtxBytesForFee < 0 {
		panic(fmt.Sprintf("BUG, CREATE REPORT: dataTx bytes size (%d) must not be lower than zero", dtxBytesForFee))
	}
	return uint64((dtxBytesForFee - 1) / proto.KiB), nil
}

// setScriptFeeInUnits returns the fee in units of a set script transaction, which depends on the script size
// after Ride V6 activation.
func setScriptFeeInUnits(params *feeValidationParams, tx proto.Transaction, baseFee uint64) (uint64, error) {
	isRideV6Activated, err := params.stor.features.newestIsActivated(int16(settings.RideV6))
	if err != nil {
		return 0, err
	}
	if !isRideV6Activated {
		return baseFee, nil
	}
	stx, ok := tx.(*proto.SetScriptWithProofs)
	if !ok {
		return 0, errors.New("failed to convert interface to SetScriptTransaction")
	}
	stxBytesForFee := len(stx.Script)
	return setScriptTransactionV6FeeInFeeUnits + uint64((stxBytesForFee-1)/proto.KiB), nil
}

// ethereumFeeInUnits returns the fee in units of an Ethereum transaction, which depends on its kind.
func ethereumFeeInUnits(tx proto.Transaction) (uint64, error) {
	ethTx, ok := tx.(*proto.EthereumTransaction)
	if !ok {
		return 0, errors.New("failed to convert interface to EthereumTransaction")
	}
	switch kind := ethTx.TxKind.(type) {
	case *proto.EthereumTransferWavesTxKind, *proto.EthereumTransferAssetsErc20TxKind:
		return feeConstants[proto.TransferTransaction], nil
	case *proto.EthereumInvokeScriptTxKind:
		return feeConstants[proto.InvokeScriptTransaction], nil
	default:
		return 0, errors.Errorf("unknown ethereum tx kind (%T)", kind)
	}
}

type txCosts struct {
	smartAssets      uint64
	smartAssetsFee   uint64
	smartAccounts    uint64
	smartAccountsFee uint64
	total            uint64
}

func newTxCosts(smartAssets, smartAccounts uint64, isSmartAssetsFree, isSmartAccountFree bool) *txCosts {
	smartAssetsFee := smartAssets * scriptExtraFee
	smartAccountsFee := smartAccounts * scriptExtraFee
	if isSmartAssetsFree {
		smartAssetsFee = 0
	}
	if isSmartAccountFree {
		smartAccountsFee = 0
	}
	return &txCosts{
		smartAssets:      smartAssets,
		smartAssetsFee:   smartAssetsFee,
		smartAccounts:    smartAccounts,
		smartAccountsFee: smartAccountsFee,
		total:            smartAssetsFee + smartAccountsFee,
	}
}

// toString is mostly added for integration tests compatibility with Scala.
func (tc *txCosts) toString() string {
	if tc.smartAccounts == 0 && tc.smartAssets == 0 {
		return ""
	}
	str := "State check failed. Reason: "
	if tc.smartAccounts > 0 {
		str += fmt.Sprintf("Transaction sent from smart account. Requires %d extra fee. ", tc.smartAccountsFee)
	}
	if tc.smartAssets > 0 {
		str += fmt.Sprintf("Transaction involves %d scripted assets. Requires %d extra fee.", tc.smartAssets, tc.smartAssetsFee)
	}
	return str
}

func scriptsCost(tx proto.Transaction, params *feeValidationParams) (*txCosts, error) {
	smartAssets := uint64(len(params.txAssets.smartAssets))
	senderAddr, err := tx.GetSender(params.settings.AddressSchemeCharacter)
	if err != nil {
		return nil, err
	}

	// senderWavesAddr needs only for newestAccountHasVerifier check
	senderWavesAddr, err := senderAddr.ToWavesAddress(params.settings.AddressSchemeCharacter)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to transform (%T) address type to WavesAddress type", senderAddr)
	}
	accountScripted, err := params.stor.scriptsStorage.newestAccountHasVerifier(senderWavesAddr)
	if err != nil {
		return nil, err
	}
	// check complexity of script for free verifier if complexity <= 200
	complexity := 0
	if accountScripted && params.rideV5Activated {
		// For account script we use original estimation
		treeEstimation, storErr := params.stor.scriptsComplexity.newestScriptComplexityByAddr(senderWavesAddr)
		if storErr != nil {
			return nil, errors.Wrap(storErr, "failed to get complexity by addr from store")
		}
		complexity = treeEstimation.Verifier
	}

	smartAccounts := uint64(0)
	if accountScripted {
		smartAccounts = 1
	}
	// TODO: the code below is wrong, because scripts for fee assets are never run.
	// Even if sponsorship is disabled, and fee assets can be smart, we don't run scripts for them,
	// because Scala implementation does not.
	// Therefore, the extra fee for smart fee asset below is also wrong, but it must be there,
	// again for compatibility with Scala.
	if params.txAssets.feeAsset.Present {
		hasScript, err := params.stor.scriptsStorage.newestIsSmartAsset(proto.AssetIDFromDigest(params.txAssets.feeAsset.ID))
		if err != nil {
			return nil, err
		}
		if hasScript {
			smartAssets += 1
		}
	}
	smartAssetsFree, err := isSmartAssetsFree(tx, params.rideV5Activated)
	if err != nil {
		return nil, err
	}
	smartAccountFree := accountScripted && params.rideV5Activated && complexity <= FreeVerifierComplexity
	return newTxCosts(smartAssets, smartAccounts, smartAssetsFree, smartAccountFree), nil
}

func minFeeInWaves(tx proto.Transaction, params *feeValidationParams) (*txCosts, error) {
	feeInUnits, err := minFeeInUnits(params, tx)
	if err != nil {
		return nil, err
	}
	minFee := feeInUnits * FeeUnit
	cost, err := scriptsCost(tx, params)
	if err != nil {
		return nil, err
	}
	cost.total += minFee
	return cost, nil
}

func checkMinFeeWaves(tx proto.Transaction, params *feeValidationParams) error {
	minWaves, err := minFeeInWaves(tx, params)
	if err != nil {
		return errors.Errorf("failed to calculate min fee in Waves: %v", err)
	}
	fee := tx.GetFee()
	if fee < minWaves.total {
		feeInfoStr := minWaves.toString()
		return errs.NewFeeValidation(fmt.Sprintf("Fee %d does not exceed minimal value of %d WAVES. %s",
			fee, minWaves.total, feeInfoStr,
		))
	}
	return nil
}

func checkMinFeeAsset(tx proto.Transaction, feeAssetID crypto.Digest, params *feeValidationParams) error {
	shortFeeAssetID := proto.AssetIDFromDigest(feeAssetID)
	isSponsored, err := params.stor.sponsoredAssets.newestIsSponsored(shortFeeAssetID)
	if err != nil {
		return errors.Errorf("newestIsSponsored: %v", err)
	}
	if !isSponsored {
		return errs.NewTxValidationError(fmt.Sprintf("Asset %s is not sponsored, cannot be used to pay fees",
			feeAssetID.String(),
		))
	}
	minWaves, err := minFeeInWaves(tx, params)
	if err != nil {
		return errors.Errorf("failed to calculate min fee in Waves: %v", err)
	}
	minAsset, err := params.stor.sponsoredAssets.wavesToSponsoredAsset(shortFeeAssetID, minWaves.total)
	if err != nil {
		return errors.Errorf("wavesToSponsoredAsset() failed: %v", err)
	}
	fee := tx.GetFee()
	if fee < minAsset {
		feeInfoStr := minWaves.toString()
		return errs.NewFeeValidation(fmt.Sprintf("does not exceed minimal value of 100000 WAVES or %d %s. %s",
			minAsset, feeAssetID, feeInfoStr,
		))
	}
	return nil
}

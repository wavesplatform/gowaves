package types

import (
	"context"
	"fmt"
	"time"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/crypto/bls"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/ride/ast"
	"github.com/wavesplatform/gowaves/pkg/util/common"
)

type Scheduler interface {
	Reschedule()
}

// Handler is an abstract function that called when an event happens.
type Handler interface {
	Handle()
}

type nextTxValidator = interface { // the same as state.TxValidation, but without the state dependency
	// ValidateNextTx validates next transaction in the pool.
	ValidateNextTx(
		tx proto.Transaction,
		currentTimestamp, parentTimestamp uint64,
		blockVersion proto.BlockVersion,
		acceptFailed bool,
	) ([]proto.AtomicSnapshot, error)
}

type UtxPoolValidatorState interface {
	TopBlock() *proto.Block
	TxValidation(func(validation nextTxValidator) error) error
}

// UtxPool storage interface
type UtxPool interface {
	Add(st UtxPoolValidatorState, t proto.Transaction) error
	AddWithBytes(st UtxPoolValidatorState, t proto.Transaction, b []byte) error
	AddWithBytesRaw(t proto.Transaction, b []byte) error
	Exists(t proto.Transaction) bool
	Pop() *TransactionWithBytes
	AllTransactions() []proto.Transaction
	Len() int
	ExistsByID(id []byte) bool
	Clean(ctx context.Context, shouldDrop func(tx proto.Transaction) bool) (int, int)
}

type TransactionWithBytes struct {
	T proto.Transaction
	B []byte
}

var _ = SmartState(EnrichedSmartState(nil)) // check for go:generate command

// WavesBalanceProfile contains essential parts of Waves balance and
// must be used to pass this information if SmartState only.
type WavesBalanceProfile struct {
	Balance    uint64
	LeaseIn    int64
	LeaseOut   int64
	Deposit    uint64
	Generating uint64 // The balance before the boost, see EnrichedSmartState.BoostNewestGeneratingBalance.
	Challenged bool   // if Challenged true, the account considered as challenged at the current height.
}

// EffectiveBalance returns effective balance with checking for account challenging.
// The function MUST be used ONLY in the context where account challenging IS CHECKED.
func (bp *WavesBalanceProfile) EffectiveBalance() (uint64, error) {
	switch {
	case bp.Challenged:
		return 0, nil
	case bp.LeaseIn < 0:
		return 0, fmt.Errorf("negative lease in balance %d", bp.LeaseIn)
	case bp.LeaseOut < 0:
		return 0, fmt.Errorf("negative lease out balance %d", bp.LeaseOut)
	}
	val, err := common.AddInt(bp.Balance, uint64(bp.LeaseIn))
	if err != nil {
		return 0, err
	}
	val, err = common.SubInt(val, uint64(bp.LeaseOut))
	if err != nil {
		return 0, err
	}
	return common.SubInt(val, bp.Deposit)
}

func (bp *WavesBalanceProfile) SpendableBalance() (uint64, error) {
	if bp.LeaseOut < 0 {
		return 0, fmt.Errorf("negative lease out balance %d", bp.LeaseOut)
	}
	val, err := common.SubInt(bp.Balance, uint64(bp.LeaseOut))
	if err != nil {
		return 0, err
	}
	return common.SubInt(val, bp.Deposit)
}

func (bp *WavesBalanceProfile) ToFullWavesBalance() (*proto.FullWavesBalance, error) {
	available, err := bp.SpendableBalance()
	if err != nil {
		return nil, err
	}
	effective, err := bp.EffectiveBalance()
	if err != nil {
		return nil, err
	}
	return &proto.FullWavesBalance{
		Regular:    bp.Balance,
		Generating: bp.Generating,
		Available:  available,
		Effective:  effective,
		LeaseIn:    uint64(bp.LeaseIn),  // LeaseIn is always non-negative, because it's checked in EffectiveBalance.
		LeaseOut:   uint64(bp.LeaseOut), // LeaseOut is always non-negative, because it's checked in EffectiveBalance.
	}, nil
}

// ChangedDataEntryGetter returns the data entry of the account that was changed by the running script and is not in
// the state yet. The result is not ok if the script didn't change the entry. For a deleted entry the result is
// *proto.DeleteDataEntry.
type ChangedDataEntryGetter func(addr proto.WavesAddress, key string) (entry proto.DataEntry, ok bool)

// SmartState is a part of state used by smart contracts.

type SmartState interface {
	NewestScriptPKByAddr(addr proto.WavesAddress) (crypto.PublicKey, error)
	AddingBlockHeight() (uint64, error)
	// NewestTransactionByID returns a transaction, BUT returns error if a transaction exists but failed or elided.
	NewestTransactionByID([]byte) (proto.Transaction, error)
	// NewestTransactionHeightByID returns a transaction height, BUT returns error if a transaction
	//  exists but failed or elided.
	NewestTransactionHeightByID([]byte) (uint64, error)
	NewestScriptByAccount(account proto.Recipient) (*ast.Tree, error)
	NewestScriptBytesByAccount(account proto.Recipient) (proto.Script, error)
	NewestRecipientToAddress(recipient proto.Recipient) (proto.WavesAddress, error)
	NewestAddrByAlias(alias proto.Alias) (proto.WavesAddress, error)
	NewestLeasingInfo(id crypto.Digest) (*proto.LeaseInfo, error)
	IsStateUntouched(account proto.Recipient) (bool, error)
	NewestAssetBalance(account proto.Recipient, assetID crypto.Digest) (uint64, error)
	NewestWavesBalance(account proto.Recipient) (uint64, error)
	// NewestFullWavesBalance returns a full Waves balance of account.
	// The method must be used ONLY in the Ride environment.
	// The boundaries of the generating balance are calculated for the current height of applying block,
	// instead of the last block height.
	//
	// For example, for the block validation we are use min effective balance of the account from height 1 to 1000.
	// This function uses heights from 2 to 1001, where 1001 is the height of the applying block.
	// All changes of effective balance during the applying block are affecting the generating balance.
	NewestFullWavesBalance(account proto.Recipient) (*proto.FullWavesBalance, error)
	RetrieveNewestIntegerEntry(account proto.Recipient, key string) (*proto.IntegerDataEntry, error)
	RetrieveNewestBooleanEntry(account proto.Recipient, key string) (*proto.BooleanDataEntry, error)
	RetrieveNewestStringEntry(account proto.Recipient, key string) (*proto.StringDataEntry, error)
	RetrieveNewestBinaryEntry(account proto.Recipient, key string) (*proto.BinaryDataEntry, error)
	RetrieveEntries(account proto.Recipient) ([]proto.DataEntry, error)
	NewestAssetIsSponsored(assetID crypto.Digest) (bool, error)
	NewestAssetConstInfo(assetID proto.AssetID) (*proto.AssetConstInfo, error)
	NewestAssetInfo(assetID crypto.Digest) (*proto.AssetInfo, error)
	NewestFullAssetInfo(assetID crypto.Digest) (*proto.FullAssetInfo, error)
	NewestScriptByAsset(assetID crypto.Digest) (*ast.Tree, error)
	NewestBlockInfoByHeight(height proto.Height) (*proto.BlockInfo, error)
	// NewestGenerationPeriodOf returns the first and the last height of the generation period that contains
	// the given height. The result is not ok if feature DeterministicFinality is neither activated nor scheduled by
	// the approval of feature 25 or 27, or if the height is below its activation height.
	NewestGenerationPeriodOf(height proto.Height) (start, end proto.Height, ok bool, err error)
	// NewestIsCommittedGenerator reports whether the address committed to generate blocks in the generation period
	// that contains the given height. Only the heights of the current and the next generation periods are answered,
	// the current period is the period of the block being applied.
	NewestIsCommittedGenerator(addr proto.WavesAddress, height proto.Height) (bool, error)

	EstimatorVersion() (int, error)
	IsNotFound(err error) bool
}

// EnrichedSmartState is enriched SmartState interface for ride WrappedState.
// So it also can be used as SmartState interface.
type EnrichedSmartState interface {
	SmartState

	// WavesBalanceProfile returns WavesBalanceProfile structure retrieved by proto.AddressID of an account.
	// This function always returns the newest available state of Waves balance of account.
	// Thought, it can't be used during transaction processing, because the state does no hold changes between txs.
	// The method must be used ONLY in the Ride environment for retrieving data from state.
	// The boundaries of the generating balance are calculated for the current height of applying block,
	// instead of the last block height.
	//
	// For example, for the block validation we are use min effective balance of the account from height 1 to 1000.
	// This function uses heights from 2 to 1001, where 1001 is the height of the applying block.
	// All changes of effective balance during the applying block are affecting the generating balance.
	//
	// The generating balance doesn't include the boost by the recorded work, because the running script may lower
	// the balance first. BoostNewestGeneratingBalance must be applied to the result.
	WavesBalanceProfile(id proto.AddressID) (*WavesBalanceProfile, error)

	// BoostNewestGeneratingBalance increases the generating balance, which the caller made from the result of
	// WavesBalanceProfile, by the account's share of the recorded work (feature ProvenInference).
	// The balance is returned as is if the feature is not active or no work is recorded.
	// The entries given by changed replace the entries of the state, changed is nil if only the state must be used.
	BoostNewestGeneratingBalance(id proto.AddressID, balance uint64, changed ChangedDataEntryGetter) (uint64, error)

	// NewestAssetBalanceByAddressID returns the most actual asset balance by given proto.AddressID and
	// assets crypto.Digest.
	NewestAssetBalanceByAddressID(id proto.AddressID, asset crypto.Digest) (uint64, error)
}

type ID interface {
	ID() string
}

type Subscribe interface {
	Subscribe(p ID, responseMessage proto.Message) (chan proto.Message, func(), error)
	Receive(p ID, responseMessage proto.Message) bool
}

type StateSync interface {
	Sync()
	SetEnabled(enabled bool)
	Close()
	Run(ctx context.Context)
}

type MessageSender interface {
	SendMessage(proto.Message)
}

type InvRequester interface {
	Request(MessageSender, []byte)
}

type BaseTarget = uint64

type Miner interface {
	MineKeyBlock(ctx context.Context, t proto.Timestamp, k proto.KeyPair, parent proto.BlockID, baseTarget BaseTarget, gs []byte, vrf []byte) (*proto.Block, proto.MiningLimits, error)
}

type Time interface {
	Now() time.Time
}

type ScoreSender interface {
	Priority()
	NonPriority()
}

type MinerConsensus interface {
	IsMiningAllowed() bool
}

type EmbeddedWallet interface {
	SignTransactionWith(pk crypto.PublicKey, tx proto.Transaction) error
	FindPublicKeyByAddress(address proto.WavesAddress, scheme proto.Scheme) (crypto.PublicKey, error)
	BLSPairByWavesPK(publicKey crypto.PublicKey) (bls.SecretKey, bls.PublicKey, error)
	Load(password []byte) error
	AccountSeeds() [][]byte
	BLSSecretKeys() ([]bls.SecretKey, error)
}

type EndorsementPool interface {
	// Add inserts a valid endorsement. Returns true if the snapshot changed.
	// The caller must validate the BLS signature, round membership, and generator set eligibility.
	Add(e *proto.BlockEndorsement, pk bls.PublicKey, balance uint64) (bool, error)
	// AddConflict records a conflicting endorsement. Returns true if it was new for this generator.
	AddConflict(e *proto.BlockEndorsement) bool
	// HasUpdate reports pending changes since the last CommitFinalization call.
	HasUpdate() bool
	// FormFinalization produces a FinalizationVoting and saves a pending watermark snapshot.
	// CommitFinalization must be called after the carrying microblock is successfully applied.
	// roundFinalizedHeight is the current round's finalized height, used for conflict-only votings.
	FormFinalization(roundFinalizedHeight proto.Height) (proto.FinalizationVoting, error)
	// CommitFinalization advances committed watermarks to the state saved by FormFinalization.
	// Must be called after the microblock carrying the voting is successfully applied.
	CommitFinalization()
	// Len returns the count of good endorsements.
	Len() int
	// Reset discards all state to start a fresh key-block round.
	Reset()
}

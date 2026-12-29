package state

import (
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/settings"
)

// NewestGenerationPeriodOf returns the first and the last height of the generation period that contains the given
// height. The result is not ok if feature DeterministicFinality is neither activated nor scheduled, or if the height
// is below its activation height.
// For a feature that is approved but not activated yet, the future activation height is used,
// as Scala Blockchain.featureActivationHeight does.
func (s *stateManager) NewestGenerationPeriodOf(height proto.Height) (proto.Height, proto.Height, bool, error) {
	activationHeight, ok, err := s.newestFinalityActivationOrScheduledHeight()
	if err != nil {
		return 0, 0, false, err
	}
	if !ok || height < activationHeight {
		return 0, 0, false, nil
	}
	start, err := generationPeriodStart(activationHeight, height, s.settings.GenerationPeriod, 0)
	if err != nil {
		return 0, 0, false, err
	}
	end, err := generationPeriodEnd(activationHeight, height, s.settings.GenerationPeriod, 0)
	if err != nil {
		return 0, 0, false, err
	}
	return start, end, true, nil
}

// newestFinalityActivationOrScheduledHeight returns the activation height of feature 25 "Deterministic Finality".
// If the feature is not activated yet, but it is scheduled by the approval of feature 25 or 27, the function returns
// the height at which the feature will be activated.
// The result is not ok if the feature is neither activated nor scheduled.
func (s *stateManager) newestFinalityActivationOrScheduledHeight() (proto.Height, bool, error) {
	const f = settings.DeterministicFinality
	activationHeight, err := s.stor.features.newestActivationHeight(int16(f))
	if err == nil {
		return activationHeight, true, nil
	}
	if !isNotFoundInHistoryOrDBErr(err) {
		return 0, false, err
	}
	approvalHeight, err := s.stor.features.newestSchedulingApprovalHeight(int16(f))
	if err != nil {
		if isNotFoundInHistoryOrDBErr(err) {
			return 0, false, nil
		}
		return 0, false, err
	}
	return s.settings.FeatureActivationHeight(approvalHeight), true, nil
}

// previousGenerationPeriodStart returns the first height of the generation period before the one that contains the
// given height. The result is not ok if the height is in the first period.
func previousGenerationPeriodStart(activationHeight, height, periodLength uint64) (proto.Height, bool, error) {
	start, err := generationPeriodStart(activationHeight, height, periodLength, 0)
	if err != nil {
		return 0, false, err
	}
	if start == activationHeight {
		return 0, false, nil
	}
	previous, err := generationPeriodStart(activationHeight, start-1, periodLength, 0)
	if err != nil {
		return 0, false, err
	}
	return previous, true, nil
}

// NewestIsCommittedGenerator reports whether the address committed to generate blocks in the generation period that
// contains the given height. As Scala WavesEnvironment.isCommittedGenerator, it answers only for the heights of the
// current and the next generation periods, the current period is the period of the block being applied.
// A generator banned for conflicting endorsements is still a committed one.
func (s *stateManager) NewestIsCommittedGenerator(addr proto.WavesAddress, height proto.Height) (bool, error) {
	activationHeight, ok, err := s.newestFinalityActivationOrScheduledHeight()
	if err != nil {
		return false, err
	}
	blockHeight, err := s.AddingBlockHeight()
	if err != nil {
		return false, err
	}
	if !ok || blockHeight < activationHeight || height < activationHeight {
		return false, nil
	}
	periodLength := s.settings.GenerationPeriod
	currentStart, err := generationPeriodStart(activationHeight, blockHeight, periodLength, 0)
	if err != nil {
		return false, err
	}
	nextEnd, err := generationPeriodEnd(activationHeight, blockHeight, periodLength, 1)
	if err != nil {
		return false, err
	}
	if height < currentStart || height > nextEnd {
		return false, nil
	}
	periodStart, err := CurrentGenerationPeriodStart(activationHeight, height, periodLength)
	if err != nil {
		return false, err
	}
	return s.stor.commitments.newestIsCommitted(periodStart, addr, s.settings.AddressSchemeCharacter)
}

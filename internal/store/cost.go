package store

import "context"

// EffectiveSMSCost resolves the per-SIM overrides or the global rates and
// returns the price of one SMS in saldo and the computed price in CUP.
func EffectiveSMSCost(settings Settings, sim Sim) (costSaldo, costCUP float64) {
	costSaldo = settings.SMSPriceSaldo
	if sim.SMSCostSaldoOverride != nil {
		costSaldo = *sim.SMSCostSaldoOverride
	}
	saldoCUP := settings.SaldoPriceCUP
	if sim.SaldoPriceCUPOverride != nil {
		saldoCUP = *sim.SaldoPriceCUPOverride
	}
	costSaldo = RoundMoney(costSaldo)
	costCUP = RoundMoney(costSaldo * saldoCUP)
	return costSaldo, costCUP
}

// EstimatedSMSCost uses only global rates.
func EstimatedSMSCost(settings Settings) float64 {
	return RoundMoney(settings.SMSPriceSaldo * settings.SaldoPriceCUP)
}

// MaxEffectiveSMSCostForApp returns the highest effective CUP price among the
// SIMs that could actually be selected for appID under the current settings:
// SIM active, present, numbered, with a daily quota and attached to an active
// device, and allowed by the titular/cross-app routing rules. Inactive, absent,
// paused/revoked or unreachable-by-policy SIMs with high overrides no longer
// cause false budget rejections. When no SIM is eligible it returns 0 because
// dispatch will fail with no_device before any SMS is sent.
func (s *Store) MaxEffectiveSMSCostForApp(ctx context.Context, settings Settings, appID int64) (float64, error) {
	sims, err := s.ListAllSims(ctx)
	if err != nil {
		return 0, err
	}
	devices, err := s.ListDevices(ctx)
	if err != nil {
		return 0, err
	}
	devByID := make(map[int64]Device, len(devices))
	for _, d := range devices {
		devByID[d.ID] = d
	}
	start, end := settings.DayBounds(s.now())
	usage, err := s.SimUsageForRange(ctx, start, end)
	if err != nil {
		return 0, err
	}
	maxCost := 0.0
	found := false
	for _, sim := range sims {
		if !sim.IsActive || !sim.IsPresent || sim.PhoneNumber == nil || *sim.PhoneNumber == "" || sim.DailyLimit <= 0 {
			continue
		}
		dev, ok := devByID[sim.DeviceID]
		if !ok || dev.Status != "active" {
			continue
		}
		if sim.TitularAppID != nil && *sim.TitularAppID != appID && !settings.AllowCrossAppFallback {
			continue
		}
		if usage[sim.ID].Sent >= sim.DailyLimit {
			continue
		}
		_, cup := EffectiveSMSCost(settings, sim)
		if !found || cup > maxCost {
			maxCost = cup
			found = true
		}
	}
	return maxCost, nil
}

// MaxEffectiveSMSCost returns the highest CUP price one SMS could cost with
// the current configuration (global rate or any SIM override). Kept for
// callers that explicitly want the absolute conservative bound; budget
// reservations use MaxEffectiveSMSCostForApp instead.
func (s *Store) MaxEffectiveSMSCost(ctx context.Context, settings Settings) (float64, error) {
	maxCost := EstimatedSMSCost(settings)
	sims, err := s.ListAllSims(ctx)
	if err != nil {
		return 0, err
	}
	for _, sim := range sims {
		_, cup := EffectiveSMSCost(settings, sim)
		if cup > maxCost {
			maxCost = cup
		}
	}
	return maxCost, nil
}

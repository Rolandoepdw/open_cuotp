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

// MaxEffectiveSMSCost returns the highest CUP price one SMS could cost with
// the current configuration (global rate or any SIM override). Budget
// reservations use it so a high-cost SIM cannot silently exceed a budget.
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

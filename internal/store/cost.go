package store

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

// EstimatedSMSCost uses only global rates (for budget pre-checks).
func EstimatedSMSCost(settings Settings) float64 {
	return RoundMoney(settings.SMSPriceSaldo * settings.SaldoPriceCUP)
}

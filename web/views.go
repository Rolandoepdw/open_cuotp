package web

import (
	"github.com/Rolandoepdw/open_cuotp/internal/store"
)

// SimView decorates a SIM with computed data for templates.
type SimView struct {
	Sim               store.Sim
	Usage             store.SimUsage
	TitularApp        string
	TitularAppIDValue int64
	EffectiveSaldo    float64
	EffectiveCUP      float64
	InheritsSaldo     bool
	InheritsCUP       bool
}

// DeviceLive is a device plus connection state and its SIMs.
type DeviceLive struct {
	Device       store.Device
	Online       bool
	Sims         []SimView
	TodaySent    int
	TodayCostCUP float64
}

func appNameMap(apps []store.App) map[int64]string {
	m := make(map[int64]string, len(apps))
	for _, a := range apps {
		m[a.ID] = a.Name
	}
	return m
}

func buildSimViews(st store.Settings, sims []store.Sim, apps map[int64]string, usage map[int64]store.SimUsage) []SimView {
	out := make([]SimView, 0, len(sims))
	for _, sim := range sims {
		v := SimView{Sim: sim, Usage: usage[sim.ID]}
		if sim.TitularAppID != nil {
			v.TitularAppIDValue = *sim.TitularAppID
			v.TitularApp = apps[*sim.TitularAppID]
		}
		v.EffectiveSaldo, v.EffectiveCUP = store.EffectiveSMSCost(st, sim)
		v.InheritsSaldo = sim.SMSCostSaldoOverride == nil
		v.InheritsCUP = sim.SaldoPriceCUPOverride == nil
		out = append(out, v)
	}
	return out
}

func buildDeviceLives(settings store.Settings, devices []store.Device, sims []store.Sim, apps []store.App, online map[int64]bool, usage map[int64]store.SimUsage) []DeviceLive {
	appNames := appNameMap(apps)
	simsByDevice := map[int64][]store.Sim{}
	for _, sim := range sims {
		simsByDevice[sim.DeviceID] = append(simsByDevice[sim.DeviceID], sim)
	}
	out := make([]DeviceLive, 0, len(devices))
	for _, d := range devices {
		dl := DeviceLive{Device: d, Online: online[d.ID]}
		dl.Sims = buildSimViews(settings, simsByDevice[d.ID], appNames, usage)
		for _, sv := range dl.Sims {
			dl.TodaySent += sv.Usage.Sent
			dl.TodayCostCUP += sv.Usage.CostCUP
		}
		out = append(out, dl)
	}
	return out
}

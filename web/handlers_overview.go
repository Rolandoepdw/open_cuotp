package web

import (
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/Rolandoepdw/open_cuotp/internal/store"
)

func (s *Server) overviewData(r *http.Request, tf TF) (map[string]any, error) {
	ctx := r.Context()
	settings, err := s.st.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	start, end := settings.DayBounds(now)
	today, err := s.st.Metrics(ctx, start, end, 0)
	if err != nil {
		return nil, err
	}
	apps, err := s.st.ListApps(ctx)
	if err != nil {
		return nil, err
	}
	devices, err := s.st.ListDevices(ctx)
	if err != nil {
		return nil, err
	}
	sims, err := s.st.ListAllSims(ctx)
	if err != nil {
		return nil, err
	}
	usage, err := s.st.SimUsageForRange(ctx, start, end)
	if err != nil {
		return nil, err
	}
	online := s.pool.Hub().OnlineIDs()
	lives := buildDeviceLives(settings, devices, sims, apps, online, usage)
	sort.SliceStable(lives, func(i, j int) bool {
		if lives[i].Online != lives[j].Online {
			return lives[i].Online
		}
		return lives[i].Device.ID < lives[j].Device.ID
	})
	onlineCount := 0
	for _, dl := range lives {
		if dl.Online {
			onlineCount++
		}
	}
	activeApps := 0
	for _, a := range apps {
		if a.IsActive {
			activeApps++
		}
	}
	activeSims := 0
	needsConfig := 0
	devByID := make(map[int64]store.Device, len(devices))
	for _, d := range devices {
		devByID[d.ID] = d
	}
	for _, sim := range sims {
		dev := devByID[sim.DeviceID]
		// "Lista" means actually eligible to send right now, not just configured:
		// active+online device, present+active SIM with number and remaining quota.
		ready := sim.IsActive && sim.IsPresent && sim.PhoneNumber != nil && strings.TrimSpace(*sim.PhoneNumber) != "" &&
			sim.DailyLimit > 0 && usage[sim.ID].Sent < sim.DailyLimit &&
			dev.ID != 0 && dev.Status == "active" && online[dev.ID]
		if ready {
			activeSims++
		}
		// Inactive SIMs that already have a number (e.g. no saldo) are intentionally
		// parked, not "pending configuration".
		if sim.IsPresent && (sim.PhoneNumber == nil || strings.TrimSpace(*sim.PhoneNumber) == "") {
			needsConfig++
		}
	}
	recent, _, err := s.st.ListLogs(ctx, store.LogFilter{FromMs: start, ToMs: end, Page: 1, PageSize: 5})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"TF":             tf,
		"Now":            now,
		"Today":          today,
		"Devices":        lives,
		"OnlineDevices":  onlineCount,
		"OnlineCount":    onlineCount,
		"TotalDevices":   len(devices),
		"AppsCount":      len(apps),
		"ActiveApps":     activeApps,
		"ActiveSims":     activeSims,
		"NeedsConfig":    needsConfig,
		"RecentLogs":     recent,
		"SendingEnabled": settings.SendingEnabled,
		"Settings":       settings,
	}, nil
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r)
	data := s.baseData(r, sess, "Resumen", "overview")
	extra, err := s.overviewData(r, data["TF"].(TF))
	if err != nil {
		slog.Error("overview data failed", "err", err)
		http.Error(w, "error interno", http.StatusInternalServerError)
		return
	}
	for k, v := range extra {
		data[k] = v
	}
	s.render(w, r, http.StatusOK, "page_overview", data)
}

func (s *Server) handleOverviewPartial(w http.ResponseWriter, r *http.Request) {
	data, err := s.overviewData(r, s.tf(r))
	if err != nil {
		slog.Error("overview partial failed", "err", err)
		http.Error(w, "error interno", http.StatusInternalServerError)
		return
	}
	data["IsPartial"] = true
	s.render(w, r, http.StatusOK, "overview_live_partial", data)
}

package web

import (
	"encoding/csv"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Rolandoepdw/open_cuotp/internal/store"
)

type metricsFilters struct {
	AppID  int64
	From   string
	To     string
	FromMs int64
	ToMs   int64
	Loc    *time.Location
}

func parseMetricsFilters(r *http.Request, settings store.Settings) (metricsFilters, string) {
	loc := settings.Location()
	now := time.Now().In(loc)
	q := r.URL.Query()
	f := metricsFilters{Loc: loc, From: strings.TrimSpace(q.Get("from")), To: strings.TrimSpace(q.Get("to"))}
	if raw := strings.TrimSpace(q.Get("app")); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil && v > 0 {
			f.AppID = v
		}
	}
	if f.To == "" {
		f.To = now.Format("2006-01-02")
	}
	toDay, err := parseDate(f.To, loc)
	warn := ""
	if err != nil {
		warn = "La fecha hasta no es válida; se usó la fecha de hoy."
		toDay = now
		f.To = toDay.Format("2006-01-02")
	}
	if f.From == "" {
		f.From = toDay.AddDate(0, 0, -6).Format("2006-01-02")
	}
	fromDay, err := parseDate(f.From, loc)
	if err != nil {
		if warn == "" {
			warn = "La fecha desde no es válida; se usaron los últimos 7 días."
		}
		fromDay = toDay.AddDate(0, 0, -6)
		f.From = fromDay.Format("2006-01-02")
	}
	if fromDay.After(toDay) {
		if warn == "" {
			warn = "La fecha desde no puede ser posterior a la fecha hasta; se intercambiaron."
		}
		fromDay, toDay = toDay, fromDay
		f.From = fromDay.Format("2006-01-02")
		f.To = toDay.Format("2006-01-02")
	}
	if store.CalendarDaysInclusive(fromDay, toDay) > 92 {
		if warn == "" {
			warn = "El rango máximo es de 92 días; se ajustó la fecha desde."
		}
		fromDay = toDay.AddDate(0, 0, -91)
		f.From = fromDay.Format("2006-01-02")
	}
	f.FromMs, _ = store.DayBoundsForDate(fromDay.Year(), fromDay.Month(), fromDay.Day(), loc)
	_, f.ToMs = store.DayBoundsForDate(toDay.Year(), toDay.Month(), toDay.Day(), loc)
	return f, warn
}

func metricsURL(f metricsFilters) string {
	v := url.Values{}
	if f.AppID > 0 {
		v.Set("app", strconv.FormatInt(f.AppID, 10))
	}
	v.Set("from", f.From)
	v.Set("to", f.To)
	return v.Encode()
}

type dayMetrics struct {
	Date  time.Time
	Label string
	M     store.Metrics
}

type appMetrics struct {
	App store.App
	M   store.Metrics
}

func (s *Server) metricsDataset(r *http.Request, f metricsFilters) (store.Metrics, []dayMetrics, []appMetrics, []store.SimMetrics, []store.DeviceMetrics, []store.App, error) {
	ctx := r.Context()
	totals, err := s.st.Metrics(ctx, f.FromMs, f.ToMs, f.AppID)
	if err != nil {
		return totals, nil, nil, nil, nil, nil, err
	}
	series := []dayMetrics{}
	fromDay, _ := parseDate(f.From, f.Loc)
	toDay, _ := parseDate(f.To, f.Loc)
	for d := fromDay; !d.After(toDay); d = d.AddDate(0, 0, 1) {
		start, end := store.DayBoundsForDate(d.Year(), d.Month(), d.Day(), f.Loc)
		m, err := s.st.Metrics(ctx, start, end, f.AppID)
		if err != nil {
			return totals, nil, nil, nil, nil, nil, err
		}
		series = append(series, dayMetrics{Date: d, Label: d.Format("02") + " " + esMonths[int(d.Month())-1], M: m})
	}
	apps, err := s.st.ListApps(ctx)
	if err != nil {
		return totals, nil, nil, nil, nil, nil, err
	}
	byApp := []appMetrics{}
	for _, a := range apps {
		if f.AppID > 0 && a.ID != f.AppID {
			continue
		}
		m, err := s.st.Metrics(ctx, f.FromMs, f.ToMs, a.ID)
		if err != nil {
			return totals, nil, nil, nil, nil, nil, err
		}
		byApp = append(byApp, appMetrics{App: a, M: m})
	}
	bySIM, err := s.st.MetricsBySIM(ctx, f.FromMs, f.ToMs, f.AppID)
	if err != nil {
		return totals, nil, nil, nil, nil, nil, err
	}
	byDevice, err := s.st.MetricsByDevice(ctx, f.FromMs, f.ToMs, f.AppID)
	if err != nil {
		return totals, nil, nil, nil, nil, nil, err
	}
	return totals, series, byApp, bySIM, byDevice, apps, nil
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sess := sessionFrom(r)
	data := s.baseData(r, sess, "Métricas", "metrics")
	settings, err := s.st.GetSettings(ctx)
	if err != nil {
		http.Error(w, "error interno", http.StatusInternalServerError)
		return
	}
	f, warn := parseMetricsFilters(r, settings)
	if warn != "" {
		data["Notice"] = warn
	}
	if f.AppID > 0 {
		if _, err := s.st.GetApp(ctx, f.AppID); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				s.notFound(w, r)
				return
			}
			http.Error(w, "error interno", http.StatusInternalServerError)
			return
		}
	}
	totals, series, byApp, bySIM, byDevice, apps, err := s.metricsDataset(r, f)
	if err != nil {
		slog.Error("metrics query failed", "err", err)
		http.Error(w, "error interno", http.StatusInternalServerError)
		return
	}
	maxSent, maxCost := 1, 0.0
	for _, d := range series {
		if d.M.Sent > maxSent {
			maxSent = d.M.Sent
		}
		if d.M.CostCUP > maxCost {
			maxCost = d.M.CostCUP
		}
	}
	data["Apps"] = apps
	data["FApp"] = f.AppID
	data["FFrom"] = f.From
	data["FTo"] = f.To
	data["Totals"] = totals
	data["Series"] = series
	data["ByApp"] = byApp
	data["BySIM"] = bySIM
	data["ByDevice"] = byDevice
	data["MaxSent"] = maxSent
	data["MaxCost"] = maxCost
	data["CSVQuery"] = metricsURL(f)
	data["Days"] = len(series)
	tf := data["TF"].(TF)
	data["RangeLabel"] = tf.Date(f.FromMs) + " → " + tf.Date(f.ToMs-1)
	nowLocal := time.Now().In(f.Loc)
	data["Today"] = nowLocal.Format("2006-01-02")
	data["SevenFrom"] = nowLocal.AddDate(0, 0, -6).Format("2006-01-02")
	data["ThirtyFrom"] = nowLocal.AddDate(0, 0, -29).Format("2006-01-02")
	data["SelectedAppName"] = ""
	if f.AppID > 0 {
		for _, a := range apps {
			if a.ID == f.AppID {
				data["SelectedAppName"] = a.Name
			}
		}
	}
	s.render(w, r, http.StatusOK, "page_metrics", data)
}

func (s *Server) handleMetricsCSV(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	settings, err := s.st.GetSettings(ctx)
	if err != nil {
		http.Error(w, "error interno", http.StatusInternalServerError)
		return
	}
	f, _ := parseMetricsFilters(r, settings)
	if f.AppID > 0 {
		if _, err := s.st.GetApp(ctx, f.AppID); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				s.notFound(w, r)
				return
			}
			http.Error(w, "error interno", http.StatusInternalServerError)
			return
		}
	}
	totals, series, _, _, _, _, err := s.metricsDataset(r, f)
	if err != nil {
		http.Error(w, "error interno", http.StatusInternalServerError)
		return
	}
	filename := fmt.Sprintf("opencuotp-metricas-%s-a-%s.csv", f.From, f.To)
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	_, _ = w.Write([]byte{0xEF, 0xBB, 0xBF}) // UTF-8 BOM for Excel
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"fecha", "solicitudes", "verificados", "enviados", "entregados", "fallidos_entrega", "sin_confirmacion", "fallidos_envio", "gasto_saldo", "gasto_cup"})
	for _, d := range series {
		_ = cw.Write([]string{
			d.Date.Format("2006-01-02"),
			strconv.Itoa(d.M.Requests), strconv.Itoa(d.M.Verified), strconv.Itoa(d.M.Sent), strconv.Itoa(d.M.Delivered),
			strconv.Itoa(d.M.DeliveryFailed), strconv.Itoa(d.M.Unconfirmed), strconv.Itoa(d.M.DispatchFailed),
			strconv.FormatFloat(d.M.CostSaldo, 'f', 4, 64), strconv.FormatFloat(d.M.CostCUP, 'f', 4, 64),
		})
	}
	_ = cw.Write([]string{
		"TOTAL",
		strconv.Itoa(totals.Requests), strconv.Itoa(totals.Verified), strconv.Itoa(totals.Sent), strconv.Itoa(totals.Delivered),
		strconv.Itoa(totals.DeliveryFailed), strconv.Itoa(totals.Unconfirmed), strconv.Itoa(totals.DispatchFailed),
		strconv.FormatFloat(totals.CostSaldo, 'f', 4, 64), strconv.FormatFloat(totals.CostCUP, 'f', 4, 64),
	})
	cw.Flush()
}

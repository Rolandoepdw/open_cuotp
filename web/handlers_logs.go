package web

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Rolandoepdw/open_cuotp/internal/store"
)

type logFilters struct {
	AppID  int64
	Status string
	From   string // YYYY-MM-DD
	To     string // YYYY-MM-DD
	Query  string
	Page   int
	FromMs int64
	ToMs   int64
}

func parseDate(raw string, loc *time.Location) (time.Time, error) {
	return time.ParseInLocation("2006-01-02", raw, loc)
}

func parseLogFilters(r *http.Request, settings store.Settings) (logFilters, string) {
	loc := settings.Location()
	now := time.Now().In(loc)
	q := r.URL.Query()
	f := logFilters{
		Status: strings.TrimSpace(q.Get("status")),
		Query:  strings.TrimSpace(q.Get("q")),
		From:   strings.TrimSpace(q.Get("from")),
		To:     strings.TrimSpace(q.Get("to")),
		Page:   1,
	}
	if raw := strings.TrimSpace(q.Get("app")); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil && v > 0 {
			f.AppID = v
		}
	}
	if raw := strings.TrimSpace(q.Get("page")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 1 {
			f.Page = v
		}
	}
	msg := ""
	if f.From == "" {
		f.From = now.AddDate(0, 0, -6).Format("2006-01-02")
	}
	if f.To == "" {
		f.To = now.Format("2006-01-02")
	}
	fromDay, errFrom := parseDate(f.From, loc)
	if errFrom != nil {
		msg = "La fecha desde no es válida; usa el formato AAAA-MM-DD."
		fromDay = now.AddDate(0, 0, -6)
		f.From = fromDay.Format("2006-01-02")
	}
	toDay, errTo := parseDate(f.To, loc)
	if errTo != nil {
		if msg == "" {
			msg = "La fecha hasta no es válida; usa el formato AAAA-MM-DD."
		}
		toDay = now
		f.To = toDay.Format("2006-01-02")
	}
	if fromDay.After(toDay) {
		if msg == "" {
			msg = "La fecha desde no puede ser posterior a la fecha hasta; se intercambiaron."
		}
		fromDay, toDay = toDay, fromDay
		f.From = fromDay.Format("2006-01-02")
		f.To = toDay.Format("2006-01-02")
	}
	f.FromMs, _ = store.DayBoundsForDate(fromDay.Year(), fromDay.Month(), fromDay.Day(), loc)
	_, f.ToMs = store.DayBoundsForDate(toDay.Year(), toDay.Month(), toDay.Day(), loc)
	return f, msg
}

func logsURL(f logFilters, page int) string {
	v := url.Values{}
	if f.AppID > 0 {
		v.Set("app", strconv.FormatInt(f.AppID, 10))
	}
	if f.Status != "" {
		v.Set("status", f.Status)
	}
	if f.From != "" {
		v.Set("from", f.From)
	}
	if f.To != "" {
		v.Set("to", f.To)
	}
	if f.Query != "" {
		v.Set("q", f.Query)
	}
	if page > 1 {
		v.Set("page", strconv.Itoa(page))
	}
	if len(v) == 0 {
		return "/logs"
	}
	return "/logs?" + v.Encode()
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sess := sessionFrom(r)
	data := s.baseData(r, sess, "Registros", "logs")
	settings, err := s.st.GetSettings(ctx)
	if err != nil {
		slog.Error("load settings failed", "err", err)
		http.Error(w, "error interno", http.StatusInternalServerError)
		return
	}
	apps, _ := s.st.ListApps(ctx)
	f, warn := parseLogFilters(r, settings)
	if f.AppID > 0 {
		known := false
		for _, a := range apps {
			if a.ID == f.AppID {
				known = true
				break
			}
		}
		if !known {
			s.notFound(w, r)
			return
		}
	}
	if warn != "" {
		data["Notice"] = warn
	}
	const pageSize = 25
	rows, total, err := s.st.ListLogs(ctx, store.LogFilter{
		AppID: f.AppID, Status: f.Status, FromMs: f.FromMs, ToMs: f.ToMs,
		Query: f.Query, Page: f.Page, PageSize: pageSize,
	})
	if err != nil {
		slog.Error("list logs failed", "err", err)
		http.Error(w, "error interno", http.StatusInternalServerError)
		return
	}
	pages := (total + pageSize - 1) / pageSize
	if pages < 1 {
		pages = 1
	}
	if f.Page > pages {
		f.Page = pages
		rows, total, err = s.st.ListLogs(ctx, store.LogFilter{
			AppID: f.AppID, Status: f.Status, FromMs: f.FromMs, ToMs: f.ToMs,
			Query: f.Query, Page: f.Page, PageSize: pageSize,
		})
		if err != nil {
			slog.Error("list logs failed", "err", err)
			http.Error(w, "error interno", http.StatusInternalServerError)
			return
		}
	}
	data["Apps"] = apps
	data["Logs"] = rows
	data["Total"] = total
	data["Page"] = f.Page
	data["Pages"] = pages
	data["HasPrev"] = f.Page > 1
	data["HasNext"] = f.Page < pages
	data["PrevURL"] = logsURL(f, f.Page-1)
	data["NextURL"] = logsURL(f, f.Page+1)
	data["FApp"] = f.AppID
	data["FStatus"] = f.Status
	data["FFrom"] = f.From
	data["FTo"] = f.To
	data["FQ"] = f.Query
	// Preserve current filters for pagination links.
	data["LogsQuery"] = func() string {
		u, _ := url.Parse(logsURL(f, 1))
		return "?" + u.RawQuery
	}()
	s.render(w, r, http.StatusOK, "page_logs", data)
}

type attemptView struct {
	Attempt    store.SMSAttempt
	SimPhone   string
	DeviceName string
}

func (s *Server) handleLogDetail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := r.PathValue("id")
	otpReq, err := s.st.GetOTPRequest(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "error interno", http.StatusInternalServerError)
		return
	}
	job, err := s.st.GetJobByRequestID(ctx, id)
	if err != nil {
		http.Error(w, "error interno", http.StatusInternalServerError)
		return
	}
	app, _ := s.st.GetApp(ctx, otpReq.AppID)
	attempts, _ := s.st.ListAttemptsByJob(ctx, job.ID)
	views := make([]attemptView, 0, len(attempts))
	for _, a := range attempts {
		v := attemptView{Attempt: a}
		if sim, err := s.st.GetSim(ctx, a.SimID); err == nil && sim.PhoneNumber != nil {
			v.SimPhone = *sim.PhoneNumber
		}
		if dev, err := s.st.GetDevice(ctx, a.DeviceID); err == nil {
			v.DeviceName = dev.Name
		}
		views = append(views, v)
	}
	sess := sessionFrom(r)
	data := s.baseData(r, sess, "Solicitud "+otpReq.ID, "logs")
	data["OTP"] = otpReq
	data["Job"] = job
	data["App"] = app
	data["Attempts"] = views
	s.render(w, r, http.StatusOK, "page_log_detail", data)
}

func (s *Server) handleLogDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	err := s.st.DeleteOTPRequest(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	if errors.Is(err, store.ErrConflict) {
		s.redirectErr(w, r, "/logs/"+id, "No se puede eliminar: la solicitud aún está en curso.")
		return
	}
	if err != nil {
		slog.Error("delete log request failed", "id", id, "err", err)
		http.Error(w, "error interno", http.StatusInternalServerError)
		return
	}
	s.redirectOK(w, r, "/logs", "Registro eliminado.")
}

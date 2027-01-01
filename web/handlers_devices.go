package web

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Rolandoepdw/open_cuotp/internal/otp"
	"github.com/Rolandoepdw/open_cuotp/internal/store"
	qrcode "github.com/skip2/go-qrcode"
)

const pairingCodeTTL = 15 * time.Minute

type pairingQRPayload struct {
	V    int    `json:"v"`
	URL  string `json:"url"`
	Code string `json:"code"`
}

func (s *Server) deviceLives(r *http.Request) ([]DeviceLive, store.Settings, []store.App, []store.Sim, error) {
	ctx := r.Context()
	settings, err := s.st.GetSettings(ctx)
	if err != nil {
		return nil, settings, nil, nil, err
	}
	apps, err := s.st.ListApps(ctx)
	if err != nil {
		return nil, settings, nil, nil, err
	}
	devices, err := s.st.ListDevices(ctx)
	if err != nil {
		return nil, settings, nil, nil, err
	}
	sims, err := s.st.ListAllSims(ctx)
	if err != nil {
		return nil, settings, nil, nil, err
	}
	now := time.Now()
	start, end := settings.DayBounds(now)
	usage, err := s.st.SimUsageForRange(ctx, start, end)
	if err != nil {
		return nil, settings, nil, nil, err
	}
	online := s.pool.Hub().OnlineIDs()
	return buildDeviceLives(settings, devices, sims, apps, online, usage), settings, apps, sims, nil
}

func (s *Server) handleDevices(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r)
	data := s.baseData(r, sess, "Teléfonos", "devices")
	lives, _, _, _, err := s.deviceLives(r)
	if err != nil {
		slog.Error("devices data failed", "err", err)
		http.Error(w, "error interno", http.StatusInternalServerError)
		return
	}
	data["Devices"] = lives
	s.render(w, r, http.StatusOK, "page_devices", data)
}

func onlineFromLives(lives []DeviceLive) int {
	n := 0
	for i := range lives {
		if lives[i].Online {
			n++
		}
	}
	return n
}

func (s *Server) handleDevicesPartial(w http.ResponseWriter, r *http.Request) {
	lives, _, _, _, err := s.deviceLives(r)
	if err != nil {
		http.Error(w, "error interno", http.StatusInternalServerError)
		return
	}
	s.render(w, r, http.StatusOK, "devices_list_partial", map[string]any{
		"Devices": lives, "TF": s.tf(r), "OnlineCount": onlineFromLives(lives), "IsPartial": true,
	})
}

func (s *Server) issuePairingCode(r *http.Request, deviceID int64) (string, int64, error) {
	formatted, _ := otp.GeneratePairingCode()
	hash := otp.HashPairingCodeWithSecret(s.secret, formatted)
	expiresAt := time.Now().Add(pairingCodeTTL).UnixMilli()
	if err := s.st.SetPairingCode(r.Context(), deviceID, hash, expiresAt); err != nil {
		return "", 0, err
	}
	return formatted, expiresAt, nil
}

func (s *Server) pairingQR(r *http.Request, code string) (dataURI string, payload string, err error) {
	base := s.publicBaseURL(r)
	b, err := json.Marshal(pairingQRPayload{V: 1, URL: base, Code: code})
	if err != nil {
		return "", "", err
	}
	payload = string(b)
	png, err := qrcode.Encode(payload, qrcode.Medium, 256)
	if err != nil {
		return "", "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(png), payload, nil
}

func (s *Server) renderDeviceDetail(w http.ResponseWriter, r *http.Request, dev store.Device, newCode string, newCodeExpires int64, formErr string, status int) {
	ctx := r.Context()
	sess := sessionFrom(r)
	data := s.baseData(r, sess, dev.Name, "devices")
	settings, err := s.st.GetSettings(ctx)
	if err != nil {
		slog.Error("load settings failed", "err", err)
	}
	apps, _ := s.st.ListApps(ctx)
	sims, _ := s.st.ListSimsByDevice(ctx, dev.ID)
	now := time.Now()
	start, end := settings.DayBounds(now)
	usage, _ := s.st.SimUsageForRange(ctx, start, end)
	online := s.pool.Hub().Online(dev.ID)
	simViews := buildSimViews(settings, sims, appNameMap(apps), usage)
	dl := DeviceLive{Device: dev, Online: online, Sims: simViews}
	for _, sv := range simViews {
		dl.TodaySent += sv.Usage.Sent
		dl.TodayCostCUP += sv.Usage.CostCUP
	}
	data["Device"] = dev
	data["Online"] = online
	data["Sims"] = simViews
	data["DeviceLive"] = dl
	data["Apps"] = apps
	data["Settings"] = settings
	data["Error"] = formErr
	data["PairingURL"] = s.publicBaseURL(r)
	data["PairingWSURL"] = toWSURL(s.publicBaseURL(r)) + "/ws/worker"
	data["PairingPending"] = dev.PairingExpiresAt != nil && *dev.PairingExpiresAt > now.UnixMilli()
	if newCode != "" {
		data["NewPairingCode"] = newCode
		data["PairingExpiresAt"] = newCodeExpires
		qr, _, err := s.pairingQR(r, newCode)
		if err != nil {
			slog.Error("generate pairing QR failed", "err", err)
		} else {
			data["PairingQR"] = template.URL(qr)
		}
	}
	s.render(w, r, status, "page_device_detail", data)
}

func (s *Server) handleDeviceCreate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r)
	name := strings.TrimSpace(r.PostFormValue("name"))
	dev, err := s.st.CreateDevice(r.Context(), name)
	if err != nil {
		s.redirectErr(w, r, "/devices", err.Error())
		return
	}
	code, exp, err := s.issuePairingCode(r, dev.ID)
	if err != nil {
		slog.Error("issue pairing code failed", "err", err)
		s.redirectErr(w, r, "/devices/"+strconv.FormatInt(dev.ID, 10), "No se pudo generar el código de emparejamiento.")
		return
	}
	token := s.reveals.put(sess.AdminID, "pairing", dev.ID, code, time.UnixMilli(exp))
	s.redirectWithReveal(w, r, fmt.Sprintf("/devices/%d", dev.ID), token, time.UnixMilli(exp))
}

func (s *Server) handleDeviceDetail(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		s.notFound(w, r)
		return
	}
	dev, err := s.st.GetDevice(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	if err != nil {
		slog.Error("get device failed", "err", err)
		http.Error(w, "error interno", http.StatusInternalServerError)
		return
	}
	newCode := ""
	if sess := sessionFrom(r); sess != nil {
		newCode = s.takeReveal(w, r, sess, "pairing", dev.ID)
	}
	var exp int64
	if newCode != "" && dev.PairingExpiresAt != nil {
		exp = *dev.PairingExpiresAt
	}
	s.renderDeviceDetail(w, r, dev, newCode, exp, "", http.StatusOK)
}

func (s *Server) handleDeviceLivePartial(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		s.notFound(w, r)
		return
	}
	lives, _, _, _, err := s.deviceLives(r)
	if err != nil {
		slog.Error("device live partial failed", "err", err)
		http.Error(w, "error interno", http.StatusInternalServerError)
		return
	}
	for i := range lives {
		if lives[i].Device.ID == id {
			s.render(w, r, http.StatusOK, "device_live_partial", map[string]any{
				"DeviceLive": lives[i], "TF": s.tf(r), "OnlineCount": onlineFromLives(lives), "IsPartial": true,
			})
			return
		}
	}
	s.notFound(w, r)
}

func (s *Server) handleDevicePairingPartial(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		s.notFound(w, r)
		return
	}
	ctx := r.Context()
	dev, err := s.st.GetDevice(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.notFound(w, r)
			return
		}
		http.Error(w, "error interno", http.StatusInternalServerError)
		return
	}
	now := time.Now()
	data := s.baseData(r, sessionFrom(r), dev.Name, "devices")
	data["Device"] = dev
	data["PairingURL"] = s.publicBaseURL(r)
	data["PairingWSURL"] = toWSURL(s.publicBaseURL(r)) + "/ws/worker"
	data["PairingPending"] = dev.PairingExpiresAt != nil && *dev.PairingExpiresAt > now.UnixMilli()
	data["OnlineCount"] = len(s.pool.Hub().OnlineIDs())
	data["IsPartial"] = true
	s.render(w, r, http.StatusOK, "pairing_live_partial", data)
}

func (s *Server) handleDeviceSimsPartial(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		s.notFound(w, r)
		return
	}
	ctx := r.Context()
	if _, err := s.st.GetDevice(ctx, id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.notFound(w, r)
			return
		}
		http.Error(w, "error interno", http.StatusInternalServerError)
		return
	}
	settings, err := s.st.GetSettings(ctx)
	if err != nil {
		http.Error(w, "error interno", http.StatusInternalServerError)
		return
	}
	apps, err := s.st.ListApps(ctx)
	if err != nil {
		http.Error(w, "error interno", http.StatusInternalServerError)
		return
	}
	sims, err := s.st.ListSimsByDevice(ctx, id)
	if err != nil {
		http.Error(w, "error interno", http.StatusInternalServerError)
		return
	}
	start, end := settings.DayBounds(time.Now())
	usage, err := s.st.SimUsageForRange(ctx, start, end)
	if err != nil {
		http.Error(w, "error interno", http.StatusInternalServerError)
		return
	}
	data := s.baseData(r, sessionFrom(r), "Teléfono", "devices")
	data["Sims"] = buildSimViews(settings, sims, appNameMap(apps), usage)
	data["Settings"] = settings
	data["Apps"] = apps
	data["OnlineCount"] = len(s.pool.Hub().OnlineIDs())
	data["IsPartial"] = true
	s.render(w, r, http.StatusOK, "sims_live_partial", data)
}

func (s *Server) handleDeviceUpdate(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		s.notFound(w, r)
		return
	}
	back := "/devices/" + strconv.FormatInt(id, 10)
	maxInflight, err := strconv.Atoi(strings.TrimSpace(r.PostFormValue("max_inflight")))
	if err != nil {
		s.redirectErr(w, r, back, "El máximo de envíos concurrentes debe ser un número entero.")
		return
	}
	if _, err := s.st.UpdateDevice(r.Context(), id, r.PostFormValue("name"), maxInflight); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.notFound(w, r)
			return
		}
		s.redirectErr(w, r, back, err.Error())
		return
	}
	s.redirectOK(w, r, back, "Teléfono actualizado.")
}

func (s *Server) handleDevicePairingCode(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		s.notFound(w, r)
		return
	}
	ctx := r.Context()
	if _, err := s.st.GetDevice(ctx, id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.notFound(w, r)
			return
		}
		http.Error(w, "error interno", http.StatusInternalServerError)
		return
	}
	code, exp, err := s.issuePairingCode(r, id)
	if err != nil {
		s.redirectErr(w, r, "/devices/"+strconv.FormatInt(id, 10), "No se pudo generar el código de emparejamiento.")
		return
	}
	sess := sessionFrom(r)
	token := s.reveals.put(sess.AdminID, "pairing", id, code, time.UnixMilli(exp))
	s.redirectWithReveal(w, r, fmt.Sprintf("/devices/%d", id), token, time.UnixMilli(exp))
}

func (s *Server) handleDevicePause(w http.ResponseWriter, r *http.Request) {
	s.setDeviceStatus(w, r, "paused", "Teléfono pausado. No recibirá envíos hasta reanudarlo.")
}

func (s *Server) handleDeviceResume(w http.ResponseWriter, r *http.Request) {
	s.setDeviceStatus(w, r, "active", "Teléfono reanudado.")
}

func (s *Server) setDeviceStatus(w http.ResponseWriter, r *http.Request, status, okMsg string) {
	id, err := pathID(r)
	if err != nil {
		s.notFound(w, r)
		return
	}
	back := "/devices/" + strconv.FormatInt(id, 10)
	if _, err := s.st.SetDeviceStatus(r.Context(), id, status); err != nil {
		s.redirectErr(w, r, back, "No se pudo cambiar el estado del teléfono.")
		return
	}
	s.redirectOK(w, r, back, okMsg)
}

func (s *Server) handleDeviceRevoke(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		s.notFound(w, r)
		return
	}
	if _, err := s.st.RevokeDevice(r.Context(), id); err != nil {
		s.redirectErr(w, r, "/devices/"+strconv.FormatInt(id, 10), "No se pudo revocar el teléfono.")
		return
	}
	s.pool.DisconnectDevice(id)
	s.redirectOK(w, r, "/devices", "Teléfono revocado. Su token ya no es válido.")
}

func (s *Server) handleSimUpdate(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		s.notFound(w, r)
		return
	}
	ctx := r.Context()
	sim, err := s.st.GetSim(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "error interno", http.StatusInternalServerError)
		return
	}
	back := "/devices/" + strconv.FormatInt(sim.DeviceID, 10)
	dailyLimit, err := strconv.Atoi(strings.TrimSpace(r.PostFormValue("daily_limit")))
	if err != nil {
		s.redirectErr(w, r, back, "El límite diario de la SIM debe ser un número entero.")
		return
	}
	minInterval, err := strconv.Atoi(strings.TrimSpace(r.PostFormValue("min_interval_seconds")))
	if err != nil {
		s.redirectErr(w, r, back, "El intervalo mínimo debe ser un número entero de segundos.")
		return
	}
	var costSaldo *float64
	if raw := strings.TrimSpace(r.PostFormValue("sms_cost_saldo_override")); raw != "" {
		v, err := parseDecimal(raw)
		if err != nil {
			s.redirectErr(w, r, back, "El precio del SMS en saldo debe ser un número.")
			return
		}
		costSaldo = &v
	}
	var saldoCUP *float64
	if raw := strings.TrimSpace(r.PostFormValue("saldo_price_cup_override")); raw != "" {
		v, err := parseDecimal(raw)
		if err != nil {
			s.redirectErr(w, r, back, "El valor del saldo en CUP debe ser un número.")
			return
		}
		saldoCUP = &v
	}
	var titular *int64
	if raw := strings.TrimSpace(r.PostFormValue("titular_app_id")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			s.redirectErr(w, r, back, "App titular inválida.")
			return
		}
		titular = &v
	}
	_, err = s.st.UpdateSim(ctx, id, store.SimUpdate{
		PhoneNumber:           r.PostFormValue("phone_number"),
		IsActive:              r.PostForm.Has("is_active"),
		DailyLimit:            dailyLimit,
		MinIntervalSeconds:    minInterval,
		SMSCostSaldoOverride:  costSaldo,
		SaldoPriceCUPOverride: saldoCUP,
		TitularAppID:          titular,
	})
	if err != nil {
		msg := err.Error()
		if errors.Is(err, store.ErrConflict) {
			msg = "Ese número de SIM ya está registrado en otro teléfono."
		}
		s.redirectErr(w, r, back, msg)
		return
	}
	s.redirectOK(w, r, back, fmt.Sprintf("SIM %d actualizada.", sim.Slot+1))
}

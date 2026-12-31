package web

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Rolandoepdw/open_cuotp/internal/otp"
)

// TF formats times and numbers for templates using the configured timezone.
type TF struct {
	Loc *time.Location
	Now time.Time
}

func (f TF) loc() *time.Location {
	if f.Loc == nil {
		return time.UTC
	}
	return f.Loc
}

func (f TF) now() time.Time {
	if f.Now.IsZero() {
		return time.Now()
	}
	return f.Now
}

var esMonths = [...]string{"ene", "feb", "mar", "abr", "may", "jun", "jul", "ago", "sep", "oct", "nov", "dic"}

func (f TF) date(t time.Time, withTime, withSeconds bool) string {
	t = t.In(f.loc())
	month := esMonths[int(t.Month())-1]
	year := ""
	if t.Year() != f.now().In(f.loc()).Year() {
		year = fmt.Sprintf(" %d", t.Year())
	}
	if !withTime {
		return fmt.Sprintf("%02d %s%s", t.Day(), month, year)
	}
	if withSeconds {
		return fmt.Sprintf("%02d %s%s · %02d:%02d:%02d", t.Day(), month, year, t.Hour(), t.Minute(), t.Second())
	}
	return fmt.Sprintf("%02d %s%s · %02d:%02d", t.Day(), month, year, t.Hour(), t.Minute())
}

// DT formats epoch milliseconds as "02 ene · 15:04".
func (f TF) DT(ms int64) string {
	if ms <= 0 {
		return "—"
	}
	return f.date(time.UnixMilli(ms), true, false)
}

// Full formats epoch milliseconds as "02 ene 2026 · 15:04:05".
func (f TF) Full(ms int64) string {
	if ms <= 0 {
		return "—"
	}
	return f.date(time.UnixMilli(ms), true, true)
}

// Date formats epoch milliseconds as "02 ene 2026".
func (f TF) Date(ms int64) string {
	if ms <= 0 {
		return "—"
	}
	return f.date(time.UnixMilli(ms), false, false)
}

// DTPtr formats a nullable timestamp.
func (f TF) DTPtr(p *int64) string {
	if p == nil {
		return "—"
	}
	return f.DT(*p)
}

// FullPtr formats a nullable timestamp with seconds.
func (f TF) FullPtr(p *int64) string {
	if p == nil {
		return "—"
	}
	return f.Full(*p)
}

// Ago renders a relative time for a nullable timestamp.
func (f TF) Ago(p *int64) string {
	if p == nil || *p <= 0 {
		return "—"
	}
	ms := *p
	diff := f.now().Sub(time.UnixMilli(ms))
	if diff < 0 {
		return "ahora"
	}
	switch {
	case diff < time.Minute:
		s := int(diff.Seconds())
		if s < 2 {
			return "ahora"
		}
		return fmt.Sprintf("hace %d s", s)
	case diff < time.Hour:
		return fmt.Sprintf("hace %d min", int(diff.Minutes()))
	case diff < 24*time.Hour:
		return fmt.Sprintf("hace %d h", int(diff.Hours()))
	case diff < 7*24*time.Hour:
		return fmt.Sprintf("hace %d d", int(diff.Hours()/24))
	default:
		return f.DT(ms)
	}
}

// CUP formats a CUP amount.
func (f TF) CUP(v float64) string { return fmt.Sprintf("%.2f CUP", v) }

// CUPPtr formats a nullable CUP amount.
func (f TF) CUPPtr(p *float64) string {
	if p == nil {
		return "—"
	}
	return f.CUP(*p)
}

// CUPRaw formats a CUP amount without unit (for labels/placeholders with 2 decimals).
func (f TF) CUPRaw(v float64) string { return fmt.Sprintf("%.2f", v) }

// MoneyInput renders an editable money field with the full 4-decimal storage
// precision (trailing zeros trimmed) so submitting a form does not silently
// round 5.5556 to 5.56.
func (f TF) MoneyInput(v float64) string {
	s := strconv.FormatFloat(v, 'f', 4, 64)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	if s == "" || s == "-0" {
		return "0"
	}
	return s
}

// MoneyInputPtr is MoneyInput for an optional override (empty when nil).
func (f TF) MoneyInputPtr(p *float64) string {
	if p == nil {
		return ""
	}
	return f.MoneyInput(*p)
}

// Saldo formats a saldo amount.
func (f TF) Saldo(v float64) string { return fmt.Sprintf("%.2f saldo", v) }

// SaldoPtr formats a nullable saldo amount.
func (f TF) SaldoPtr(p *float64) string {
	if p == nil {
		return "—"
	}
	return f.Saldo(*p)
}

// FloatPtr formats a nullable float with 2 decimals.
func (f TF) FloatPtr(p *float64) string {
	if p == nil {
		return ""
	}
	return fmt.Sprintf("%.2f", *p)
}

// IntPtr formats a nullable int.
func (f TF) IntPtr(p *int) string {
	if p == nil {
		return ""
	}
	return strconv.Itoa(*p)
}

// BoolPtr reports whether a nullable bool is present and true.
func (f TF) BoolPtr(p *bool) bool {
	return p != nil && *p
}

// Int64Ptr formats a nullable int64.
func (f TF) Int64Ptr(p *int64) string {
	if p == nil {
		return ""
	}
	return strconv.FormatInt(*p, 10)
}

// StrPtr returns a nullable string or an empty string.
func (f TF) StrPtr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// Phone masks a phone number for list views.
func (f TF) Phone(p string) string { return otp.MaskPhone(p) }

// PhonePtr masks a nullable phone number.
func (f TF) PhonePtr(p *string) string {
	if p == nil || *p == "" {
		return "—"
	}
	return otp.MaskPhone(*p)
}

// PhoneFullPtr shows a full nullable phone number.
func (f TF) PhoneFullPtr(p *string) string {
	if p == nil || *p == "" {
		return "—"
	}
	return *p
}

// Rate renders a percentage with one decimal, or "—" when the denominator is 0.
func (f TF) Rate(num, den int) string {
	if den <= 0 {
		return "—"
	}
	s := strconv.FormatFloat(float64(num)*100/float64(den), 'f', 1, 64)
	s = strings.TrimSuffix(s, ".0")
	return s + " %"
}

// Duration renders seconds in a compact human form ("5 min", "90 s", "2 h").
func (f TF) Duration(seconds int) string {
	switch {
	case seconds <= 0:
		return "0 s"
	case seconds%3600 == 0:
		return fmt.Sprintf("%d h", seconds/3600)
	case seconds%60 == 0:
		return fmt.Sprintf("%d min", seconds/60)
	default:
		return fmt.Sprintf("%d s", seconds)
	}
}

// PlusPrefixes renders configured prefixes separated by a middle dot.
func (f TF) PlusPrefixes(raw string) string {
	parts := otp.ParsePrefixes(raw)
	return strings.Join(parts, " · ")
}

// TodayLabel renders the current local date and time for the top bar.
func (f TF) TodayLabel() string {
	now := f.now().In(f.loc())
	return fmt.Sprintf("%02d %s · %02d:%02d", now.Day(), esMonths[int(now.Month())-1], now.Hour(), now.Minute())
}

// Package otp contains pure OTP, token, phone and SMS-template helpers.
// No database or network access lives here.
package otp

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
)

const (
	CodeAlphabetDigits = "0123456789"
	pairingAlphabet    = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
)

var (
	phoneRe   = regexp.MustCompile(`^\+[1-9]\d{7,14}$`)
	purposeRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
)

// GenerateCode returns a cryptographically uniform numeric code.
func GenerateCode(digits int) (string, error) {
	if digits < 4 || digits > 8 {
		return "", fmt.Errorf("code digits out of range: %d", digits)
	}
	const limit = 250 // largest multiple of 10 <= 255
	out := make([]byte, 0, digits)
	buf := make([]byte, 32)
	for len(out) < digits {
		if _, err := io.ReadFull(rand.Reader, buf); err != nil {
			return "", err
		}
		for _, b := range buf {
			if b >= limit {
				continue
			}
			out = append(out, '0'+b%10)
			if len(out) == digits {
				break
			}
		}
	}
	return string(out), nil
}

// ValidCodeFormat reports whether code is exactly digits decimal digits.
func ValidCodeFormat(code string, digits int) bool {
	if len(code) != digits {
		return false
	}
	for i := 0; i < len(code); i++ {
		if code[i] < '0' || code[i] > '9' {
			return false
		}
	}
	return true
}

func hmacKey(secret []byte) []byte {
	h := sha256.New()
	h.Write(secret)
	h.Write([]byte("otp-hmac-v1"))
	return h.Sum(nil)
}

func aesKey(secret []byte) []byte {
	h := sha256.New()
	h.Write(secret)
	h.Write([]byte("otp-seal-v1"))
	return h.Sum(nil)
}

// HashCode returns a hex HMAC-SHA256 binding the code to the request id.
func HashCode(secret []byte, requestID, code string) string {
	m := hmac.New(sha256.New, hmacKey(secret))
	m.Write([]byte(requestID))
	m.Write([]byte{0})
	m.Write([]byte(code))
	return hex.EncodeToString(m.Sum(nil))
}

// ConstantTimeEqual compares two hex digests without leaking timing.
func ConstantTimeEqual(a, b string) bool {
	return hmac.Equal([]byte(a), []byte(b))
}

// SealCode encrypts the plaintext code with AES-256-GCM bound to requestID.
func SealCode(secret []byte, requestID, code string) (string, error) {
	block, err := aes.NewCipher(aesKey(secret))
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	ct := gcm.Seal(nil, nonce, []byte(code), []byte(requestID))
	raw := append(nonce, ct...)
	return base64.RawStdEncoding.EncodeToString(raw), nil
}

// OpenCode decrypts a sealed code. It fails if the request binding differs.
func OpenCode(secret []byte, requestID, sealed string) (string, error) {
	raw, err := base64.RawStdEncoding.DecodeString(sealed)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(aesKey(secret))
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(raw) < gcm.NonceSize() {
		return "", errors.New("sealed code too short")
	}
	nonce, ct := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	pt, err := gcm.Open(nil, nonce, ct, []byte(requestID))
	if err != nil {
		return "", err
	}
	return string(pt), nil
}

// NormalizePhone converts common formatting to E.164 (+digits). It accepts
// an optional 00 international prefix.
func NormalizePhone(raw string) (string, error) {
	var b strings.Builder
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "00") {
		s = "+" + strings.TrimPrefix(s, "00")
	}
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9', r == '+':
			b.WriteRune(r)
		case r == ' ', r == '-', r == '(', r == ')', r == '.', r == '\t':
			// formatting stripped
		default:
			return "", fmt.Errorf("phone contains invalid character %q", r)
		}
	}
	phone := b.String()
	if !phoneRe.MatchString(phone) {
		return "", errors.New("phone must be E.164 like +5355551234")
	}
	return phone, nil
}

// AllowedByPrefixes reports whether phone starts with one of the configured
// prefixes. Empty prefix list rejects everything.
func AllowedByPrefixes(phone string, prefixes []string) bool {
	for _, p := range prefixes {
		p = strings.TrimSpace(p)
		if p != "" && strings.HasPrefix(phone, p) {
			return true
		}
	}
	return false
}

// ParsePrefixes splits a comma-separated prefix list.
func ParsePrefixes(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	seen := map[string]bool{}
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if !strings.HasPrefix(p, "+") {
			p = "+" + p
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// MaskPhone hides the middle of an E.164 number for logs and lists.
func MaskPhone(phone string) string {
	if len(phone) <= 6 {
		if len(phone) <= 2 {
			return strings.Repeat("*", len(phone))
		}
		return phone[:1] + strings.Repeat("*", len(phone)-2) + phone[len(phone)-1:]
	}
	return phone[:4] + strings.Repeat("*", len(phone)-8) + phone[len(phone)-4:]
}

// ValidPurpose reports whether purpose is a safe slug.
func ValidPurpose(p string) bool { return purposeRe.MatchString(p) }

// --- SMS template rules -----------------------------------------------------

// gsm7Basic is the GSM 03.38 default alphabet without extension-table chars.
// Characters outside it (á, í, ó, ú, emoji, €, curly braces...) are rejected so
// every SMS fits one 160-character GSM-7 segment.
const gsm7Basic = "@£$¥èéùìòÇ\nØø\rÅåΔ_ΦΓΛΩΠΨΣΘΞÆæßÉ !\"#¤%&'()*+,-./0123456789:;<=>?¡ABCDEFGHIJKLMNOPQRSTUVWXYZÄÖÑÜ§¿abcdefghijklmnopqrstuvwxyzäöñüà"

var gsm7Set = func() map[rune]bool {
	m := make(map[rune]bool, len(gsm7Basic))
	for _, r := range gsm7Basic {
		m[r] = true
	}
	return m
}()

const (
	placeholderCode    = "{code}"
	placeholderMinutes = "{minutes}"
	maxSMSSegment      = 160
)

// ValidateRenderedText checks that a rendered SMS fits one GSM-7 segment.
func ValidateRenderedText(text string) error {
	if text == "" {
		return errors.New("el SMS no puede estar vacío")
	}
	n := 0
	for _, r := range text {
		if !gsm7Set[r] {
			return fmt.Errorf("carácter no permitido para SMS de 1 segmento GSM-7: %q", r)
		}
		n++
	}
	if n > maxSMSSegment {
		return fmt.Errorf("el SMS ocupa %d caracteres y el máximo es %d (1 segmento)", n, maxSMSSegment)
	}
	return nil
}

// RenderTemplate replaces {code} and {minutes} and validates the result.
func RenderTemplate(body, code string, minutes int) (string, error) {
	if minutes < 1 {
		minutes = 1
	}
	out := strings.ReplaceAll(body, placeholderCode, code)
	out = strings.ReplaceAll(out, placeholderMinutes, strconv.Itoa(minutes))
	if err := ValidateRenderedText(out); err != nil {
		return "", err
	}
	return out, nil
}

// ValidateTemplate checks placeholders and validates the rendered SMS against
// the effective code digits and TTL minutes for the app. Store calls it both
// when saving a template and when changing settings/app overrides that could
// make an existing template exceed one GSM-7 segment.
func ValidateTemplate(body string, codeDigits, minutes int) error {
	body = strings.TrimSpace(body)
	if body == "" {
		return errors.New("la plantilla no puede estar vacía")
	}
	if !strings.Contains(body, placeholderCode) {
		return errors.New("la plantilla debe incluir {code}")
	}
	rest := strings.ReplaceAll(body, placeholderCode, "")
	rest = strings.ReplaceAll(rest, placeholderMinutes, "")
	if strings.ContainsAny(rest, "{}") {
		return errors.New("solo se permiten los marcadores {code} y {minutes}")
	}
	if codeDigits < 4 || codeDigits > 8 {
		return errors.New("la longitud del código debe estar entre 4 y 8 dígitos")
	}
	if minutes < 1 || minutes > 60 {
		return errors.New("la vigencia debe estar entre 1 y 60 minutos")
	}
	_, err := RenderTemplate(body, strings.Repeat("0", codeDigits), minutes)
	return err
}

// --- Random identifiers and tokens -----------------------------------------

func randomBytes(n int) ([]byte, error) {
	b := make([]byte, n)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return nil, err
	}
	return b, nil
}

// NewID returns prefix_<24 hex chars>.
func NewID(prefix string) string {
	b, err := randomBytes(12)
	if err != nil {
		panic("crypto/rand unavailable: " + err.Error())
	}
	return prefix + "_" + hex.EncodeToString(b)
}

// HashToken returns the hex SHA-256 of an API/device/session token.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// GenerateAPIKey returns the plaintext key, a UI hint and its SHA-256 hash.
func GenerateAPIKey() (plain, hint, hash string) {
	b, err := randomBytes(32)
	if err != nil {
		panic(err)
	}
	plain = "ocp_live_" + base64.RawURLEncoding.EncodeToString(b)
	if len(plain) > 6 {
		hint = "…" + plain[len(plain)-6:]
	}
	return plain, hint, HashToken(plain)
}

// GenerateDeviceToken returns a device bearer token and its hash.
func GenerateDeviceToken() (plain, hash string) {
	b, err := randomBytes(32)
	if err != nil {
		panic(err)
	}
	plain = "ocp_dev_" + base64.RawURLEncoding.EncodeToString(b)
	return plain, HashToken(plain)
}

// GenerateSessionToken returns a random cookie token and its hash.
func GenerateSessionToken() (plain, hash string) {
	b, err := randomBytes(32)
	if err != nil {
		panic(err)
	}
	plain = base64.RawURLEncoding.EncodeToString(b)
	return plain, HashToken(plain)
}

// GenerateCSRFToken returns a random CSRF token.
func GenerateCSRFToken() string {
	b, err := randomBytes(24)
	if err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// GeneratePairingCode returns a formatted pairing code (XXXX-XXXX) and its
// canonical normalized form. It deliberately does not hash the code: callers
// must use HashPairingCodeWithSecret so the stored verifier is keyed (SEC-11).
func GeneratePairingCode() (formatted, canonical string) {
	b, err := randomBytes(8)
	if err != nil {
		panic(err)
	}
	chars := make([]byte, 8)
	for i, v := range b {
		chars[i] = pairingAlphabet[int(v)%len(pairingAlphabet)]
	}
	canonical = string(chars)
	formatted = canonical[:4] + "-" + canonical[4:]
	return formatted, canonical
}

// NormalizePairingCode strips formatting and upper-cases user input.
func NormalizePairingCode(input string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(input)) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func pairingKey(secret []byte) []byte {
	h := sha256.New()
	h.Write(secret)
	h.Write([]byte("pairing-hmac-v1"))
	return h.Sum(nil)
}

// HashPairingCodeWithSecret returns a keyed HMAC-SHA256 verifier for a pairing
// code. A stolen database copy without the external master secret cannot
// brute-force the 40-bit code offline.
func HashPairingCodeWithSecret(secret []byte, input string) string {
	m := hmac.New(sha256.New, pairingKey(secret))
	m.Write([]byte(NormalizePairingCode(input)))
	return hex.EncodeToString(m.Sum(nil))
}

// DecodeMasterSecret parses OTP_SECRET (base64 standard/URL, padded or raw)
// and requires exactly 32 bytes of key material.
func DecodeMasterSecret(encoded string) ([]byte, error) {
	s := strings.TrimSpace(encoded)
	if s == "" {
		return nil, errors.New("OTP_SECRET vacío")
	}
	encodings := []*base64.Encoding{
		base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding,
	}
	for _, enc := range encodings {
		if raw, err := enc.DecodeString(s); err == nil {
			if len(raw) != 32 {
				return nil, fmt.Errorf("OTP_SECRET debe decodificar a 32 bytes (tiene %d)", len(raw))
			}
			return raw, nil
		}
	}
	return nil, errors.New("OTP_SECRET debe ser base64 válido de 32 bytes")
}

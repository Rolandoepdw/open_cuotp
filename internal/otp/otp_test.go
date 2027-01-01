package otp

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestGenerateCodeDigits(t *testing.T) {
	for _, digits := range []int{4, 6, 8} {
		code, err := GenerateCode(digits)
		if err != nil {
			t.Fatalf("GenerateCode(%d): %v", digits, err)
		}
		if len(code) != digits {
			t.Fatalf("len=%d want %d (%q)", len(code), digits, code)
		}
		if !ValidCodeFormat(code, digits) {
			t.Fatalf("code %q is not all digits", code)
		}
	}
	if _, err := GenerateCode(3); err == nil {
		t.Fatal("expected error for digits < 4")
	}
	if _, err := GenerateCode(9); err == nil {
		t.Fatal("expected error for digits > 8")
	}
}

func TestHashAndSealCode(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	h1 := HashCode(secret, "otp_1", "123456")
	h2 := HashCode(secret, "otp_2", "123456")
	if h1 == h2 {
		t.Fatal("hash must bind request id")
	}
	if !ConstantTimeEqual(h1, HashCode(secret, "otp_1", "123456")) {
		t.Fatal("hash must be stable")
	}
	if ConstantTimeEqual(h1, HashCode(secret, "otp_1", "123457")) {
		t.Fatal("hash must bind code")
	}

	sealed, err := SealCode(secret, "otp_1", "482910")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sealed, "482910") {
		t.Fatal("ciphertext leaks plaintext")
	}
	got, err := OpenCode(secret, "otp_1", sealed)
	if err != nil || got != "482910" {
		t.Fatalf("OpenCode = %q, %v", got, err)
	}
	if _, err := OpenCode(secret, "otp_other", sealed); err == nil {
		t.Fatal("expected decryption failure for other request id")
	}
	if _, err := OpenCode([]byte("another-secret-another-secret-xx"), "otp_1", sealed); err == nil {
		t.Fatal("expected decryption failure for other secret")
	}
}

func TestNormalizePhone(t *testing.T) {
	cases := map[string]string{
		"+53 5555-1234":  "+5355551234",
		"0053 5555 1234": "+5355551234",
		"(+53) 55551234": "+5355551234",
	}
	for in, want := range cases {
		got, err := NormalizePhone(in)
		if err != nil || got != want {
			t.Fatalf("NormalizePhone(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "12345", "+0123456789", "+53abc", "53-5555-1234"} {
		if _, err := NormalizePhone(bad); err == nil {
			t.Fatalf("NormalizePhone(%q) should fail", bad)
		}
	}
}

func TestPrefixesAndMasking(t *testing.T) {
	prefixes := ParsePrefixes(" +535 , +53, +535, ")
	if len(prefixes) != 2 || prefixes[0] != "+535" || prefixes[1] != "+53" {
		t.Fatalf("unexpected prefixes: %#v", prefixes)
	}
	if !AllowedByPrefixes("+5355551234", []string{"+535"}) {
		t.Fatal("+535 prefix should match")
	}
	if AllowedByPrefixes("+5355551234", []string{"+53x"}) {
		t.Fatal("invalid prefix should not match")
	}
	if got := MaskPhone("+5355551234"); got != "+535***1234" {
		t.Fatalf("MaskPhone = %q", got)
	}
}

func TestTemplateValidationAndRendering(t *testing.T) {
	valid := "OpenCuOTP: tu codigo es {code}. Vence en {minutes} min."
	if err := ValidateTemplate(valid, 6, 5); err != nil {
		t.Fatalf("valid template rejected: %v", err)
	}
	rendered, err := RenderTemplate(valid, "482910", 5)
	if err != nil {
		t.Fatal(err)
	}
	if rendered != "OpenCuOTP: tu codigo es 482910. Vence en 5 min." {
		t.Fatalf("rendered = %q", rendered)
	}
	bad := []string{
		"",
		"Sin codigo",
		"Tu código es {code}",
		"Tu codigo es {code} {otro}",
		"Tu codigo es {code} ó",
		strings.Repeat("x", 160) + "{code}",
	}
	for _, body := range bad {
		if err := ValidateTemplate(body, 6, 5); err == nil {
			t.Fatalf("template should be rejected: %q", body)
		}
	}
	// Unknown placeholder must be rejected even when rendered sample would hide it.
	if err := ValidateTemplate("Codigo {code} {unknown}", 6, 5); err == nil {
		t.Fatal("unknown placeholder should be rejected")
	}
	// GSM-7 extended/accents not allowed in single-segment templates.
	if err := ValidateRenderedText("Euro €"); err == nil {
		t.Fatal("euro sign should be rejected")
	}
	// A 160-char ASCII body with a 6-digit code fits exactly.
	body := strings.Repeat("a", 154) + "{code}"
	if err := ValidateTemplate(body, 6, 5); err != nil {
		t.Fatalf("160-char template should fit: %v", err)
	}
	body161 := strings.Repeat("a", 155) + "{code}"
	if err := ValidateTemplate(body161, 6, 5); err == nil {
		t.Fatal("161-char rendered SMS should be rejected")
	}
}

func TestTokensAndPairingCodes(t *testing.T) {
	plain, hint, hash := GenerateAPIKey()
	if !strings.HasPrefix(plain, "ocp_live_") || len(plain) < 30 {
		t.Fatalf("unexpected api key: %q", plain)
	}
	if hint != "…"+plain[len(plain)-6:] {
		t.Fatalf("hint = %q", hint)
	}
	if HashToken(plain) != hash {
		t.Fatal("hash mismatch")
	}
	if _, _, hash2 := GenerateAPIKey(); hash2 == hash {
		t.Fatal("keys must be unique")
	}

	tok, tokHash := GenerateDeviceToken()
	if !strings.HasPrefix(tok, "ocp_dev_") || HashToken(tok) != tokHash {
		t.Fatal("bad device token")
	}

	formatted, canonical := GeneratePairingCode()
	if len(formatted) != 9 || formatted[4] != '-' {
		t.Fatalf("formatted code = %q", formatted)
	}
	if NormalizePairingCode(" "+strings.ToLower(formatted[:4])+" "+formatted[5:]+" ") != canonical {
		t.Fatal("normalization mismatch")
	}
	secret := []byte("01234567890123456789012345678901")
	if HashPairingCodeWithSecret(secret, formatted) != HashPairingCodeWithSecret(secret, " "+strings.ToLower(formatted[:4])+" "+formatted[5:]+" ") {
		t.Fatal("pairing hash mismatch")
	}
	if HashPairingCodeWithSecret(secret, formatted) == HashPairingCodeWithSecret([]byte("another-secret-0123456789012345"), formatted) {
		t.Fatal("pairing hash must depend on the secret")
	}
	if _, err := DecodeMasterSecret("not-base64!!"); err == nil {
		t.Fatal("invalid OTP_SECRET must fail")
	}
	valid := base64.RawStdEncoding.EncodeToString(secret)
	if got, err := DecodeMasterSecret(valid); err != nil || string(got) != string(secret) {
		t.Fatalf("DecodeMasterSecret failed: %v", err)
	}
	if _, err := DecodeMasterSecret(base64.StdEncoding.EncodeToString([]byte("short"))); err == nil {
		t.Fatal("short OTP_SECRET must fail")
	}
	if NewID("otp") == NewID("otp") || !strings.HasPrefix(NewID("otp"), "otp_") {
		t.Fatal("NewID should be unique with prefix")
	}
	if ValidPurpose("login") != true || ValidPurpose("Login") || ValidPurpose("con espacio") || ValidPurpose("") {
		t.Fatal("purpose validation wrong")
	}
}

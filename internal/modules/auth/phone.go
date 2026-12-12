package auth

import (
	"regexp"
	"strings"
)

// country is a country PaySplit operates in.
type country struct {
	dialCode string
	// mobile matches the national significant number of a mobile line.
	mobile *regexp.Regexp
	// trunk is the national prefix dialled before it, such as "0".
	trunk string
}

// countries maps ISO 3166-1 alpha-2 codes to their phone rules.
var countries = map[string]country{
	// Nigerian mobile numbers: 070x, 080x, 081x, 090x and 091x ranges.
	"NG": {dialCode: "234", mobile: regexp.MustCompile(`^[789][01][0-9]{8}$`), trunk: "0"},
}

var phoneNoise = strings.NewReplacer(" ", "", "-", "", "(", "", ")", "", ".", "")

// normalizePhone returns the E.164 form of raw for the country, accepting
// the national form with the trunk prefix, the international form with or
// without "+", and ignoring spaces, dashes, dots and brackets.
func normalizePhone(code, raw string) (string, bool) {
	c, ok := countries[code]
	if !ok || len(raw) > 32 {
		return "", false
	}
	n := phoneNoise.Replace(strings.TrimSpace(raw))
	switch {
	case strings.HasPrefix(n, "+"+c.dialCode):
		n = n[1+len(c.dialCode):]
	case strings.HasPrefix(n, "00"+c.dialCode):
		n = n[2+len(c.dialCode):]
	case strings.HasPrefix(n, c.dialCode) && len(n) > len(c.dialCode)+len(c.trunk)+8:
		n = n[len(c.dialCode):]
	case c.trunk != "" && strings.HasPrefix(n, c.trunk):
		n = n[len(c.trunk):]
	default:
		return "", false
	}
	if !c.mobile.MatchString(n) {
		return "", false
	}
	return "+" + c.dialCode + n, true
}

// maskPhone keeps the country code and the last four digits of an E.164
// number, such as +234******4567.
func maskPhone(e164 string) string {
	if len(e164) <= 4 {
		return e164
	}
	prefix := ""
	for _, c := range countries {
		if strings.HasPrefix(e164, "+"+c.dialCode) {
			prefix = "+" + c.dialCode
			break
		}
	}
	if len(e164)-len(prefix) < 4 {
		prefix = ""
	}
	return prefix + strings.Repeat("*", len(e164)-len(prefix)-4) + e164[len(e164)-4:]
}

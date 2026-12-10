package review

import (
	"fmt"
	"math"
	"math/big"
	"strings"
)

// RateScale is the fixed-point scale for FX rates (6 decimal places, 1.0 = 1_000_000).
const RateScale int64 = 1_000_000

var currencyMinorDigits = map[string]int{
	"CNY": 2,
	"USD": 2,
	"HKD": 2,
	"EUR": 2,
	"GBP": 2,
	"SGD": 2,
	"AUD": 2,
	"CAD": 2,
	"CHF": 2,
	"TWD": 2,
	"JPY": 0,
	"KRW": 0,
}

var currencyAliases = map[string]string{
	"RMB":  "CNY",
	"CNH":  "CNY",
	"人民币":  "CNY",
	"元":    "CNY",
	"块":    "CNY",
	"美元":   "USD",
	"美金":   "USD",
	"US$":  "USD",
	"港币":   "HKD",
	"港元":   "HKD",
	"HK$":  "HKD",
	"欧元":   "EUR",
	"英镑":   "GBP",
	"日元":   "JPY",
	"日圆":   "JPY",
	"新币":   "SGD",
	"新加坡元": "SGD",
	"澳元":   "AUD",
	"加元":   "CAD",
	"瑞郎":   "CHF",
	"台币":   "TWD",
	"新台币":  "TWD",
	"韩元":   "KRW",
}

// CurrencyMinorDigits returns the number of decimal digits for a currency's minor unit.
func CurrencyMinorDigits(currency string) int {
	code := NormalizeCurrency(currency)
	if d, ok := currencyMinorDigits[code]; ok {
		return d
	}
	return 2
}

// NormalizeCurrency standardizes currency codes and common Chinese aliases.
func NormalizeCurrency(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "CNY"
	}
	if mapped, ok := currencyAliases[s]; ok {
		return mapped
	}
	upper := strings.ToUpper(s)
	if mapped, ok := currencyAliases[upper]; ok {
		return mapped
	}
	return upper
}

// pow10BigInt returns 10^n as *big.Int.
func pow10BigInt(n int) *big.Int {
	if n <= 0 {
		return big.NewInt(1)
	}
	res := big.NewInt(1)
	ten := big.NewInt(10)
	for i := 0; i < n; i++ {
		res.Mul(res, ten)
	}
	return res
}

// RoundHalfUp rounds a rational number to the nearest integer using half-away-from-zero rounding.
func RoundHalfUp(r *big.Rat) int64 {
	v, err := RoundHalfUpChecked(r)
	if err != nil {
		if r != nil && r.Sign() < 0 {
			return math.MinInt64
		}
		return math.MaxInt64
	}
	return v
}

// RoundHalfUpChecked rounds a rational number using half-away-from-zero and rejects int64 overflow.
func RoundHalfUpChecked(r *big.Rat) (int64, error) {
	if r == nil || r.Sign() == 0 {
		return 0, nil
	}
	neg := r.Sign() < 0
	absRat := new(big.Rat).Abs(r)

	num := absRat.Num()
	den := absRat.Denom()
	q, rem := new(big.Int).QuoRem(num, den, new(big.Int))

	// If 2 * rem >= den, round up
	twoRem := new(big.Int).Lsh(rem, 1)
	if twoRem.Cmp(den) >= 0 {
		q.Add(q, big.NewInt(1))
	}
	if neg {
		q.Neg(q)
	}
	if !q.IsInt64() {
		return 0, fmt.Errorf("numeric value overflows int64")
	}
	return q.Int64(), nil
}

// isPlainDecimal validates standard plain decimal syntax (no fractions like "1/3" or scientific notation like "1e100").
func isPlainDecimal(s string) bool {
	if len(s) == 0 || len(s) > 32 {
		return false
	}
	i := 0
	if s[0] == '+' || s[0] == '-' {
		i = 1
	}
	if i >= len(s) {
		return false
	}
	hasDigit := false
	hasDot := false
	for ; i < len(s); i++ {
		ch := s[i]
		if ch >= '0' && ch <= '9' {
			hasDigit = true
		} else if ch == '.' && !hasDot {
			hasDot = true
		} else {
			return false
		}
	}
	return hasDigit
}

// ParseDecimalToMinor parses a decimal string (e.g., "12345.67", "-500") into currency minor units
// using exact rational arithmetic and half-up rounding.
func ParseDecimalToMinor(input string, currency string) (int64, error) {
	cleaned := strings.TrimSpace(strings.ReplaceAll(input, ",", ""))
	if cleaned == "" {
		return 0, fmt.Errorf("empty amount")
	}
	if !isPlainDecimal(cleaned) {
		return 0, fmt.Errorf("invalid decimal amount %q", input)
	}
	r, ok := new(big.Rat).SetString(cleaned)
	if !ok {
		return 0, fmt.Errorf("invalid decimal amount %q", input)
	}
	digits := CurrencyMinorDigits(currency)
	scale := new(big.Rat).SetInt(pow10BigInt(digits))
	scaled := new(big.Rat).Mul(r, scale)
	return RoundHalfUpChecked(scaled)
}

// ParseRateToMicro parses a positive decimal FX rate string into fixed-point micro units (1e6).
func ParseRateToMicro(input string) (int64, error) {
	cleaned := strings.TrimSpace(strings.ReplaceAll(input, ",", ""))
	if cleaned == "" {
		return 0, fmt.Errorf("empty exchange rate")
	}
	if !isPlainDecimal(cleaned) {
		return 0, fmt.Errorf("invalid exchange rate %q", input)
	}
	r, ok := new(big.Rat).SetString(cleaned)
	if !ok {
		return 0, fmt.Errorf("invalid exchange rate %q", input)
	}
	if r.Sign() <= 0 {
		return 0, fmt.Errorf("exchange rate must be positive")
	}
	scaled := new(big.Rat).Mul(r, big.NewRat(RateScale, 1))
	val, err := RoundHalfUpChecked(scaled)
	if err != nil {
		return 0, fmt.Errorf("exchange rate overflow")
	}
	if val <= 0 {
		return 0, fmt.Errorf("exchange rate too small")
	}
	return val, nil
}

// ConvertMinor converts an amount in fromCurrency minor units to toCurrency minor units
// using a fixed-point FX rate (fromCurrency -> toCurrency) with exact rational math and half-up rounding.
func ConvertMinor(amountMinor int64, fromCurrency, toCurrency string, rateMicro int64) (int64, error) {
	from := NormalizeCurrency(fromCurrency)
	to := NormalizeCurrency(toCurrency)
	if from == to {
		return amountMinor, nil
	}
	if rateMicro <= 0 {
		return 0, fmt.Errorf("invalid exchange rate %d for %s->%s", rateMicro, from, to)
	}
	fromDigits := CurrencyMinorDigits(from)
	toDigits := CurrencyMinorDigits(to)

	// result_minor = amountMinor * rateMicro * 10^toDigits / (10^fromDigits * RateScale)
	num := new(big.Int).SetInt64(amountMinor)
	num.Mul(num, big.NewInt(rateMicro))
	num.Mul(num, pow10BigInt(toDigits))

	den := pow10BigInt(fromDigits)
	den.Mul(den, big.NewInt(RateScale))

	rat := new(big.Rat).SetFrac(num, den)
	return RoundHalfUpChecked(rat)
}

// FormatMinorPlain formats minor units into a plain decimal string without grouping (e.g., "12345.67").
func FormatMinorPlain(minor int64, currency string) string {
	digits := CurrencyMinorDigits(currency)
	if digits == 0 {
		return fmt.Sprintf("%d", minor)
	}
	neg := minor < 0
	var absVal uint64
	if neg {
		if minor == math.MinInt64 {
			absVal = uint64(math.MaxInt64) + 1
		} else {
			absVal = uint64(-minor)
		}
	} else {
		absVal = uint64(minor)
	}
	divisor := uint64(1)
	for i := 0; i < digits; i++ {
		divisor *= 10
	}
	whole := absVal / divisor
	frac := absVal % divisor
	sign := ""
	if neg {
		sign = "-"
	}
	return fmt.Sprintf("%s%d.%0*d", sign, whole, digits, frac)
}

// FormatRateMicro formats a fixed-point FX rate (1e6 scale) without unnecessary trailing zeros.
func FormatRateMicro(rateMicro int64) string {
	if rateMicro <= 0 {
		return ""
	}
	whole := rateMicro / RateScale
	frac := rateMicro % RateScale
	if frac == 0 {
		return fmt.Sprintf("%d", whole)
	}
	fracStr := strings.TrimRight(fmt.Sprintf("%06d", frac), "0")
	return fmt.Sprintf("%d.%s", whole, fracStr)
}

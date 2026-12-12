// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma

import (
	"encoding/json"
	"math"
	"math/big"
	"strconv"
	"strings"
)

// decimalNumber represents sign * digits * 10^exponent. Nonzero digits have
// neither leading nor trailing zeroes. The exponent is never expanded, keeping
// work proportional to the supplied number even for extreme JSON exponents.
type decimalNumber struct {
	sign        int
	digits      string
	exp64       int64
	bigExponent *big.Int
}

func parseDecimal(text string, coercing bool) (decimalNumber, bool) {
	sign, intPart, fracPart, expPart, ok := scanDecimalParts(text, coercing)
	if !ok {
		return decimalNumber{}, false
	}
	return buildDecimalNumber(sign, intPart, fracPart, expPart)
}

func scanDecimalParts(text string, coercing bool) (sign int, intPart string, fracPart string, expPart string, ok bool) {
	n := len(text)
	if n == 0 {
		return 0, "", "", "", false
	}
	i := 0
	sign = 1
	if text[i] == '-' {
		sign = -1
		i++
	} else if coercing && text[i] == '+' {
		i++
	}

	intStart := i
	i, ok = scanDecimalIntPart(text, i, coercing)
	if !ok {
		return 0, "", "", "", false
	}
	intPart = text[intStart:i]

	if i < n && text[i] == '.' {
		i++
		fracStart := i
		for i < n && text[i] >= '0' && text[i] <= '9' {
			i++
		}
		fracPart = text[fracStart:i]
		if !coercing && len(fracPart) == 0 {
			return 0, "", "", "", false
		}
	}
	if len(intPart)+len(fracPart) == 0 {
		return 0, "", "", "", false
	}

	if i < n && (text[i] == 'e' || text[i] == 'E') {
		i++
		expStart := i
		if i < n && (text[i] == '+' || text[i] == '-') {
			i++
		}
		digitStart := i
		for i < n && text[i] >= '0' && text[i] <= '9' {
			i++
		}
		if i == digitStart {
			return 0, "", "", "", false
		}
		expPart = text[expStart:i]
	}
	if i != n {
		return 0, "", "", "", false
	}
	return sign, intPart, fracPart, expPart, true
}

func scanDecimalIntPart(text string, i int, coercing bool) (int, bool) {
	n := len(text)
	if coercing {
		for i < n && text[i] >= '0' && text[i] <= '9' {
			i++
		}
		return i, true
	}
	if i >= n {
		return i, false
	}
	if text[i] == '0' {
		return i + 1, true
	}
	if text[i] < '1' || text[i] > '9' {
		return i, false
	}
	for i < n && text[i] >= '0' && text[i] <= '9' {
		i++
	}
	return i, true
}

func buildDecimalNumber(sign int, intPart string, fracPart string, expPart string) (decimalNumber, bool) {
	trimmedInt := strings.TrimLeft(intPart, "0")
	var digits string
	switch {
	case len(fracPart) == 0:
		digits = trimmedInt
	case len(trimmedInt) == 0:
		digits = strings.TrimLeft(fracPart, "0")
	default:
		digits = trimmedInt + fracPart
	}
	if digits == "" {
		return decimalNumber{}, true
	}

	normalized := strings.TrimRight(digits, "0")
	shift := int64(len(digits)-len(normalized)) - int64(len(fracPart))
	number := decimalNumber{sign: sign, digits: normalized}
	if expPart == "" {
		number.exp64 = shift
		return number, true
	}
	if parsed, err := strconv.ParseInt(expPart, 10, 64); err == nil {
		if sum, ok := addInt64(parsed, shift); ok {
			number.exp64 = sum
			return number, true
		}
	}
	bigExp, ok := new(big.Int).SetString(expPart, 10)
	if !ok {
		return decimalNumber{}, false
	}
	bigExp.Add(bigExp, big.NewInt(shift))
	if bigExp.IsInt64() {
		number.exp64 = bigExp.Int64()
	} else {
		number.bigExponent = bigExp
	}
	return number, true
}

func addInt64(a int64, b int64) (int64, bool) {
	if b > 0 && a > math.MaxInt64-b {
		return 0, false
	}
	if b < 0 && a < math.MinInt64-b {
		return 0, false
	}
	return a + b, true
}

func exactNumber(value any) (decimalNumber, bool) {
	var text string
	switch v := value.(type) {
	case json.Number:
		text = string(v)
	case int:
		text = strconv.FormatInt(int64(v), 10)
	case int64:
		text = strconv.FormatInt(v, 10)
	case int32:
		text = strconv.FormatInt(int64(v), 10)
	case int16:
		text = strconv.FormatInt(int64(v), 10)
	case int8:
		text = strconv.FormatInt(int64(v), 10)
	case uint:
		text = strconv.FormatUint(uint64(v), 10)
	case uint64:
		text = strconv.FormatUint(v, 10)
	case uint32:
		text = strconv.FormatUint(uint64(v), 10)
	case uint16:
		text = strconv.FormatUint(uint64(v), 10)
	case uint8:
		text = strconv.FormatUint(uint64(v), 10)
	case float64:
		text = strconv.FormatFloat(v, 'g', -1, 64)
	case float32:
		text = strconv.FormatFloat(float64(v), 'g', -1, 32)
	default:
		return decimalNumber{}, false
	}
	return parseDecimal(text, false)
}

func (n decimalNumber) integer() bool {
	if n.sign == 0 {
		return true
	}
	if n.bigExponent != nil {
		return n.bigExponent.Sign() >= 0
	}
	return n.exp64 >= 0
}

func (n decimalNumber) appendExponent(dst []byte) []byte {
	if n.bigExponent != nil {
		return n.bigExponent.Append(dst, 10)
	}
	return strconv.AppendInt(dst, n.exp64, 10)
}

func (n decimalNumber) String() string {
	if n.sign == 0 {
		return "0"
	}
	text := n.digits
	// Preserve ordinary decimal formatting without allowing an upstream exponent
	// to demand unbounded zero padding.
	if n.bigExponent == nil && n.exp64 >= -324 && n.exp64 <= 308 {
		shift := int(n.exp64)
		switch {
		case shift >= 0:
			text += strings.Repeat("0", shift)
		case len(text)+shift > 0:
			point := len(text) + shift
			text = text[:point] + "." + text[point:]
		default:
			text = "0." + strings.Repeat("0", -shift-len(text)) + text
		}
	} else if n.bigExponent != nil {
		text += "e" + n.bigExponent.String()
	} else {
		text += "e" + strconv.FormatInt(n.exp64, 10)
	}
	if n.sign < 0 {
		text = "-" + text
	}
	return text
}

func (n decimalNumber) compare(other decimalNumber) int {
	if n.sign != other.sign {
		if n.sign < other.sign {
			return -1
		}
		return 1
	}
	if n.sign == 0 {
		return 0
	}
	if order := n.compareMagnitudeOrder(other); order != 0 {
		return n.sign * order
	}
	for i := range max(len(n.digits), len(other.digits)) {
		a, b := byte('0'), byte('0')
		if i < len(n.digits) {
			a = n.digits[i]
		}
		if i < len(other.digits) {
			b = other.digits[i]
		}
		if a < b {
			return -n.sign
		}
		if a > b {
			return n.sign
		}
	}
	return 0
}

func (n decimalNumber) compareMagnitudeOrder(other decimalNumber) int {
	if n.bigExponent == nil && other.bigExponent == nil {
		left, leftOK := addInt64(n.exp64, int64(len(n.digits)))
		right, rightOK := addInt64(other.exp64, int64(len(other.digits)))
		if leftOK && rightOK {
			switch {
			case left < right:
				return -1
			case left > right:
				return 1
			default:
				return 0
			}
		}
	}
	var left, right big.Int
	if n.bigExponent != nil {
		left.Set(n.bigExponent)
	} else {
		left.SetInt64(n.exp64)
	}
	left.Add(&left, big.NewInt(int64(len(n.digits))))
	if other.bigExponent != nil {
		right.Set(other.bigExponent)
	} else {
		right.SetInt64(other.exp64)
	}
	right.Add(&right, big.NewInt(int64(len(other.digits))))
	return left.Cmp(&right)
}

// maxRatExponent bounds the decimal exponent expanded into an exact rational,
// so an extreme JSON exponent cannot demand unbounded work.
const maxRatExponent = 400

// rat returns n as an exact rational, or false when its exponent is too large
// to expand.
func (n decimalNumber) rat() (*big.Rat, bool) {
	if n.sign == 0 {
		return new(big.Rat), true
	}
	if n.bigExponent != nil || n.exp64 > maxRatExponent || n.exp64 < -maxRatExponent {
		return nil, false
	}
	digits, ok := new(big.Int).SetString(n.digits, 10)
	if !ok {
		return nil, false
	}
	if n.sign < 0 {
		digits.Neg(digits)
	}
	exponent := n.exp64
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(max(exponent, -exponent)), nil)
	if exponent >= 0 {
		return new(big.Rat).SetInt(digits.Mul(digits, scale)), true
	}
	return new(big.Rat).SetFrac(digits, scale), true
}

// isValidJSONNumber reports whether text matches the RFC 8259 JSON number grammar.
func isValidJSONNumber(text string) bool {
	_, _, _, _, ok := scanDecimalParts(text, false)
	return ok
}

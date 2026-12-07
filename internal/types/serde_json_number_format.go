package types

import (
	"strconv"
	"strings"
)

// formatSerdeJSONFloat formats a finite float as serde_json does.
func formatSerdeJSONFloat(value float64) string {
	scientific := strconv.FormatFloat(value, 'e', -1, 64)
	exponentAt := strings.LastIndexByte(scientific, 'e')
	exponent, _ := strconv.Atoi(scientific[exponentAt+1:])
	if exponent >= -5 && exponent <= 15 {
		fixed := strconv.FormatFloat(value, 'f', -1, 64)
		if !strings.ContainsRune(fixed, '.') {
			fixed += ".0"
		}
		return fixed
	}
	if exponent >= 0 {
		return scientific[:exponentAt+1] + "+" + strconv.Itoa(exponent)
	}
	return scientific[:exponentAt+1] + strconv.Itoa(exponent)
}

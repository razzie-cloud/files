package app

import (
	"database/sql"
	"math/big"
	"strings"
)

// GiB has an exact finite decimal expansion for every integer byte count.
// Avoid float rounding when an administrator edits a saved limit.
func quotaInput(v sql.NullInt64) string {
	if !v.Valid {
		return ""
	}
	r := new(big.Rat).SetFrac(big.NewInt(v.Int64), big.NewInt(1<<30))
	return strings.TrimRight(strings.TrimRight(r.FloatString(30), "0"), ".")
}
func parseQuota(value string) (sql.NullInt64, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return sql.NullInt64{}, nil
	}
	if len(value) > 80 {
		return sql.NullInt64{}, invalidInput("Enter a positive storage limit in GiB, or leave it blank.")
	}
	for _, r := range value {
		if (r < '0' || r > '9') && r != '.' {
			return sql.NullInt64{}, invalidInput("Enter a positive storage limit in GiB, or leave it blank.")
		}
	}
	n, ok := new(big.Rat).SetString(value)
	if ok {
		n.Mul(n, new(big.Rat).SetInt64(1<<30))
	}
	if !ok || !n.IsInt() || !n.Num().IsInt64() || n.Sign() <= 0 {
		return sql.NullInt64{}, invalidInput("Enter a positive storage limit in GiB, or leave it blank.")
	}
	return sql.NullInt64{Int64: n.Num().Int64(), Valid: true}, nil
}

package results

import (
	"errors"
	"math"
	"math/big"
	"testing"

	"github.com/apache/arrow-go/v18/arrow/decimal128"
	"github.com/apache/arrow-go/v18/arrow/decimal256"

	"github.com/paulourio/bqui/internal/numfmt"
)

func TestCheckFormat(t *testing.T) {
	t.Parallel()

	numeric := map[string]bool{TypeInt64: true, TypeFloat64: true, TypeNumeric: true, TypeBigNumeric: true}
	all := []string{
		TypeInt64, TypeFloat64, TypeBool, TypeString, TypeBytes, TypeNumeric, TypeBigNumeric,
		TypeTimestamp, TypeDate, TypeTime, TypeDatetime, TypeGeography, TypeJSON, TypeInterval,
		TypeRange, TypeStruct,
	}

	for _, typ := range all {
		err := CheckFormat(numfmt.Number(), typ)
		if numeric[typ] != (err == nil) {
			t.Errorf("%s: CheckFormat = %v", typ, err)
		}

		if !numeric[typ] && !errors.Is(err, ErrNotNumeric) {
			t.Errorf("%s: %v, want ErrNotNumeric", typ, err)
		}
	}

	if err := CheckFormat(numfmt.Currency(""), TypeInt64); !errors.Is(err, numfmt.ErrSpec) {
		t.Errorf("invalid spec: %v, want ErrSpec", err)
	}
}

func TestFormatNumber(t *testing.T) {
	t.Parallel()

	n38, _ := new(big.Int).SetString("-12345678901234567890123456789012345678", 10)
	big76, _ := new(big.Int).SetString("5789604461865809771178549250434395392663499233282028201972879200395656481996", 10)

	cases := []struct {
		spec numfmt.Spec
		typ  string
		v    any
		want string
		ok   bool
	}{
		{numfmt.Number(), TypeInt64, int64(math.MinInt64), "-9,223,372,036,854,775,808", true},
		{numfmt.Number().WithDecimals(1), TypeFloat64, 2.25, "2.3", true},
		{numfmt.Bytes(numfmt.IEC), TypeInt64, int64(1536), "1.50 KiB", true},
		{numfmt.Number(), TypeNumeric, formatDecimal128(decimal128.FromBigInt(n38), 9), "-12,345,678,901,234,567,890,123,456,789.012345678", true},
		{numfmt.Number().WithDecimals(2), TypeBigNumeric, formatDecimal256(decimal256.FromBigInt(big76), 38), "57,896,044,618,658,097,711,785,492,504,343,953,926.63", true},
		{numfmt.Number(), TypeFloat64, math.NaN(), "NaN", true},
		{numfmt.Number(), TypeInt64, nil, "", false},
		{numfmt.Number(), TypeInt64, []any{}, "", false},
		{numfmt.Number(), TypeInt64, "12", "", false},
		{numfmt.Number(), TypeNumeric, int64(12), "", false},
		{numfmt.Number(), TypeFloat64, int64(12), "", false},
		{numfmt.Number(), TypeNumeric, "abc", "", false},
		{numfmt.Number(), TypeString, "12", "", false},
		{numfmt.Currency(""), TypeInt64, int64(1), "", false},
	}

	for _, c := range cases {
		got, ok := FormatNumber(c.spec, c.typ, c.v)
		if got != c.want || ok != c.ok {
			t.Errorf("%s %v: got %q, %v; want %q, %v", c.typ, c.v, got, ok, c.want, c.ok)
		}
	}
}

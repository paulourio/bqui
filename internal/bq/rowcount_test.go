package bq

import (
	"math/rand/v2"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"
)

// checkCount compares CountRows with Decode where Decode succeeds.
func checkCount(t *testing.T, fields []*bigquery.TableFieldSchema, raw []byte) {
	t.Helper()

	rows, err := NewRowDecoder(fields).Decode(raw)
	if err != nil {
		return // a schema error CountRows does not look for
	}

	if n, err := CountRows(raw); err != nil || n != len(rows) {
		t.Errorf("CountRows = %d, %v; Decode gives %d rows\ninput: %.300s", n, err, len(rows), raw)
	}
}

func TestCountRows(t *testing.T) {
	for raw, want := range map[string]int{
		"": 0, "  ": 0, "null": 0, " null ": 0, "[]": 0, " [ ] ": 0,
		`[1]`: 1, `[1,"a",{"x":[2,3]},[[]],null]`: 5, `[{"f":[{"v":"x"}]}]`: 1,
	} {
		if n, err := CountRows([]byte(raw)); err != nil || n != want {
			t.Errorf("CountRows(%q) = %d, %v; want %d", raw, n, err, want)
		}
	}

	for _, raw := range []string{`{}`, `"x"`, `[1,`, `[1] x`, `[1 2]`, `nul`, `[`, `[,]`} {
		if _, err := CountRows([]byte(raw)); err == nil {
			t.Errorf("CountRows(%q) succeeded", raw)
		}
	}

	base, cases := decodeCorpus()
	for _, r := range cases {
		checkCount(t, nestedSchema(), []byte("["+r+"]"))
		checkCount(t, nestedSchema(), []byte("["+base+","+r+"]"))
	}

	rng := rand.New(rand.NewPCG(5, 8))
	w := &rowWriter{rng: rng}

	for range 200 {
		fields := genSchema(rng, rng.IntN(5), 5)
		checkCount(t, fields, w.rows(fields, rng.IntN(6)))
	}
}

func TestCountRowsAllocs(t *testing.T) {
	raw := fixtureChunk(1024)

	if a := testing.AllocsPerRun(5, func() { _, _ = CountRows(raw) }); a != 0 {
		t.Errorf("CountRows of 1,024 rows: %.0f allocations", a)
	}
}

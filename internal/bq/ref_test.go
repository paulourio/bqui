package bq

import (
	"errors"
	"testing"
)

func TestParseTableRef(t *testing.T) {
	tests := []struct {
		in, def string
		want    TableRef
		wantErr bool
	}{
		{in: "p.d.t", want: TableRef{"p", "d", "t"}},
		{in: "`bigquery-public-data.samples.shakespeare`", want: TableRef{"bigquery-public-data", "samples", "shakespeare"}},
		{in: "p:d.t", want: TableRef{"p", "d", "t"}},
		{in: "example.com:proj:d.t", want: TableRef{"example.com:proj", "d", "t"}},
		{in: "example.com:proj.d.t", want: TableRef{"example.com:proj", "d", "t"}},
		{in: "`example.com:proj.d.t`", want: TableRef{"example.com:proj", "d", "t"}},
		{in: "sub.example.com:proj.d.t", want: TableRef{"sub.example.com:proj", "d", "t"}},
		{in: "d.t", def: "dp", want: TableRef{"dp", "d", "t"}},
		{in: " p.d.t ", want: TableRef{"p", "d", "t"}},
		{in: "d.t", wantErr: true},
		{in: "", wantErr: true},
		{in: "a.b.c.d", wantErr: true},
		{in: "p..t", wantErr: true},
		{in: "p:d", wantErr: true},
		{in: "example.com:proj.d", wantErr: true},
		{in: "example.com:.d.t", wantErr: true},
		{in: ".com:proj.d.t", wantErr: true},
		{in: "example.com:proj..t", wantErr: true},
		{in: "example.com:proj:a.b.c", wantErr: true},
		{in: "p:a.b.c", wantErr: true},
		{in: "p . d . t", wantErr: true},
		{in: "example.com:proj .d.t", wantErr: true},
		{in: "p.d\tt", wantErr: true},
		// The project part: at most one ":", no empty part around it and
		// a domain of two or more non-empty labels.
		{in: "::ds.t", wantErr: true},
		{in: "a::ds.t", wantErr: true},
		{in: ":ds.t", wantErr: true},
		{in: "example.com:.ds.t", wantErr: true},
		{in: ".example.com:p.ds.t", wantErr: true},
		{in: "example..com:p:ds.t", wantErr: true},
		{in: "a:b.c:ds.t", wantErr: true},
		{in: "com:p:ds.t", wantErr: true},
		{in: "example.com:proj.ds.t", want: TableRef{"example.com:proj", "ds", "t"}},
		{in: "proj:ds.t", want: TableRef{"proj", "ds", "t"}},
		{in: "proj.ds.t", want: TableRef{"proj", "ds", "t"}},
	}

	for _, tt := range tests {
		got, err := ParseTableRef(tt.in, tt.def)
		if tt.wantErr {
			if !errors.Is(err, ErrBadRef) {
				t.Errorf("ParseTableRef(%q) err = %v, want ErrBadRef", tt.in, err)
			}

			continue
		}

		if err != nil || got != tt.want {
			t.Errorf("ParseTableRef(%q) = %+v, %v; want %+v", tt.in, got, err, tt.want)
		}
	}

	if got := (TableRef{"p", "d", "t"}).SQL(); got != "`p.d.t`" {
		t.Errorf("SQL() = %s", got)
	}

	if got := (TableRef{"p", "d", "t`x\\"}).SQL(); got != "`p.d.t\\`x\\\\`" {
		t.Errorf("SQL() of a name with a backtick and a backslash = %s", got)
	}

	dom := TableRef{"example.com:proj", "d", "t"}
	for _, raw := range []string{dom.String(), dom.SQL()} {
		got, err := ParseTableRef(raw, "")
		if err != nil || got != dom {
			t.Errorf("ParseTableRef(%q) round-trip = (%+v, %v), want %+v", raw, got, err, dom)
		}
	}
}

func TestParseDatasetRef(t *testing.T) {
	tests := []struct {
		in, def string
		want    DatasetRef
		wantErr bool
	}{
		{in: "p.d", want: DatasetRef{"p", "d"}},
		{in: "p:d", want: DatasetRef{"p", "d"}},
		{in: "example.com:proj:d", want: DatasetRef{"example.com:proj", "d"}},
		{in: "example.com:proj.d", want: DatasetRef{"example.com:proj", "d"}},
		{in: "d", def: "dp", want: DatasetRef{"dp", "d"}},
		{in: "d", wantErr: true},
		{in: "p.d.t", wantErr: true},
		{in: "p:d.t", wantErr: true},
		{in: "p . d", wantErr: true},
		{in: "p\td", wantErr: true},
		{in: "::ds", wantErr: true},
		{in: "example.com:.ds", wantErr: true},
		{in: ":ds", wantErr: true},
		{in: "a.b:ds", wantErr: true},
		{in: "0:0:0", wantErr: true},
		{in: "example.com:proj.ds", want: DatasetRef{"example.com:proj", "ds"}},
		{in: "proj:ds", want: DatasetRef{"proj", "ds"}},
	}

	for _, tt := range tests {
		got, err := ParseDatasetRef(tt.in, tt.def)
		if tt.wantErr != (err != nil) || (!tt.wantErr && got != tt.want) {
			t.Errorf("ParseDatasetRef(%q) = %+v, %v", tt.in, got, err)
		}
	}
}

// FuzzParseRefs checks that every reference the parsers accept names a
// valid project and parses back to itself from its String form.
func FuzzParseRefs(f *testing.F) {
	for _, s := range []string{
		"p.d.t", "p:d.t", "example.com:proj.d.t", "example.com:proj:d.t",
		"::ds.t", "a::ds.t", "example.com:.ds", "d.t", "p.d", "p:d", "a:b.c:d.e", "0:0:0",
	} {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, s string) {
		if r, err := ParseTableRef(s, "dp"); err == nil {
			if !validProject(r.Project) {
				t.Fatalf("ParseTableRef(%q) project %q is not valid", s, r.Project)
			}

			if back, err := ParseTableRef(r.String(), ""); err != nil || back != r {
				t.Fatalf("ParseTableRef(%q) = %+v; its String parses to %+v, %v", s, r, back, err)
			}
		}

		if r, err := ParseDatasetRef(s, "dp"); err == nil {
			if !validProject(r.Project) {
				t.Fatalf("ParseDatasetRef(%q) project %q is not valid", s, r.Project)
			}

			if back, err := ParseDatasetRef(r.Project+"."+r.Dataset, ""); err != nil || back != r {
				t.Fatalf("ParseDatasetRef(%q) = %+v; it parses back to %+v, %v", s, r, back, err)
			}
		}
	})
}

//go:build live

package kiroapi

import (
	"errors"
	"testing"
	"time"
)

// TestLiveComplete sends one real request with the login on this machine:
//
//	go test -tags live -run TestLiveComplete -v ./internal/kiroapi/
//
// It counts against the account's completion quota.
func TestLiveComplete(t *testing.T) {
	src, err := DefaultSources()
	if err != nil {
		t.Fatal(err)
	}

	tok, err := LoadToken(t.Context(), src)
	if errors.Is(err, ErrNoLogin) {
		t.Skip("no Kiro login on this machine")
	}

	if err != nil {
		t.Fatal(err)
	}

	if !tok.Usable(time.Now(), 0) {
		t.Skipf("%s: expired; run kiro-cli once to refresh it", tok)
	}

	t.Logf("using %s", tok)

	start := time.Now()

	got, err := NewClient().Complete(t.Context(), tok, Request{
		Before:   "-- daily revenue per store\nSELECT ",
		After:    "\n  FROM `proj.sales_01_lnd.order_fact`\n",
		Filename: "revenue.sql",
		Language: "sql",
		Tables:   "-- read: proj.sales_01_lnd.order_fact  TABLE\norder_dt DATE,\nstore_id STRING,\nnet_amt NUMERIC,\n",
	})
	if err != nil {
		t.Fatal(err)
	}

	for i, g := range got {
		t.Logf("%v: #%d %q (licenses %v)", time.Since(start).Round(time.Millisecond), i+1, g.Text, g.Licenses)
	}
}

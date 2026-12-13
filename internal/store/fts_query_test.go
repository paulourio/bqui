package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

func TestSearchRunsTextWithoutTokens(t *testing.T) {
	ctx := context.Background()
	db, _ := openTest(t)
	now := time.Now()

	samples := []string{
		"-- comment header\nSELECT 1",
		"SELECT * FROM my_dataset.user_events",
		"SELECT * FROM `proj-prod.sales_2026.orders`",
		"SELECT 'smart “quotes” and em—dash'",
		"SELECT mystery FROM t",
	}
	for i, sqlText := range samples {
		if err := db.RecordRun(ctx, Run{
			Started: now.Add(time.Duration(i) * time.Second),
			Project: "p",
			JobID:   fmt.Sprintf("job_%d", i),
			SQL:     sqlText,
			State:   "done",
		}); err != nil {
			t.Fatal(err)
		}
	}

	all := []string{"job_4", "job_3", "job_2", "job_1", "job_0"}
	cases := []struct {
		q    string
		want []string
	}{
		{"", all}, // control: the empty field
		{"--", all},
		{"-", all},
		{"_", all},
		{"—", all},
		{"(((", all},
		{"*", all},
		{"\u0301", all},       // a lone combining mark: unicode61 strips it
		{"\u0301\u0308", all}, // marks only
		{"m\u0301ystery", []string{"job_4"}},
		{"“quotes”", []string{"job_3"}},
		{"my-", []string{"job_4", "job_1"}}, // my… prefix, as before
		{"proj-prod.sales", []string{"job_2"}},
		{"mystery --", []string{"job_4"}},
	}

	for _, c := range cases {
		runs, err := db.SearchRuns(ctx, c.q, 10)
		if err != nil {
			t.Errorf("SearchRuns(%q): %v", c.q, err)

			continue
		}

		var ids []string
		for _, r := range runs {
			ids = append(ids, r.JobID)
		}

		if !slices.Equal(ids, c.want) {
			t.Errorf("SearchRuns(%q) (fts %q) = %v, want %v", c.q, ftsQuery(c.q), ids, c.want)
		}
	}

	// The empty query keeps the limit.
	if runs, err := db.SearchRuns(ctx, "--", 2); err != nil || len(runs) != 2 {
		t.Errorf("SearchRuns(--, 2) = %d runs, %v; want 2", len(runs), err)
	}

	if _, err := db.SearchRuns(ctx, "", -1); !errors.Is(err, ErrNegativeLimit) {
		t.Errorf("SearchRuns(limit -1) err = %v, want ErrNegativeLimit", err)
	}

	if runs, err := db.SearchRuns(ctx, "", 0); err != nil || len(runs) != 0 {
		t.Errorf("SearchRuns(limit 0) = %d runs, %v; want 0", len(runs), err)
	}
}

func TestSaveViewStatesRejectsNegativeKeep(t *testing.T) {
	ctx := context.Background()
	db, _ := openTest(t)

	if err := db.SaveViewStates(ctx, map[ViewKey]string{{"w", "f1"}: "s1", {"w", "f2"}: "s2"}, 2); err != nil {
		t.Fatal(err)
	}

	if err := db.SaveViewStates(ctx, map[ViewKey]string{{"w", "f3"}: "s3"}, -1); !errors.Is(err, ErrNegativeLimit) {
		t.Errorf("SaveViewStates(keep -1) err = %v, want ErrNegativeLimit", err)
	}

	// Control: keep 0 is a real bound and prunes everything.
	if err := db.SaveViewStates(ctx, map[ViewKey]string{{"w", "f3"}: "s3"}, 0); err != nil {
		t.Fatal(err)
	}

	var n int
	if err := db.db.QueryRowContext(ctx, `SELECT count(*) FROM view_states`).Scan(&n); err != nil {
		t.Fatal(err)
	}

	if n != 0 {
		t.Errorf("rows after keep 0 = %d, want 0", n)
	}
}

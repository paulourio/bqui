package app

import (
	"reflect"
	"strings"
	"testing"

	"github.com/paulourio/bqlang/catalog"
)

func TestCatalogIndexSettingsDefaults(t *testing.T) {
	c, warnings := CatalogIndexSettings(nil)
	if !c.On || c.InformationSchema || len(c.ExcludeProjects) != 0 || len(warnings) != 0 {
		t.Fatalf("defaults: %+v, warnings %v", c, warnings)
	}
}

func TestCatalogIndexSettingsRead(t *testing.T) {
	ui := map[string]any{"catalog": map[string]any{
		"index": false, "information_schema": true, "exclude_projects": []any{"*-dev", " corp-sandbox "},
	}}

	c, warnings := CatalogIndexSettings(ui)
	want := CatalogIndex{On: false, InformationSchema: true, ExcludeProjects: []string{"*-dev", "corp-sandbox"}}

	if !reflect.DeepEqual(c, want) || len(warnings) != 0 {
		t.Fatalf("got %+v, warnings %v; want %+v", c, warnings, want)
	}
}

func TestCatalogIndexSettingsInvalidKeepsDefault(t *testing.T) {
	ui := map[string]any{"catalog": map[string]any{"index": "yes", "exclude_projects": []any{"[bad"}}}

	c, warnings := CatalogIndexSettings(ui)
	if !c.On || len(c.ExcludeProjects) != 0 {
		t.Fatalf("invalid values must keep the defaults: %+v", c)
	}

	if len(warnings) != 2 {
		t.Fatalf("want 2 warnings, got %v", warnings)
	}
}

// The exclude list is bounded: 256 patterns pass, 257 keep the default
// and warn with the limit.
func TestCatalogIndexExcludeBound(t *testing.T) {
	list := func(n int) []any {
		out := make([]any, n)
		for i := range out {
			out[i] = "p-" + strings.Repeat("x", i%7)
		}

		return out
	}

	c, warnings := CatalogIndexSettings(map[string]any{"catalog": map[string]any{"exclude_projects": list(256)}})
	if len(c.ExcludeProjects) != 256 || len(warnings) != 0 {
		t.Fatalf("256 patterns: got %d, warnings %v", len(c.ExcludeProjects), warnings)
	}

	c, warnings = CatalogIndexSettings(map[string]any{"catalog": map[string]any{"exclude_projects": list(257)}})
	if len(c.ExcludeProjects) != 0 || len(warnings) != 1 || !strings.Contains(warnings[0], "256") {
		t.Fatalf("257 patterns: got %d, warnings %v", len(c.ExcludeProjects), warnings)
	}
}

func TestCatalogIndexConfig(t *testing.T) {
	cfg := CatalogIndexConfig(CatalogIndexInput{
		Settings: CatalogIndex{On: true, InformationSchema: true, ExcludeProjects: []string{"*-dev"}},
		Billing:  "bill",
		Location: "US",
		Pinned:   []string{"a", "bill", "b"},
		Starred:  []string{"a.sales", "broken", "b.", "b.events"},
		Labels:   true,
	})

	if !cfg.Enabled || !cfg.UseInformationSchema || cfg.BillingProject != "bill" || cfg.Location != "US" {
		t.Fatalf("switches: %+v", cfg)
	}

	if want := []string{"bill", "a", "b"}; !reflect.DeepEqual(cfg.PriorityProjects, want) {
		t.Fatalf("priority projects %v, want %v", cfg.PriorityProjects, want)
	}

	wantDS := []catalog.DatasetRef{{Project: "a", Dataset: "sales"}, {Project: "b", Dataset: "events"}}
	if !reflect.DeepEqual(cfg.PriorityDatasets, wantDS) {
		t.Fatalf("priority datasets %v, want %v", cfg.PriorityDatasets, wantDS)
	}

	if !reflect.DeepEqual(cfg.ExcludeProjects, []string{"*-dev"}) || cfg.InfoSchemaLabels[LabelRunBy] != RunByBqui {
		t.Fatalf("exclude %v, labels %v", cfg.ExcludeProjects, cfg.InfoSchemaLabels)
	}

	def := catalog.DefaultIndexConfig()
	if cfg.MaxIndexedProjects != def.MaxIndexedProjects || cfg.MaxRequestsPerSecond != def.MaxRequestsPerSecond {
		t.Fatalf("bounds must keep bqlang's defaults: %+v", cfg)
	}
}

func TestCatalogIndexConfigOffAndUnlabeled(t *testing.T) {
	cfg := CatalogIndexConfig(CatalogIndexInput{})
	if cfg.Enabled || cfg.InfoSchemaLabels != nil || len(cfg.PriorityProjects) != 0 {
		t.Fatalf("empty input: %+v", cfg)
	}
}

package app

import (
	"strconv"
	"testing"

	"github.com/paulourio/bqui/internal/store"
)

func TestQueryInSlot(t *testing.T) {
	queries := []store.Query{{Name: "a"}, {Name: "b"}, {Name: "c"}}

	for n, want := range map[int]string{1: "a", 2: "b", 3: "c"} {
		if q, ok := QueryInSlot(queries, n); !ok || q.Name != want {
			t.Errorf("slot %d = %q, %v; want %q", n, q.Name, ok, want)
		}
	}

	// Controls just outside the list, and an empty workbook.
	for _, n := range []int{0, -1, 4} {
		if q, ok := QueryInSlot(queries, n); ok {
			t.Errorf("slot %d = %q; want none", n, q.Name)
		}
	}

	if _, ok := QueryInSlot(nil, 1); ok {
		t.Error("slot 1 of an empty workbook = a query")
	}
}

func TestQuerySlotCommandsAreBound(t *testing.T) {
	km := DefaultKeymap(Tabs{Lineage: true})

	for n := 1; n <= QuerySlots; n++ {
		cmd := QuerySlotCommand(n)
		if !IsCommand(cmd) {
			t.Errorf("%s is not a command", cmd)
		}

		key := "cmd+" + strconv.Itoa(n)
		sc := mustShortcut(t, key)

		found := false

		for _, d := range defaultsFor(Tabs{Lineage: true}) {
			found = found || (d.cmd == cmd && d.key == key)
		}

		if !found {
			t.Errorf("%s has no default %s", cmd, key)
		}

		for _, ctx := range []Context{0, CtxEditor | CtxTextInput, CtxList | CtxResults} {
			if got, editor, ok := lookup(t, km, key, ctx); !ok || editor || got != cmd {
				t.Errorf("%s in %b = %q, %v, %v; want %s", key, ctx, got, editor, ok, cmd)
			}
		}

		if got, ok := km.MenuShortcut(cmd); !ok || got != sc {
			t.Errorf("%s shows %v, %v; want %v", cmd, got, ok, sc)
		}
	}
}

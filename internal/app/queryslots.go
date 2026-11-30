package app

import (
	"strconv"

	"github.com/paulourio/bqui/internal/store"
)

// QuerySlots is how many query slots the ⌘1 … ⌘n commands open. Each slot
// is its own command, because keybindings.json takes no arguments.
const QuerySlots = 9

// QuerySlotCommand is the command that opens query slot n (1 ≤ n ≤
// QuerySlots). Commands lists one for each slot.
func QuerySlotCommand(n int) string {
	return "bqui.openQuery" + strconv.Itoa(n)
}

// QueryInSlot returns the query in slot n (1-based) of a workbook's
// queries in the order they are shown, or false when there is no such
// query.
func QueryInSlot(queries []store.Query, n int) (store.Query, bool) {
	if n < 1 || n > len(queries) {
		return store.Query{}, false
	}

	return queries[n-1], true
}

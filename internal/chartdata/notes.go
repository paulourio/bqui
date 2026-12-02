package chartdata

// NoteKind is what a note reports.
type NoteKind uint8

// Notes; each names the limit or fallback that applied.
const (
	NoteMissing         NoteKind = iota // "Not in this result: orders"
	NoteNoBreakdown                     // "Not in this result: country (drawn without breakdown)"
	NoteOrderFallback                   // "Sorted by X: Y order needs a category X"
	NoteRows                            // "Charted 1,048,576 of 4.2M rows"
	NoteLoading                         // "rows still loading"
	NoteNoX                             // "12 rows without an X value left out; 1 row with an infinite or not-a-number X left out"
	NoteCategories                      // "10,000 X values shown (the first seen); 1,234 rows with others left out"
	NoteSeries                          // "+N more series not shown"
	NoteBars                            // "Showing 1,000 of 3,456 bars"
	NoteHeat                            // "Showing 500 of 812 columns and 100 of 140 rows"
	NoteLogSkipped                      // "Log scale skips 12 zero or negative values"
	NoteAutoY                           // "Automatic choice uses the first 32 number columns"
	NoteDownsampled                     // "downsampled" (added by Lines' caller)
	NoteNarrowBars                      // "Showing 400 of 1,000 bars (2 px each)" (from Bands)
	NotePercentNegative                 // "Shares use the size of negative values in 3 groups"
)

// Note is one line of the chart's notes.
type Note struct {
	Kind NoteKind
	Text string
}

// Package sqlmap infers which parts of a statement's SQL each stage of
// its BigQuery query plan computes, so the execution graph can box them
// in the statement text as the BigQuery console does.
//
// BigQuery's public plan (ExplainQueryStage) carries no source positions.
// The mapping is therefore inferred: Index parses the statement once and
// records the parts a stage can point at (tables, column references,
// function calls, GROUP BY, joins, filters, sorts and limits) with their
// byte spans; the plan side reads each stage's steps and matches them
// against that index. A rule draws a box only when exactly one part of
// the statement fits: an ambiguous match draws nothing rather than
// something wrong.
//
// The package holds no UI and no I/O. Parsing runs under bqlang's shared
// WASM lock, so callers run it off the main thread.
package sqlmap

// Package lineage builds the table lineage of a BigQuery script from its
// SQL alone: which tables each statement reads and writes, the CTEs of
// each statement's top-level WITH, temp table versions and control-flow
// frames. It parses with the shared GoogleSQL parser and draws nothing:
// layout and drawing live elsewhere.
package lineage

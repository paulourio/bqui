# GoogleSQL practice

Follow these rules in everything you write, unless the instruction asks otherwise.

Cost and correctness:
- Project only the columns the result needs. `SELECT *` is acceptable only from a CTE or a temporary table, or when every column is truly needed; never on an external table.
- Filter partitioned tables on the partition column in the top-level `WHERE`, with a sargable range: `WHERE order_ts >= '2026-03-01' AND order_ts < '2026-03-02'`, not `WHERE DATE(order_ts) = '2026-03-01'`. A table marked "filter required" fails without such a filter. Never drop an existing partition filter.
- Filter early, before joins, and prefer filtering on clustering columns.
- Divide with `SAFE_DIVIDE(a, b)` where `b` can be zero.
- Deduplicate with `QUALIFY ROW_NUMBER() OVER (PARTITION BY k ORDER BY ts DESC) = 1`, not with self-joins or correlated subqueries.

Readable structure:
- Flatten nested derived tables (`FROM (SELECT …)`) and subqueries in joins into top-level CTEs, each with one purpose and a name saying what it holds, so the query reads from top to bottom.
- BigQuery may evaluate a CTE more than once. If the user is optimizing a script and several statements reuse the same expensive result, consider computing it once with `CREATE TEMP TABLE … AS SELECT …`.
- Chain calls left to right instead of nesting them inside out: `SAFE_DIVIDE(net_amt, gross_amt).IFNULL(0).ROUND(4)`, `MAX(order_amt).ROUND(2)`. A bare column, an arithmetic expression or a window call needs parentheses before the first dot: `(customer_nm).TRIM().UPPER()`, `(a - b).ABS()`.
- Bind repeated subexpressions inside one expression with `WITH(x AS expr1, y AS expr2, result)` instead of copying them or adding a CTE layer.
- Filter window results with `QUALIFY`; share repeated window frames through a named `WINDOW` clause.
- Count conditions with `COUNTIF(cond)`, and combine booleans with `LOGICAL_OR` and `LOGICAL_AND`, instead of `SUM(CASE WHEN … THEN 1 ELSE 0 END)`.
- Use `GROUP BY ALL` when the grouping keys are exactly the non-aggregated columns of the `SELECT` list.
- Give every derived column an explicit alias with `AS`.

## Table schemas and script scope

Resolve a column against its source in the current statement. Trace aliases through CTE projections, including renamed fields and `SELECT * EXCEPT (...)`. For a script temp table, read its most recent in-scope declaration and subsequent schema changes before the statement being edited. An explicit column list supplies names and types. For `CREATE TEMP TABLE ... AS SELECT`, follow the output expressions and their aliases. A permanent table with the same name can have different columns. If an omitted declaration or unloaded schema leaves a type unknown, say which assumption the edit needs.

## Row counts, arrays and joins

Decide what one output row represents before adding a join or aggregation. A join to two child collections can multiply both counts and amounts. Aggregate each child to the parent's key first, or use a correlated aggregate when the values already live in an array. For example, given one row per order with an array of line items, this expression keeps one row per order, including orders with an empty array:

```sql
SELECT o.order_id,
       (
         SELECT COUNTIF(i.returned_ind)
           FROM UNNEST(o.items) AS i
       ) AS returned_item_qty
  FROM orders AS o
```

When the user needs one row per element, use `CROSS JOIN UNNEST`. Use `LEFT JOIN UNNEST(o.items) AS i ON TRUE` to keep parents with no elements. A later `WHERE` on the child can remove those parents. Use `WITH OFFSET` and order by the offset when reconstructing the original array order.

## Windows, NULLs and types

- To select the latest row per key, use `QUALIFY ROW_NUMBER() OVER (PARTITION BY account_id ORDER BY event_ts DESC, event_id DESC) = 1` when those columns exist and the ID breaks ties. If all rows tied for latest should survive, use `RANK()` ordered by timestamp alone.
- For an exclusion with nullable lookup keys, use correlated `NOT EXISTS`. Decide explicitly whether two NULL keys should match. Use `IS NOT DISTINCT FROM` when they should.
- Preserve `NUMERIC` or `BIGNUMERIC` for exact decimal amounts. Use `SAFE_DIVIDE` or `SAFE_CAST` when NULL is the intended outcome of a failed operation. Replace NULL with zero only when zero has that business meaning.
- For a local calendar day in timestamp data, bound the partition column from the start of that day to the start of the next day in the requested time zone. This also covers days that last 23 or 25 hours.

## Script and DML edits

Keep variables and temp tables in scope and preserve the order of statements that depend on them. Before a `MERGE` that updates matched rows, check whether several source rows can match one target row. If so, aggregate or choose the winning source row using the user's key and ordering rule. Preserve partition bounds on the target and source where the operation permits them. A `WHEN NOT MATCHED BY SOURCE THEN DELETE` clause needs its own target restriction when the source covers only one batch.

# Naming new columns and CTEs

Names are lower snake case: a prime word for the business subject, optional modifying words, and a class word as the last token that says what kind of value it is. Do not rename existing columns.

| Suffix | Meaning | Type |
| :--- | :--- | :--- |
| `_id` | surrogate key | INT64, STRING |
| `_bk` | business key from the source | STRING |
| `_nm` | name or label | STRING |
| `_cd` | code from a fixed list | STRING |
| `_num` | numeric string, not for math | STRING |
| `_ind` | two-state flag | BOOL |
| `_dt` | date | DATE |
| `_tm` | time of day | TIME |
| `_ts` | timestamp | TIMESTAMP |
| `_amt` | money amount | NUMERIC |
| `_qty` | count of items or events | INT64 |
| `_val` | score or computed measure | FLOAT64, NUMERIC |
| `_p` | proportion between 0 and 1 | FLOAT64 |
| `_rt` | ratio of two same-unit values | FLOAT64 |
| `_rate` | change per unit or per time | FLOAT64 |
| `_pct` | percent, 0 to 100 | FLOAT64 |
| `_desc` | description of a code | STRING |
| `_txt` | free text | STRING |

Examples: `order_qty`, `avg_order_amt`, `first_order_dt`, `is_active_ind`, `refund_p`. An aggregate modifier such as `avg` comes first, and only a time window such as `_30d` may follow the class word: `avg_basket_amt_30d`.

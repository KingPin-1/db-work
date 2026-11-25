# Investigation recipes

Mongo order events: inspect first. orderId may be a string while _id is an ObjectId; a 24-character string is not automatically an ObjectId. Choose explicit EJSON based on sampled evidence and code/model definitions. createdAt usually describes when the source made a record while receivedAt describes ingestion; verify meaning before choosing a time window or computing latency. Use projected fields, a time range and indexed deterministic sort. Sampled absence is not proof a field never exists.

Time-series: list/inspect can identify a time-series collection and timeField/metaField. Filter the declared time field and suitable metadata before aggregation. Do not assume ordinary collections with timestamp-like names are time-series, or that system buckets should be queried directly. Explain queryPlanner can help assess planned index access without executionStats.

PostgreSQL orders/order_items: inspect both tables and declared foreign keys first. The example query uses order_id as a placeholder relationship. A matching name is an inference, not a declared relationship; prove it from constraints or report that inference and validate with bounded evidence. Project order/item IDs and selected JSONB keys rather than entire JSON payloads. Filter order IDs through parameters; order on both sides for stable paging. LEFT JOIN preserves orders with no visible items; counts after joins can multiply rows.

JSONB payloads and metric rollups: start with jsonb_typeof(payload), payload->>'deviceId' and narrow timestamp filters. A numeric-looking JSON string differs from a JSON number. Inspect missing/null keys before casting. Group by a justified time bucket using date_trunc and the grouping key. Define which timestamp you use explicitly. Planner estimates and small samples do not prove completeness, uniqueness, deduplication, clock accuracy or causal relationships.

Always report target alias/database/environment, exact filter/time scope, declared versus inferred relationships, observed types, row/byte/sample/deadline limits and what remains unknown. Explicit count is optional and can be expensive; it is never silently added to a paged read.

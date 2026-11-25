# Mongo reads and inspection

`find` input: {"filter":{},"projection":{"_id":1},"sort":{"_id":1},"pagesize":20,"page_no":1}.
`aggregate` input: {"pipeline":[{"$match":{}},{"$project":{"_id":1}}],"pagesize":20,"page_no":1}.
`count` and inspect --file accept a plain EJSON filter, not a find wrapper. Count performs exact countDocuments under the deadline and labels matched_count/exact; it never silently substitutes an estimate.

pagesize defaults to 20, maximum 200. page_no defaults to 1; skipped records cannot exceed 10000. Native pipeline $limit remains valid. Request keys are strict. Explain accepts either a find or aggregate wrapper and uses queryPlanner only. For aggregation explain, input pipeline paging stages already supplied by the caller remain part of the explained pipeline; CLI pagination is not added to explain.

Use explicit EJSON: {"_id":{"$oid":"0123456789abcdef01234567"}}, {"createdAt":{"$date":"2026-01-01T00:00:00Z"}}, {"counter":{"$numberLong":"9007199254740993"}}. A plain hex string stays a string. $date strings must be ISO 8601; other date text is refused. Keys keep the order you write them in, so a sort like {"status":1,"2":-1} sorts by status first. Unsafe plain integer literals fail before parsing. All returned Mongo rows use canonical EJSON, including numeric and date wrappers.

Inspect defaults to two documents, max20, with nested paths to depth5, first3 array elements and max500 field paths. Type unions/missing/null counts describe sampled documents; arrays do not imply all elements were inspected. An empty sample says nothing about schema. Index metadata is bounded. Timeseries metadata identifies timeField/metaField when authorized. list hides system.* by default, identifies views and time-series objects, and preserves case. Backup-looking collections are not classified away.

Known read aggregation stages are allowlisted. Executable BSON Code and $out/$merge/$where/$function/$accumulator are rejected recursively, including lookup/facet/union pipelines. New or unsupported stages fail closed. No runCommand/eval interface is exposed. Query maxTimeMS is 10000; client operation deadline 30000, allowDiskUse false on find and aggregate, no retries, pool max2. Metadata uses deadlines too. There is deliberately no user timeout/bypass/disk-use flag.

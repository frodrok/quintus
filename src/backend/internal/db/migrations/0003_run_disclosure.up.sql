-- What the user was allowed to see in clear. NULL means the run is older than
-- this column, so it is unknown.
ALTER TABLE runs ADD COLUMN revealed_columns JSONB;
-- 'applied' or 'bypassed'. NULL when the query has no row mask.
ALTER TABLE runs ADD COLUMN row_mask TEXT;

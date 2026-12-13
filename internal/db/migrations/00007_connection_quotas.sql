-- +goose Up
ALTER TABLE storage_connections ADD COLUMN total_quota_bytes bigint;
ALTER TABLE storage_connections ADD COLUMN user_quota_bytes bigint;
ALTER TABLE storage_connections ADD CONSTRAINT connection_quotas CHECK (
 (total_quota_bytes IS NULL OR (shared AND total_quota_bytes>0)) AND
 (user_quota_bytes IS NULL OR (shared AND user_id_prefix AND user_quota_bytes>0))
);
-- Existing unrestricted shared connections stay editable for an administrator
-- to choose a bucket. They cannot be used until fixed; do not guess a location.
ALTER TABLE storage_connections ADD CONSTRAINT shared_requires_bucket CHECK (NOT shared OR bucket<>'') NOT VALID;
CREATE TABLE quota_scopes (
 id uuid PRIMARY KEY,
 bucket_id text NOT NULL,
 prefix text NOT NULL,
 connection_id uuid REFERENCES storage_connections(id) ON DELETE SET NULL,
 UNIQUE(bucket_id,prefix),
 FOREIGN KEY(bucket_id,prefix) REFERENCES directory_sizes(bucket_id,prefix) ON DELETE CASCADE
);
-- A zero reservation is still a durable record of a pending storage mutation.
-- Never expire reservations by wall clock: only confirmed accounting or a full
-- scan under the exclusive publication lock may release them.
CREATE TABLE quota_reservations (
 operation_id uuid NOT NULL,
 scope_id uuid NOT NULL REFERENCES quota_scopes(id) ON DELETE CASCADE,
 bytes bigint NOT NULL CHECK(bytes>=0),
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(operation_id,scope_id)
);
CREATE INDEX quota_reservations_scope ON quota_reservations(scope_id);

-- Enabling a quota needs a new full baseline, even if a directory measurement
-- happens to exist. Changing locations must not reuse a previous baseline.
-- +goose StatementBegin
CREATE FUNCTION invalidate_connection_quota() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF (NEW.total_quota_bytes IS NOT NULL AND OLD.total_quota_bytes IS NULL)
 OR (NEW.user_quota_bytes IS NOT NULL AND OLD.user_quota_bytes IS NULL)
 OR NEW.endpoint<>OLD.endpoint OR NEW.region<>OLD.region OR NEW.bucket<>OLD.bucket
 OR NEW.user_id_prefix<>OLD.user_id_prefix THEN
  UPDATE size_buckets SET generation=generation+1 WHERE id IN
   (SELECT bucket_id FROM quota_scopes WHERE connection_id=NEW.id);
  UPDATE directory_sizes SET bytes=NULL,checked_at=NULL WHERE (bucket_id,prefix) IN
   (SELECT bucket_id,prefix FROM quota_scopes WHERE connection_id=NEW.id);
 END IF;
 RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER connection_quota_baseline AFTER UPDATE ON storage_connections FOR EACH ROW EXECUTE FUNCTION invalidate_connection_quota();

-- +goose Down
DROP TRIGGER connection_quota_baseline ON storage_connections;
DROP FUNCTION invalidate_connection_quota();
DROP TABLE quota_reservations;
DROP TABLE quota_scopes;
ALTER TABLE storage_connections DROP CONSTRAINT shared_requires_bucket;
ALTER TABLE storage_connections DROP CONSTRAINT connection_quotas;
ALTER TABLE storage_connections DROP COLUMN total_quota_bytes;
ALTER TABLE storage_connections DROP COLUMN user_quota_bytes;

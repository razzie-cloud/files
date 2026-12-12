-- +goose Up
-- Physical locations share measurements across owners and saved connections.
CREATE TABLE size_buckets (
    id text PRIMARY KEY,
    generation bigint NOT NULL DEFAULT 0
);
CREATE TABLE directory_sizes (
    bucket_id text NOT NULL REFERENCES size_buckets(id) ON DELETE CASCADE,
    prefix text NOT NULL,
    bytes bigint CHECK (bytes >= 0),
    checked_at timestamptz,
    PRIMARY KEY (bucket_id, prefix)
);

-- +goose Down
DROP TABLE directory_sizes;
DROP TABLE size_buckets;

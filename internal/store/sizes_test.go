package store

import "testing"

func TestSizeNamespaceIdentity(t *testing.T) {
	c := Connection{ID: "one", Owner: "first", Endpoint: "https://S3.example/", Region: "region-one"}
	same := c
	same.ID, same.Owner, same.SecretRef, same.Endpoint, same.Region = "two", "second", "rotated", "https://s3.example", "region-two"
	if SizeBucket(c, "bucket") != SizeBucket(same, "bucket") {
		t.Fatal("connection IDs, credentials or endpoint casing prevent deduplication")
	}
	for _, other := range []Connection{{Endpoint: "https://other.example"}, {Endpoint: "http://s3.example"}, {Endpoint: "https://s3.example/path"}} {
		if SizeBucket(c, "bucket") == SizeBucket(other, "bucket") {
			t.Fatal("different endpoints share a namespace")
		}
	}
	if SizeBucket(c, "bucket") == SizeBucket(c, "another") {
		t.Fatal("different buckets share totals")
	}
	if SizeBucket(Connection{}, "bucket") == SizeBucket(Connection{Region: "cn-north-1"}, "bucket") {
		t.Fatal("AWS partitions share totals")
	}
	shared := Connection{Shared: true, UserIDPrefix: true}
	if shared.StoragePrefix("first", "prefix") == shared.StoragePrefix("second", "prefix") {
		t.Fatal("user prefixes share totals")
	}
}

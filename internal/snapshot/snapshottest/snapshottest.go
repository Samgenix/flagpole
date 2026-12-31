// Package snapshottest gives tests a bucket of their own on the real MinIO.
package snapshottest

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/minio/minio-go/v7"

	"github.com/Samgenix/flagpole/internal/snapshot"
	"github.com/Samgenix/flagpole/internal/store"
)

// Writer returns a snapshot writer for s that uses a fresh bucket, and the
// URL agents read that bucket from. The bucket is removed when the test ends.
func Writer(t testing.TB, s *store.Store) (*snapshot.Writer, string) {
	t.Helper()
	ctx := context.Background()
	client, err := snapshot.Connect()
	if err != nil {
		t.Fatal(err)
	}
	bucket := fmt.Sprintf("test-%d", time.Now().UnixNano())
	if _, err := client.BucketExists(ctx, bucket); err != nil {
		t.Fatalf("reach MinIO (is `make up` running?): %v", err)
	}
	t.Cleanup(func() {
		for object := range client.ListObjects(ctx, bucket, minio.ListObjectsOptions{}) {
			client.RemoveObject(ctx, bucket, object.Key, minio.RemoveObjectOptions{})
		}
		client.RemoveBucket(ctx, bucket)
	})
	return &snapshot.Writer{Store: s, Client: client, Bucket: bucket}, "http://" + client.EndpointURL().Host + "/" + bucket
}

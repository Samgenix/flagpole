// Package snapshot writes a copy of every tenant's current configs to
// S3-compatible object storage. A new pod loads that copy first, so it can
// start while the server is down, and then asks the change feed only for
// what came after it.
package snapshot

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"log"
	"os"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"github.com/Samgenix/flagpole/internal/store"
)

// Bucket is where the server keeps snapshots.
const Bucket = "flagpole"

// Snapshot is the content of one file, <tenant>.json.gz: the latest version
// of each of the tenant's configs, and the feed cursor at that moment.
type Snapshot struct {
	Tenant   string          `json:"tenant"`
	Cursor   int64           `json:"cursor"`
	Versions []store.Version `json:"versions"`
}

// Connect returns a client for the object store: S3_ENDPOINT, S3_ACCESS_KEY
// and S3_SECRET_KEY if set, otherwise the MinIO from docker-compose.yml. It
// does not contact the store, so the server starts whether or not it is up.
func Connect() (*minio.Client, error) {
	endpoint, accessKey, secretKey := os.Getenv("S3_ENDPOINT"), os.Getenv("S3_ACCESS_KEY"), os.Getenv("S3_SECRET_KEY")
	if endpoint == "" {
		endpoint = "127.0.0.1:9000"
	}
	if accessKey == "" {
		accessKey = "flagpole"
	}
	if secretKey == "" {
		secretKey = os.Getenv("MINIO_ROOT_PASSWORD")
	}
	if secretKey == "" {
		secretKey = "flagpole-dev" // the dev default in docker-compose.yml
	}
	// shortcut: plain HTTP, for a store on this machine or inside the cluster;
	// set Secure and use real credentials before pointing this at a hosted store.
	return minio.New(endpoint, &minio.Options{Creds: credentials.NewStaticV4(accessKey, secretKey, "")})
}

type Writer struct {
	Store  *store.Store
	Client *minio.Client
	Bucket string
}

// Run writes every tenant's snapshot now and then once per interval, until
// ctx is cancelled. A failed round is logged and tried again at the next one:
// the object store being down must never stop the server.
func (w *Writer) Run(ctx context.Context, every time.Duration) {
	for {
		if _, err := w.WriteAll(ctx); err != nil && ctx.Err() == nil {
			log.Printf("snapshot failed, will try again in %s: %v", every, err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

// WriteAll writes one file per tenant, replacing the previous one, and
// returns how many it wrote.
func (w *Writer) WriteAll(ctx context.Context) (int, error) {
	if err := w.ensureBucket(ctx); err != nil {
		return 0, err
	}
	byTenant, cursor, err := w.Store.Snapshot(ctx)
	if err != nil {
		return 0, err
	}
	written := 0
	for tenant, versions := range byTenant {
		var file bytes.Buffer
		zip := gzip.NewWriter(&file)
		if err := json.NewEncoder(zip).Encode(Snapshot{tenant, cursor, versions}); err != nil {
			return written, err
		}
		if err := zip.Close(); err != nil {
			return written, err
		}
		_, err := w.Client.PutObject(ctx, w.Bucket, tenant+".json.gz", &file, int64(file.Len()),
			minio.PutObjectOptions{ContentType: "application/gzip"})
		if err != nil {
			return written, err
		}
		written++
	}
	return written, nil
}

// ensureBucket creates the bucket if it is missing and lets anyone who can
// reach the store download from it. Agents read snapshots with a plain GET
// and no credentials, exactly as they read the change feed. Only the server,
// which has the key, can write.
func (w *Writer) ensureBucket(ctx context.Context) error {
	exists, err := w.Client.BucketExists(ctx, w.Bucket)
	if err != nil {
		return err
	}
	if !exists {
		if err := w.Client.MakeBucket(ctx, w.Bucket, minio.MakeBucketOptions{}); err != nil {
			return err
		}
	}
	policy := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":["*"]},
		"Action":["s3:GetObject"],"Resource":["arn:aws:s3:::` + w.Bucket + `/*"]}]}`
	return w.Client.SetBucketPolicy(ctx, w.Bucket, policy)
}

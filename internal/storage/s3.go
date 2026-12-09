package storage

import (
	"context"
	"errors"
	"io"

	"github.com/championswimmer/duckparq/internal/config"
)

// ObjectInfo describes a stored Parquet object in S3-compatible storage.
type ObjectInfo struct {
	Key  string
	Size int64
}

// ObjectStore abstracts S3-compatible object storage (Tigris, Cloudflare R2, AWS S3, MinIO).
type ObjectStore interface {
	PutObject(ctx context.Context, key string, body io.Reader, size int64) error
	ListObjects(ctx context.Context, prefix string) ([]ObjectInfo, error)
	DeleteObject(ctx context.Context, key string) error
}

// ValidateS3Config checks whether enough configuration is present to connect to S3.
func ValidateS3Config(cfg config.S3Config) error {
	if cfg.Bucket == "" {
		return errors.New("s3 bucket is required")
	}
	if cfg.AccessKeyID == "" || cfg.SecretAccessKey == "" {
		return errors.New("s3 credentials (access key id and secret access key) are required")
	}
	return nil
}

// StubObjectStore is a no-op ObjectStore used when S3 is unconfigured in local skeleton mode.
//
// TODO(phase-2): Add S3ObjectStore backed by github.com/aws/aws-sdk-go-v2/service/s3
// honoring cfg.Endpoint, cfg.Region, and cfg.ForcePathStyle.
type StubObjectStore struct{}

func NewStubObjectStore() *StubObjectStore {
	return &StubObjectStore{}
}

func (s *StubObjectStore) PutObject(_ context.Context, _ string, _ io.Reader, _ int64) error {
	return nil
}

func (s *StubObjectStore) ListObjects(_ context.Context, _ string) ([]ObjectInfo, error) {
	return []ObjectInfo{}, nil
}

func (s *StubObjectStore) DeleteObject(_ context.Context, _ string) error {
	return nil
}

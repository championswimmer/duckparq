package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"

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
	GetObject(ctx context.Context, key string) (io.ReadCloser, error)
	ListObjects(ctx context.Context, prefix string) ([]ObjectInfo, error)
	DeleteObject(ctx context.Context, key string) error
}

// ValidateS3Config checks whether enough configuration is present to connect to S3.
func ValidateS3Config(cfg config.S3Config) error {
	if strings.TrimSpace(cfg.Bucket) == "" {
		return errors.New("s3 bucket is required")
	}
	if strings.TrimSpace(cfg.AccessKeyID) == "" || strings.TrimSpace(cfg.SecretAccessKey) == "" {
		return errors.New("s3 credentials (access key id and secret access key) are required")
	}
	return nil
}

// S3ObjectStore implements ObjectStore using aws-sdk-go-v2 against any
// S3-compatible provider (Tigris, Cloudflare R2, AWS S3, Backblaze B2, MinIO).
type S3ObjectStore struct {
	client *s3.Client
	bucket string
}

// NewS3ObjectStore constructs an S3-provider-neutral ObjectStore from cfg.
func NewS3ObjectStore(cfg config.S3Config) (*S3ObjectStore, error) {
	if err := ValidateS3Config(cfg); err != nil {
		return nil, err
	}

	region := strings.TrimSpace(cfg.Region)
	if region == "" {
		region = "auto"
	}

	awsCfg := aws.Config{
		Region:      region,
		Credentials: credentials.NewStaticCredentialsProvider(cfg.AccessKeyID, cfg.SecretAccessKey, ""),
	}

	endpoint := strings.TrimSpace(cfg.Endpoint)
	client := s3.NewFromConfig(awsCfg, func(o *s3.Options) {
		if endpoint != "" {
			o.BaseEndpoint = aws.String(endpoint)
		}
		o.UsePathStyle = cfg.ForcePathStyle
		// Avoid breaking Tigris/R2/MinIO endpoints that reject aws-sdk-go-v2's default trailing checksums.
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
	})

	return &S3ObjectStore{
		client: client,
		bucket: cfg.Bucket,
	}, nil
}

func (s *S3ObjectStore) PutObject(ctx context.Context, key string, body io.Reader, size int64) error {
	input := &s3.PutObjectInput{
		Bucket:      aws.String(s.bucket),
		Key:         aws.String(key),
		Body:        body,
		ContentType: aws.String("application/vnd.apache.parquet"),
	}
	if size >= 0 {
		input.ContentLength = aws.Int64(size)
	}
	if _, err := s.client.PutObject(ctx, input); err != nil {
		return fmt.Errorf("s3 put %q: %w", key, err)
	}
	return nil
}

func (s *S3ObjectStore) GetObject(ctx context.Context, key string) (io.ReadCloser, error) {
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return nil, fmt.Errorf("s3 get %q: %w", key, err)
	}
	return out.Body, nil
}

func (s *S3ObjectStore) ListObjects(ctx context.Context, prefix string) ([]ObjectInfo, error) {
	input := &s3.ListObjectsV2Input{
		Bucket: aws.String(s.bucket),
	}
	if prefix != "" {
		input.Prefix = aws.String(prefix)
	}

	paginator := s3.NewListObjectsV2Paginator(s.client, input)
	out := make([]ObjectInfo, 0)
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("s3 list %q: %w", prefix, err)
		}
		for _, obj := range page.Contents {
			out = append(out, ObjectInfo{
				Key:  aws.ToString(obj.Key),
				Size: aws.ToInt64(obj.Size),
			})
		}
	}
	return out, nil
}

func (s *S3ObjectStore) DeleteObject(ctx context.Context, key string) error {
	_, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return fmt.Errorf("s3 delete %q: %w", key, err)
	}
	return nil
}

// StubObjectStore is a no-op ObjectStore used when S3 is unconfigured in local mode.
type StubObjectStore struct{}

func NewStubObjectStore() *StubObjectStore {
	return &StubObjectStore{}
}

func (s *StubObjectStore) PutObject(_ context.Context, _ string, _ io.Reader, _ int64) error {
	return nil
}

func (s *StubObjectStore) GetObject(_ context.Context, key string) (io.ReadCloser, error) {
	return nil, fmt.Errorf("stub object store: object %q not found", key)
}

func (s *StubObjectStore) ListObjects(_ context.Context, _ string) ([]ObjectInfo, error) {
	return []ObjectInfo{}, nil
}

func (s *StubObjectStore) DeleteObject(_ context.Context, _ string) error {
	return nil
}

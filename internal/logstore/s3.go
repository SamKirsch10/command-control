package logstore

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/url"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// S3Config configures an S3 or S3-compatible bucket (MinIO, Ceph, R2, …).
type S3Config struct {
	// Endpoint is the service URL, such as https://s3.us-east-1.amazonaws.com.
	Endpoint string
	Region   string
	Bucket   string
	// AccessKeyID and SecretAccessKey are static credentials. Without them
	// the usual AWS chain is used: environment variables, the shared
	// credentials file, then the instance, container or web identity role.
	AccessKeyID     string
	SecretAccessKey string
	// PathStyle addresses the bucket in the path (most S3-compatible
	// services) rather than the host name.
	PathStyle bool
}

// S3 is an S3 bucket.
type S3 struct {
	c      *minio.Client
	bucket string
}

// NewS3 creates an S3 bucket client.
func NewS3(cfg S3Config) (*S3, error) {
	u, err := url.Parse(cfg.Endpoint)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, fmt.Errorf("logs.s3.endpoint must be an http(s) URL, such as https://s3.us-east-1.amazonaws.com")
	}
	creds := credentials.NewChainCredentials([]credentials.Provider{
		&credentials.EnvAWS{}, &credentials.FileAWSCredentials{}, &credentials.IAM{},
	})
	if cfg.AccessKeyID != "" {
		creds = credentials.NewStaticV4(cfg.AccessKeyID, cfg.SecretAccessKey, "")
	}
	lookup := minio.BucketLookupAuto
	if cfg.PathStyle {
		lookup = minio.BucketLookupPath
	}
	c, err := minio.New(u.Host, &minio.Options{Creds: creds, Secure: u.Scheme == "https", Region: cfg.Region, BucketLookup: lookup})
	if err != nil {
		return nil, err
	}
	return &S3{c: c, bucket: cfg.Bucket}, nil
}

func (b *S3) Put(ctx context.Context, key string, data []byte) error {
	_, err := b.c.PutObject(ctx, b.bucket, key, bytes.NewReader(data), int64(len(data)),
		minio.PutObjectOptions{ContentType: "application/gzip"})
	return err
}

func (b *S3) Get(ctx context.Context, key string) ([]byte, error) {
	obj, err := b.c.GetObject(ctx, b.bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, b.notFound(err)
	}
	defer obj.Close()
	data, err := io.ReadAll(obj)
	if err != nil {
		return nil, b.notFound(err)
	}
	return data, nil
}

func (b *S3) Delete(ctx context.Context, key string) error {
	err := b.c.RemoveObject(ctx, b.bucket, key, minio.RemoveObjectOptions{})
	if err != nil && minio.ToErrorResponse(err).Code == "NoSuchKey" {
		return nil
	}
	return err
}

func (b *S3) notFound(err error) error {
	if minio.ToErrorResponse(err).Code == "NoSuchKey" {
		return ErrObjectNotFound
	}
	return err
}

// Check verifies the bucket exists and the credentials can reach it.
func (b *S3) Check(ctx context.Context) error {
	ok, err := b.c.BucketExists(ctx, b.bucket)
	if err != nil {
		return fmt.Errorf("reaching S3 bucket %s: %w", b.bucket, err)
	}
	if !ok {
		return fmt.Errorf("S3 bucket %s doesn't exist", b.bucket)
	}
	return nil
}

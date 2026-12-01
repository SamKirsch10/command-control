package logstore

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

// GCSConfig configures a Google Cloud Storage bucket.
type GCSConfig struct {
	Bucket string
	// CredentialsFile is a service account key file. Without one, Application
	// Default Credentials are used: GOOGLE_APPLICATION_CREDENTIALS, gcloud's
	// user credentials, or the attached service account (GCE, GKE workload
	// identity, Cloud Run).
	CredentialsFile string
}

const gcsScope = "https://www.googleapis.com/auth/devstorage.read_write"

// GCS is a Google Cloud Storage bucket, used through its JSON API.
type GCS struct {
	endpoint string
	bucket   string
	client   *http.Client
}

// NewGCS creates a GCS bucket client with Google credentials.
func NewGCS(ctx context.Context, cfg GCSConfig) (*GCS, error) {
	var client *http.Client
	if cfg.CredentialsFile != "" {
		data, err := os.ReadFile(cfg.CredentialsFile)
		if err != nil {
			return nil, fmt.Errorf("logs.gcs.credentials_file: %w", err)
		}
		// Only a service account key is accepted from the file.
		creds, err := google.CredentialsFromJSONWithType(ctx, data, google.ServiceAccount, gcsScope)
		if err != nil {
			return nil, fmt.Errorf("logs.gcs.credentials_file: %w", err)
		}
		client = oauthClient(ctx, creds)
	} else {
		creds, err := google.FindDefaultCredentials(ctx, gcsScope)
		if err != nil {
			return nil, fmt.Errorf("finding Google credentials (set logs.gcs.credentials_file or GOOGLE_APPLICATION_CREDENTIALS): %w", err)
		}
		client = oauthClient(ctx, creds)
	}
	return newGCS("https://storage.googleapis.com", cfg.Bucket, client), nil
}

func oauthClient(ctx context.Context, creds *google.Credentials) *http.Client {
	c := oauth2NewClient(ctx, creds)
	c.Timeout = 2 * time.Minute
	return c
}

func newGCS(endpoint, bucket string, client *http.Client) *GCS {
	return &GCS{endpoint: endpoint, bucket: bucket, client: client}
}

func (b *GCS) objectURL(key string) string {
	return b.endpoint + "/storage/v1/b/" + url.PathEscape(b.bucket) + "/o/" + url.PathEscape(key)
}

func (b *GCS) do(req *http.Request) (*http.Response, error) {
	resp, err := b.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotFound {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		resp.Body.Close()
		return nil, fmt.Errorf("GCS %s %s: %s: %s", req.Method, b.bucket, resp.Status, bytes.TrimSpace(msg))
	}
	return resp, nil
}

func (b *GCS) Put(ctx context.Context, key string, data []byte) error {
	u := b.endpoint + "/upload/storage/v1/b/" + url.PathEscape(b.bucket) + "/o?uploadType=media&name=" + url.QueryEscape(key)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/gzip")
	resp, err := b.do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("GCS bucket %s doesn't exist", b.bucket)
	}
	return nil
}

func (b *GCS) Get(ctx context.Context, key string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.objectURL(key)+"?alt=media", nil)
	if err != nil {
		return nil, err
	}
	resp, err := b.do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrObjectNotFound
	}
	return io.ReadAll(resp.Body)
}

func (b *GCS) Delete(ctx context.Context, key string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, b.objectURL(key), nil)
	if err != nil {
		return err
	}
	resp, err := b.do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// Check verifies the bucket exists and the credentials can reach it.
func (b *GCS) Check(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.endpoint+"/storage/v1/b/"+url.PathEscape(b.bucket), nil)
	if err != nil {
		return err
	}
	resp, err := b.do(req)
	if err != nil {
		return fmt.Errorf("reaching GCS bucket %s: %w", b.bucket, err)
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("GCS bucket %s doesn't exist", b.bucket)
	}
	return nil
}

func oauth2NewClient(ctx context.Context, creds *google.Credentials) *http.Client {
	return oauth2.NewClient(ctx, creds.TokenSource)
}

package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"time"
)

const DefaultArtifactLimit int64 = 2 << 30
const MaxArtifactLimit int64 = 8 << 30

type ArtifactConfig struct {
	Enabled        bool   `json:"enabled"`
	RootDir        string `json:"rootDir"`
	MaxBytes       int64  `json:"maxBytes,omitempty"`
	TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
}

func (c ArtifactConfig) Validate() error {
	if c.Enabled && !filepath.IsAbs(c.RootDir) {
		return fmt.Errorf("artifactDownloads.rootDir must be an absolute directory")
	}
	if c.MaxBytes < 0 || c.MaxBytes > MaxArtifactLimit || c.TimeoutSeconds < 0 || c.TimeoutSeconds > 3600 {
		return fmt.Errorf("artifactDownloads limits are out of range")
	}
	return nil
}

func (c ArtifactConfig) Timeout() time.Duration {
	if c.TimeoutSeconds == 0 {
		return 10 * time.Minute
	}
	return time.Duration(c.TimeoutSeconds) * time.Second
}

var artifactTransport = func() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = 30 * time.Second
	t.DisableCompression = true
	return t
}()

func (c *Client) OpenArtifact(ctx context.Context, rel string) (*http.Response, error) {
	if err := takeRequest(ctx); err != nil {
		return nil, err
	}
	u := c.URL(rel)
	client := &http.Client{Transport: artifactTransport, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || req.URL.Scheme != u.Scheme || req.URL.Host != u.Host || req.URL.User != nil {
			return http.ErrUseLastResponse
		}
		return takeRequest(ctx)
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, errors.New("invalid artifact request")
	}
	req.Header.Set(c.Header, c.Token)
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, ErrBudgetExceeded) {
			return nil, ErrBudgetExceeded
		}
		return nil, errors.New("artifact connection failed")
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, &HTTPError{Status: resp.StatusCode}
	}
	return resp, nil
}

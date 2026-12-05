package projectcontext

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"redmine-gitlab-mcp/internal/api"
)

func artifactPath(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if len(raw) > 1024 || !utf8.ValidString(raw) || strings.ContainsAny(raw, "\\:%?#") || strings.ContainsFunc(raw, unicode.IsControl) {
		return "", errors.New("invalid artifactPath")
	}
	parts := strings.Split(raw, "/")
	for i, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", errors.New("artifactPath must contain relative file path segments")
		}
		parts[i] = url.PathEscape(part)
	}
	return strings.Join(parts, "/"), nil
}

var unsafeFilename = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

func artifactFilename(raw string) string {
	raw = unsafeFilename.ReplaceAllString(raw, "_")
	raw = strings.Trim(raw[:min(len(raw), 120)], "._")
	if raw == "" {
		return "artifact"
	}
	return raw
}

func artifactStatus(ctx context.Context, err error, metadata bool) string {
	if ctx.Err() != nil {
		return "cancelled"
	}
	if errors.Is(err, api.ErrBudgetExceeded) {
		return "budget_exceeded"
	}
	var remote *api.HTTPError
	if errors.As(err, &remote) {
		switch remote.Status {
		case http.StatusUnauthorized, http.StatusForbidden:
			return "forbidden"
		case http.StatusNotFound, http.StatusGone:
			if metadata {
				return "not_found"
			}
			return "expired_or_missing"
		case http.StatusRequestEntityTooLarge:
			return "too_large"
		}
	}
	return "download_failed"
}

func (s *Service) DownloadArtifact(ctx context.Context, project string, jobID int, rawPath string) (any, error) {
	return s.DownloadArtifactVerified(ctx, project, jobID, rawPath, "")
}

func (s *Service) DownloadArtifactVerified(ctx context.Context, project string, jobID int, rawPath, expectedSHA256 string) (any, error) {
	cfg := s.API.Cfg.ArtifactDownloads
	result := map[string]any{"project": project, "jobId": jobID, "artifactPath": nilIfEmpty(rawPath)}
	failed := func(status string) (any, error) {
		if ctx.Err() != nil {
			status = "cancelled"
		}
		result["status"] = status
		return result, nil
	}
	if !cfg.Enabled {
		return failed("disabled")
	}
	if err := cfg.Validate(); err != nil {
		return failed("download_failed")
	}
	if expectedSHA256 != "" {
		if decoded, err := hex.DecodeString(expectedSHA256); err != nil || len(decoded) != sha256.Size {
			return failed("invalid_sha256")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, cfg.Timeout())
	defer cancel()
	relPath, err := artifactPath(rawPath)
	if err != nil {
		return failed("invalid_artifact_path")
	}
	project, err = s.API.Project(ctx, project)
	if err != nil {
		return failed(artifactStatus(ctx, err, true))
	}
	result["project"] = project
	base := fmt.Sprintf("api/v4/projects/%s/jobs/%d", project, jobID)
	meta, err := doc(ctx, s.API.Gitlab, base, true)
	if err != nil {
		return failed(artifactStatus(ctx, err, true))
	}
	if intFrom(meta["id"]) != jobID {
		return failed("download_failed")
	}
	pipelineID := intFrom(api.Map(meta["pipeline"])["id"])
	if pipelineID > 0 {
		result["pipelineId"] = pipelineID
	}
	if expiry, err := time.Parse(time.RFC3339, api.Str(meta["artifacts_expire_at"])); err == nil && time.Now().After(expiry) {
		return failed("expired_or_missing")
	}
	limit := cfg.MaxBytes
	if limit == 0 {
		limit = api.DefaultArtifactLimit
	}
	if rawPath == "" && int64(intFrom(api.Map(meta["artifacts_file"])["size"])) > limit {
		return failed("too_large")
	}
	dir := filepath.Clean(cfg.RootDir)
	if !artifactDirectoryAllowed(dir) {
		return failed("download_failed")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return failed("download_failed")
	}
	defer root.Close()
	rel := base + "/artifacts"
	name := "artifacts.zip"
	if relPath != "" {
		rel += "/" + relPath
		name = artifactFilename(rawPath[strings.LastIndex(rawPath, "/")+1:])
	}
	resp, err := s.API.Gitlab.OpenArtifact(ctx, rel)
	if err != nil {
		return failed(artifactStatus(ctx, err, false))
	}
	defer resp.Body.Close()
	if resp.ContentLength > limit {
		return failed("too_large")
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return failed("download_failed")
	}
	tempName := ".artifact-" + hex.EncodeToString(nonce[:]) + ".part"
	temp, err := root.OpenFile(tempName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return failed("download_failed")
	}
	defer root.Remove(tempName)
	defer temp.Close()
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(temp, hash), io.LimitReader(resp.Body, limit+1))
	if err != nil || (resp.ContentLength >= 0 && n != resp.ContentLength && n <= limit) {
		return failed("download_failed")
	}
	if n > limit {
		return failed("too_large")
	}
	checksum := hex.EncodeToString(hash.Sum(nil))
	if expectedSHA256 != "" && !strings.EqualFold(expectedSHA256, checksum) {
		return failed("checksum_mismatch")
	}
	if err := temp.Sync(); err != nil {
		return failed("download_failed")
	}
	if err := temp.Close(); err != nil {
		return failed("download_failed")
	}
	prefix := fmt.Sprintf("project-%s-job-%d-", project, jobID)
	if pipelineID > 0 {
		prefix = fmt.Sprintf("project-%s-pipeline-%d-job-%d-", project, pipelineID, jobID)
	}
	for i := 0; i < 100; i++ {
		fileName := prefix + name
		if i != 0 {
			fileName = fmt.Sprintf("%s%d-%s", prefix, i, name)
		}
		if ctx.Err() != nil {
			return failed("cancelled")
		}
		// A hard link publishes the complete file atomically and never replaces an existing name.
		if err := root.Link(tempName, fileName); errors.Is(err, os.ErrExist) {
			continue
		} else if err != nil {
			return failed("download_failed")
		}
		if ctx.Err() != nil {
			_ = root.Remove(fileName)
			return failed("cancelled")
		}
		result["fileName"], result["savedPath"] = fileName, filepath.Join(dir, fileName)
		result["sizeBytes"], result["sha256"] = n, checksum
		result["sourceJobUrl"], result["downloadedAt"] = meta["web_url"], time.Now().UTC().Format(time.RFC3339)
		result["status"] = "downloaded"
		return result, nil
	}
	return failed("download_failed")
}

func artifactDirectoryAllowed(dir string) bool {
	// Windows can expand an 8.3 name or change casing when resolving a
	// directory. Check filesystem entries instead of comparing spellings.
	for current := dir; ; current = filepath.Dir(current) {
		info, err := os.Lstat(current)
		if err != nil || !info.IsDir() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return false
		}
		if filepath.Dir(current) == current {
			return true
		}
	}
}

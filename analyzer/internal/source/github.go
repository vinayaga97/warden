// Package source fetches repository contents from GitHub.
package source

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"time"

	"github.com/vinayaga97/warden/analyzer/internal/snapshot"
)

// Typed errors let the HTTP layer map failures to status codes, which the
// Workflow then maps to retry / don't-retry.
var (
	ErrInvalidInput = errors.New("invalid repository or ref")
	ErrNotFound     = errors.New("repository or ref not found (or not accessible with the configured token)")
	ErrRateLimited  = errors.New("GitHub rate limit or abuse detection; retry later")
	ErrUpstream     = errors.New("GitHub returned an unexpected error")
)

var (
	repoRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}/[A-Za-z0-9_.-]{1,100}$`)
	refRe  = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,200}$`)
)

// GitHub fetches tarballs. The zero value is not usable; use NewGitHub.
type GitHub struct {
	BaseURL     string // https://api.github.com, overridable for tests
	CodeloadURL string // https://codeload.github.com: used when no token is configured
	Token       string // optional; raises rate limits and allows private repos
	Client      *http.Client
	Limits      snapshot.Limits
}

// NewGitHub returns a client with production-safe defaults. Note the explicit
// timeout: this codebase must pass its own go.http-client-timeout rule.
func NewGitHub(token string) *GitHub {
	return &GitHub{
		BaseURL:     "https://api.github.com",
		CodeloadURL: "https://codeload.github.com",
		Token:       token,
		Client:      &http.Client{Timeout: 90 * time.Second},
		Limits:      snapshot.DefaultLimits,
	}
}

// ValidateRepo checks owner/name and ref syntax before anything touches the
// network, which also rules out path tricks like "../" in the URL.
func ValidateRepo(repo, ref string) error {
	if !repoRe.MatchString(repo) || !refRe.MatchString(ref) || containsDotDot(repo) || containsDotDot(ref) {
		return ErrInvalidInput
	}
	return nil
}

func containsDotDot(s string) bool {
	for i := 0; i+1 < len(s); i++ {
		if s[i] == '.' && s[i+1] == '.' {
			return true
		}
	}
	return false
}

// Snapshot downloads repo@ref as a tarball and builds a snapshot from the
// stream without touching disk.
func (g *GitHub) Snapshot(ctx context.Context, repo, ref string) (*snapshot.Snapshot, error) {
	if err := ValidateRepo(repo, ref); err != nil {
		return nil, err
	}
	// Without a token, skip the REST API: unauthenticated calls are limited
	// to 60/hour per IP, and container egress IPs are shared. codeload serves
	// the same tarball (same top-level directory layout) without that limit.
	url := fmt.Sprintf("%s/%s/tar.gz/%s", g.CodeloadURL, repo, ref)
	if g.Token != "" {
		url = fmt.Sprintf("%s/repos/%s/tarball/%s", g.BaseURL, repo, ref)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "warden-analyzer")
	if g.Token != "" {
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		req.Header.Set("Authorization", "Bearer "+g.Token)
	}
	resp, err := g.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUpstream, err)
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusOK:
	case resp.StatusCode == http.StatusNotFound:
		return nil, ErrNotFound
	case resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests:
		return nil, ErrRateLimited
	default:
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("%w: status %d", ErrUpstream, resp.StatusCode)
	}
	return snapshot.FromTarGz(resp.Body, g.Limits)
}

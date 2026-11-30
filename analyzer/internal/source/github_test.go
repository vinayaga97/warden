package source

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestValidateRepo(t *testing.T) {
	ok := [][2]string{{"cloudflare/workers-sdk", "main"}, {"a/b", "release/v1.2"}, {"a.b/c_d", "0123abcd"}}
	bad := [][2]string{{"a", "main"}, {"a/b/c", "main"}, {"a/..", "main"}, {"a/b", "../../x"}, {"a/b", "x?y"}, {"a/b", ""}}
	for _, c := range ok {
		if err := ValidateRepo(c[0], c[1]); err != nil {
			t.Errorf("%v should be valid", c)
		}
	}
	for _, c := range bad {
		if err := ValidateRepo(c[0], c[1]); err == nil {
			t.Errorf("%v should be invalid", c)
		}
	}
}

func TestSnapshotFromGitHub(t *testing.T) {
	var gotAuth string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/repos/org/repo/tarball/main":
			var buf bytes.Buffer
			gz := gzip.NewWriter(&buf)
			tw := tar.NewWriter(gz)
			_ = tw.WriteHeader(&tar.Header{Name: "org-repo-sha/README.md", Mode: 0o644, Size: 2, Typeflag: tar.TypeReg})
			_, _ = tw.Write([]byte("hi"))
			_ = tw.Close()
			_ = gz.Close()
			_, _ = w.Write(buf.Bytes())
		case "/repos/org/limited/tarball/main":
			w.WriteHeader(http.StatusForbidden)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	gh := NewGitHub("tok")
	gh.BaseURL = ts.URL

	s, err := gh.Snapshot(context.Background(), "org/repo", "main")
	if err != nil || !s.Has("README.md") || gotAuth != "Bearer tok" {
		t.Fatalf("snapshot: err=%v auth=%q", err, gotAuth)
	}
	if _, err := gh.Snapshot(context.Background(), "org/missing", "main"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if _, err := gh.Snapshot(context.Background(), "org/limited", "main"); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("want ErrRateLimited, got %v", err)
	}
}

func TestSnapshotWithoutTokenUsesCodeload(t *testing.T) {
	var gotPath, gotAuth string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		if r.URL.Path != "/org/repo/tar.gz/0123abc" {
			http.NotFound(w, r)
			return
		}
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		_ = tw.WriteHeader(&tar.Header{Name: "repo-0123abc/README.md", Mode: 0o644, Size: 2, Typeflag: tar.TypeReg})
		_, _ = tw.Write([]byte("hi"))
		_ = tw.Close()
		_ = gz.Close()
		_, _ = w.Write(buf.Bytes())
	}))
	defer ts.Close()
	gh := NewGitHub("")
	gh.CodeloadURL = ts.URL
	gh.BaseURL = "http://127.0.0.1:1" // the rate-limited API must not be touched
	s, err := gh.Snapshot(context.Background(), "org/repo", "0123abc")
	if err != nil || !s.Has("README.md") || gotAuth != "" || gotPath != "/org/repo/tar.gz/0123abc" {
		t.Fatalf("codeload path: err=%v path=%q auth=%q", err, gotPath, gotAuth)
	}
	if _, err := gh.Snapshot(context.Background(), "org/missing", "0123abc"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound from codeload 404, got %v", err)
	}
}

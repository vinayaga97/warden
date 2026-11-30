package snapshot

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"testing"
)

func tarball(t *testing.T, files map[string][]byte, extra func(*tar.Writer)) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, data := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write(data)
	}
	if extra != nil {
		extra(tw)
	}
	_ = tw.Close()
	_ = gz.Close()
	return &buf
}

func TestFromTarGzStripsGitHubPrefixAndFilters(t *testing.T) {
	buf := tarball(t, map[string][]byte{
		"org-repo-abc123/README.md":               []byte("# hi"),
		"org-repo-abc123/node_modules/x/index.js": []byte("skip"),
		"org-repo-abc123/bin/tool":                {0x7f, 'E', 'L', 'F', 0, 1},
	}, func(tw *tar.Writer) {
		_ = tw.WriteHeader(&tar.Header{Name: "org-repo-abc123/link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"})
	})
	s, err := FromTarGz(buf, DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	if s.Len() != 1 || !s.Has("README.md") {
		t.Fatalf("want only README.md, got %d files", s.Len())
	}
	if s.Skipped() != 2 {
		t.Fatalf("want 2 skipped (node_modules, binary), got %d", s.Skipped())
	}
}

func TestFromTarGzDecompressionBomb(t *testing.T) {
	big := bytes.Repeat([]byte("a"), 1<<20)
	buf := tarball(t, map[string][]byte{"r/a.txt": big, "r/b.txt": big}, nil)
	lim := DefaultLimits
	lim.MaxDecompressedBytes = 1 << 20 // smaller than the archive expands to
	if _, err := FromTarGz(buf, lim); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("want ErrTooLarge, got %v", err)
	}
}

func TestFromTarGzSkipsOversizedFiles(t *testing.T) {
	buf := tarball(t, map[string][]byte{"r/big.txt": bytes.Repeat([]byte("a"), 2048), "r/ok.txt": []byte("ok")}, nil)
	lim := DefaultLimits
	lim.MaxFileBytes = 1024
	s, err := FromTarGz(buf, lim)
	if err != nil {
		t.Fatal(err)
	}
	if s.Len() != 1 || !s.Has("ok.txt") {
		t.Fatalf("oversized file should be skipped, not fail the scan")
	}
}

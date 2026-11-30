// Package snapshot builds an immutable, in-memory view of a repository's text
// files. Every rule runs against a Snapshot, so rules never touch the network
// or the filesystem and are trivially testable with in-memory fixtures.
package snapshot

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// File is a single text file in the snapshot. Path is slash-separated and
// relative to the repository root.
type File struct {
	Path string
	Data []byte
}

// Limits bound the work done for a single snapshot. They exist because the
// analyzer ingests untrusted archives: without them a single tarball bomb
// could take down a shared container instance.
type Limits struct {
	MaxFileBytes         int64 // files larger than this are skipped (not an error)
	MaxTotalBytes        int64 // sum of retained file bytes
	MaxFiles             int   // number of retained files
	MaxDecompressedBytes int64 // hard cap on bytes read out of a gzip stream
}

// DefaultLimits are sized for "a typical service repo" on a small container.
var DefaultLimits = Limits{
	MaxFileBytes:         1 << 20,   // 1 MiB
	MaxTotalBytes:        256 << 20, // 256 MiB
	MaxFiles:             50_000,
	MaxDecompressedBytes: 1 << 30, // 1 GiB
}

// ErrTooLarge is returned when a hard limit is exceeded.
var ErrTooLarge = errors.New("snapshot: repository exceeds size limits")

// Snapshot is safe for concurrent reads once built.
type Snapshot struct {
	files   []File
	index   map[string]int
	skipped int
	bytes   int64
}

// skipDirs are never interesting for standards checks and are often huge.
var skipDirs = map[string]bool{
	".git": true, "node_modules": true, "vendor": true, "dist": true,
	"build": true, ".next": true, ".wrangler": true, "target": true,
}

// New builds a snapshot from already-loaded files. Intended for tests.
func New(files ...File) *Snapshot {
	b := newBuilder(DefaultLimits)
	for _, f := range files {
		_ = b.add(f.Path, f.Data)
	}
	return b.finish()
}

// Files returns all files sorted by path. Callers must not mutate the result.
func (s *Snapshot) Files() []File { return s.files }

// Len is the number of retained files.
func (s *Snapshot) Len() int { return len(s.files) }

// Skipped counts files dropped because they were binary, too large or excluded.
func (s *Snapshot) Skipped() int { return s.skipped }

// Bytes is the total size of retained files.
func (s *Snapshot) Bytes() int64 { return s.bytes }

// Get returns the file at p, if present.
func (s *Snapshot) Get(p string) (File, bool) {
	i, ok := s.index[p]
	if !ok {
		return File{}, false
	}
	return s.files[i], true
}

// Has reports whether p exists.
func (s *Snapshot) Has(p string) bool { _, ok := s.index[p]; return ok }

// Filter returns files whose path satisfies keep.
func (s *Snapshot) Filter(keep func(p string) bool) []File {
	var out []File
	for _, f := range s.files {
		if keep(f.Path) {
			out = append(out, f)
		}
	}
	return out
}

// Without returns a new snapshot without files matching drop. Used to apply
// policy-wide excludes once instead of in every rule.
func (s *Snapshot) Without(drop func(p string) bool) *Snapshot {
	out := &Snapshot{index: make(map[string]int, len(s.files)), skipped: s.skipped}
	for _, f := range s.files {
		if drop(f.Path) {
			out.skipped++
			continue
		}
		out.index[f.Path] = len(out.files)
		out.files = append(out.files, f)
		out.bytes += int64(len(f.Data))
	}
	return out
}

// FromTarGz reads a gzipped tarball such as the one GitHub serves from
// /repos/{owner}/{repo}/tarball/{ref}. GitHub wraps the tree in a single
// top-level "{owner}-{repo}-{sha}/" directory, which is stripped.
func FromTarGz(r io.Reader, lim Limits) (*Snapshot, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("snapshot: open gzip: %w", err)
	}
	defer gz.Close()

	capped := &cappedReader{r: gz, remaining: lim.MaxDecompressedBytes}
	tr := tar.NewReader(capped)
	b := newBuilder(lim)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if capped.exceeded {
				return nil, ErrTooLarge
			}
			return nil, fmt.Errorf("snapshot: read tar: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue // symlinks, dirs, devices: ignore; never follow links
		}
		p := stripFirstSegment(path.Clean(hdr.Name))
		if p == "" || strings.HasPrefix(p, "../") || hdr.Size > lim.MaxFileBytes || inSkippedDir(p) {
			b.skipped++
			continue
		}
		data, err := io.ReadAll(io.LimitReader(tr, lim.MaxFileBytes+1))
		if err != nil {
			if capped.exceeded {
				return nil, ErrTooLarge
			}
			return nil, fmt.Errorf("snapshot: read %s: %w", p, err)
		}
		if err := b.add(p, data); err != nil {
			return nil, err
		}
	}
	return b.finish(), nil
}

// FromDir walks a local directory (used by the CLI / CI mode).
func FromDir(root string, lim Limits) (*Snapshot, error) {
	b := newBuilder(lim)
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel != "." && skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Size() > lim.MaxFileBytes {
			b.skipped++
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return b.add(rel, data)
	})
	if err != nil {
		return nil, err
	}
	return b.finish(), nil
}

type builder struct {
	lim     Limits
	files   []File
	skipped int
	bytes   int64
}

func newBuilder(lim Limits) *builder { return &builder{lim: lim} }

func (b *builder) add(p string, data []byte) error {
	if int64(len(data)) > b.lim.MaxFileBytes || isBinary(data) {
		b.skipped++
		return nil
	}
	if len(b.files) >= b.lim.MaxFiles || b.bytes+int64(len(data)) > b.lim.MaxTotalBytes {
		return ErrTooLarge
	}
	b.files = append(b.files, File{Path: p, Data: data})
	b.bytes += int64(len(data))
	return nil
}

func (b *builder) finish() *Snapshot {
	sort.Slice(b.files, func(i, j int) bool { return b.files[i].Path < b.files[j].Path })
	s := &Snapshot{files: b.files, index: make(map[string]int, len(b.files)), skipped: b.skipped, bytes: b.bytes}
	for i, f := range b.files {
		s.index[f.Path] = i
	}
	return s
}

func isBinary(data []byte) bool {
	n := len(data)
	if n > 8000 {
		n = 8000
	}
	return bytes.IndexByte(data[:n], 0) >= 0
}

func inSkippedDir(p string) bool {
	for _, seg := range strings.Split(path.Dir(p), "/") {
		if skipDirs[seg] {
			return true
		}
	}
	return false
}

func stripFirstSegment(p string) string {
	if i := strings.IndexByte(p, '/'); i >= 0 {
		return p[i+1:]
	}
	return ""
}

type cappedReader struct {
	r         io.Reader
	remaining int64
	exceeded  bool
}

func (c *cappedReader) Read(p []byte) (int, error) {
	if c.remaining <= 0 {
		c.exceeded = true
		return 0, ErrTooLarge
	}
	if int64(len(p)) > c.remaining {
		p = p[:c.remaining]
	}
	n, err := c.r.Read(p)
	c.remaining -= int64(n)
	return n, err
}

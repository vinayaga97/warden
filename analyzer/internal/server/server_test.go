package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vinayaga97/warden/analyzer/internal/policy"
	"github.com/vinayaga97/warden/analyzer/internal/snapshot"
	"github.com/vinayaga97/warden/analyzer/internal/source"
)

type fakeFetcher struct {
	snap    *snapshot.Snapshot
	err     error
	started chan struct{} // signalled when a scan holds the slot
	block   chan struct{} // released by the test
}

func (f fakeFetcher) Snapshot(ctx context.Context, _, _ string) (*snapshot.Snapshot, error) {
	if f.block != nil {
		f.started <- struct{}{}
		<-f.block
	}
	return f.snap, f.err
}

func newTestServer(f Fetcher, conc int) *httptest.Server {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	return httptest.NewServer(New(f, policy.Default(), log, conc).Handler())
}

func post(t *testing.T, url, body string) *http.Response {
	t.Helper()
	resp, err := http.Post(url+"/v1/scans", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestScanHappyPath(t *testing.T) {
	snap := snapshot.New(snapshot.File{Path: "README.md", Data: []byte("# x")})
	ts := newTestServer(fakeFetcher{snap: snap}, 2)
	defer ts.Close()
	resp := post(t, ts.URL, `{"repo":"org/repo","ref":"0123abc"}`)
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	var out ScanResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if out.Repo != "org/repo" || out.Report == nil || out.Pass {
		t.Fatalf("missing CODEOWNERS should fail: %+v", out.Report.Summary)
	}
}

func TestScanErrorMapping(t *testing.T) {
	tests := []struct {
		name string
		body string
		err  error
		want int
	}{
		{"invalid repo", `{"repo":"../etc","ref":"main"}`, nil, 400},
		{"unknown field", `{"repo":"a/b","ref":"main","x":1}`, nil, 400},
		{"not found", `{"repo":"a/b","ref":"main"}`, source.ErrNotFound, 404},
		{"rate limited", `{"repo":"a/b","ref":"main"}`, source.ErrRateLimited, 503},
		{"too large", `{"repo":"a/b","ref":"main"}`, snapshot.ErrTooLarge, 413},
		{"bad waiver", `{"repo":"a/b","ref":"main","waivers":[{"ruleId":"nope","reason":"x"}]}`, nil, 400},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ts := newTestServer(fakeFetcher{snap: snapshot.New(), err: tt.err}, 2)
			defer ts.Close()
			resp := post(t, ts.URL, tt.body)
			resp.Body.Close()
			if resp.StatusCode != tt.want {
				t.Fatalf("got %d want %d", resp.StatusCode, tt.want)
			}
		})
	}
}

func TestAdmissionControlReturns503(t *testing.T) {
	f := fakeFetcher{snap: snapshot.New(), started: make(chan struct{}, 1), block: make(chan struct{})}
	ts := newTestServer(f, 1)
	defer ts.Close()

	done := make(chan int)
	go func() {
		resp, err := http.Post(ts.URL+"/v1/scans", "application/json", strings.NewReader(`{"repo":"a/b","ref":"main"}`))
		if err != nil {
			done <- -1
			return
		}
		resp.Body.Close()
		done <- resp.StatusCode
	}()
	<-f.started // first scan now holds the only slot

	resp := post(t, ts.URL, `{"repo":"a/b","ref":"main"}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("want 503 with Retry-After at capacity, got %d", resp.StatusCode)
	}
	close(f.block)
	if code := <-done; code != http.StatusOK {
		t.Fatalf("first scan should complete with 200, got %d", code)
	}
}

// TestWaiverContractFromWorker pins the JSON the TypeScript Workflow sends
// (src/shared/types.ts AnalyzerWaiver): RFC 3339 expiry, no extra fields.
func TestWaiverContractFromWorker(t *testing.T) {
	snap := snapshot.New(snapshot.File{Path: "x/a.go", Data: []byte("package x\n\nfunc F() { panic(1) }\n")})
	ts := newTestServer(fakeFetcher{snap: snap}, 2)
	defer ts.Close()
	body := `{"repo":"a/b","ref":"0123abc","waivers":[{"id":"wvr_1","ruleId":"go.no-panic-in-library","path":"x/**","reason":"frozen samples, tracked in EX-12","approvedBy":"lead","expiresAt":"2099-01-01T00:00:00.000Z"}]}`
	resp := post(t, ts.URL, body)
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("worker waiver payload rejected: %d", resp.StatusCode)
	}
	var out ScanResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if out.Summary.Waived != 1 {
		t.Fatalf("waiver not applied: %+v", out.Summary)
	}
	// A drifting payload (extra fields) must fail loudly, not be half-applied.
	bad := post(t, ts.URL, `{"repo":"a/b","ref":"0123abc","waivers":[{"id":"w","repo":"a/b","ruleId":"go.no-panic-in-library","path":"**","reason":"long enough reason"}]}`)
	bad.Body.Close()
	if bad.StatusCode != 400 {
		t.Fatalf("unknown waiver fields must be rejected, got %d", bad.StatusCode)
	}
}

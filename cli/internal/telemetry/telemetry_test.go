package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	collogs "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	"google.golang.org/protobuf/proto"
)

func clearEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{"OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT",
		"OTEL_EXPORTER_OTLP_PROTOCOL", "OTEL_SDK_DISABLED", "TERRIER_LOG_LEVEL", "TERRIER_LOG_CONTENT"} {
		t.Setenv(k, "")
	}
}

// fake items: nothing here is a real title or URL
const (
	fakeTitle = "架空の記事: 猫と量子コンピュータ"
	fakeURL   = "https://example.invalid/private/fake-article?token=fake"
)

func readLines(t *testing.T, stateDir string) []string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(LogDir(stateDir), "terrier-cli-*.jsonl"))
	if len(files) != 1 {
		t.Fatalf("log files = %v", files)
	}
	b, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func TestFileHasOTLPJSON(t *testing.T) {
	clearEnv(t)
	dir := t.TempDir()
	tel := Setup(context.Background(), Options{Version: "9.9.9", StateDir: dir})
	ctx, end := tel.Start(context.Background(), "ingest")
	Logger().InfoContext(ctx, "item created", "item.id", "01hx2kq8w3e5r7t9y1v3j5m7pa", "item.type", "clip", "count", 3)
	Logger().Info("no ctx; still in the command's trace", "n", 1)
	Logger().Debug("debug is off by default")
	end(nil)
	tel.Shutdown()

	lines := readLines(t, dir)
	if len(lines) != 4 { // started, item created, no ctx, finished
		t.Fatalf("%d lines: %v", len(lines), lines)
	}
	var traceIDs = map[string]bool{}
	for _, l := range lines {
		var req struct {
			ResourceLogs []struct {
				Resource struct {
					Attributes []struct {
						Key   string
						Value struct{ StringValue string }
					}
				}
				ScopeLogs []struct {
					LogRecords []struct {
						TimeUnixNano, ObservedTimeUnixNano, SeverityText, TraceID, SpanID string
						SeverityNumber                                                    int
						Body                                                              struct{ StringValue string }
						Attributes                                                        []struct {
							Key   string
							Value struct {
								StringValue string
								IntValue    string
							}
						}
					}
				}
			}
		}
		if err := json.Unmarshal([]byte(l), &req); err != nil {
			t.Fatalf("not JSON: %v: %s", err, l)
		}
		res := map[string]string{}
		for _, a := range req.ResourceLogs[0].Resource.Attributes {
			res[a.Key] = a.Value.StringValue
		}
		if res["service.name"] != "terrier-cli" || res["service.version"] != "9.9.9" || res["os.type"] == "" {
			t.Errorf("resource = %v", res)
		}
		r := req.ResourceLogs[0].ScopeLogs[0].LogRecords[0]
		if r.TimeUnixNano == "" || r.TimeUnixNano == "0" || r.ObservedTimeUnixNano == "" || r.SeverityNumber != 9 || r.SeverityText != "INFO" || r.Body.StringValue == "" {
			t.Errorf("record = %+v", r)
		}
		if len(r.TraceID) != 32 || len(r.SpanID) != 16 {
			t.Errorf("ids = %q %q", r.TraceID, r.SpanID)
		}
		traceIDs[r.TraceID] = true
		if r.Body.StringValue == "item created" {
			got := map[string]string{}
			for _, a := range r.Attributes {
				got[a.Key] = a.Value.StringValue + a.Value.IntValue
			}
			if got["item.id"] != "01hx2kq8w3e5r7t9y1v3j5m7pa" || got["count"] != "3" {
				t.Errorf("attrs = %v", got)
			}
		}
	}
	if len(traceIDs) != 1 {
		t.Errorf("records are in %d traces, want 1", len(traceIDs))
	}
}

func TestDebugLevel(t *testing.T) {
	clearEnv(t)
	t.Setenv("TERRIER_LOG_LEVEL", "debug")
	dir := t.TempDir()
	tel := Setup(context.Background(), Options{StateDir: dir})
	Logger().Debug("now visible")
	tel.Shutdown()
	if l := readLines(t, dir); len(l) != 1 || !strings.Contains(l[0], "now visible") || !strings.Contains(l[0], `"severityText":"DEBUG"`) {
		t.Errorf("lines = %v", l)
	}
}

func logFake(ctx context.Context) {
	Logger().InfoContext(ctx, "item processed", "item.id", "01hx2kq8w3e5r7t9y1v3j5m7pa", Content("title", fakeTitle), Content("url", fakeURL),
		Content("path", "/Users/fake/Library/x.md"), Err(&os.PathError{Op: "open", Path: "/Users/fake/" + fakeTitle, Err: os.ErrNotExist}))
}

func TestDefaultHidesContent(t *testing.T) {
	clearEnv(t)
	dir := t.TempDir()
	tel := Setup(context.Background(), Options{StateDir: dir})
	ctx, end := tel.Start(context.Background(), "ingest")
	logFake(ctx)
	// a raw error would reach the bridge as exception.message: Err() exists to avoid that
	end(&os.PathError{Op: "open", Path: fakeURL, Err: os.ErrNotExist})
	tel.Shutdown()
	all := strings.Join(readLines(t, dir), "\n")
	for _, secret := range []string{fakeTitle, "猫", "example.invalid", "token=fake", "/Users/fake", "no such file"} {
		if strings.Contains(all, secret) {
			t.Errorf("log leaks %q:\n%s", secret, all)
		}
	}
	for _, want := range []string{"01hx2kq8w3e5r7t9y1v3j5m7pa", `"title.length"`, `"url.length"`, `"error.type"`, "*fs.PathError"} {
		if !strings.Contains(all, want) {
			t.Errorf("log lacks %q:\n%s", want, all)
		}
	}
}

func TestContentOptIn(t *testing.T) {
	clearEnv(t)
	t.Setenv("TERRIER_LOG_CONTENT", "1")
	dir := t.TempDir()
	tel := Setup(context.Background(), Options{StateDir: dir})
	ctx, end := tel.Start(context.Background(), "ingest")
	logFake(ctx)
	end(nil)
	tel.Shutdown()
	all := strings.Join(readLines(t, dir), "\n")
	for _, want := range []string{fakeTitle, "example.invalid", "/Users/fake/Library/x.md", "error.message"} {
		if !strings.Contains(all, want) {
			t.Errorf("log lacks %q with TERRIER_LOG_CONTENT=1", want)
		}
	}
}

type fakeCollector struct {
	mu     sync.Mutex
	logs   []*collogs.ExportLogsServiceRequest
	traces int
}

func (f *fakeCollector) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.URL.Path {
	case "/v1/logs":
		var req collogs.ExportLogsServiceRequest
		if err := proto.Unmarshal(b, &req); err == nil {
			f.logs = append(f.logs, &req)
		}
		w.Header().Set("Content-Type", "application/x-protobuf")
	case "/v1/traces":
		f.traces++
		w.Header().Set("Content-Type", "application/x-protobuf")
	}
	w.WriteHeader(200)
}

func TestSendsOTLPToEndpoint(t *testing.T) {
	clearEnv(t)
	fc := &fakeCollector{}
	srv := httptest.NewServer(fc)
	defer srv.Close()
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", srv.URL)
	dir := t.TempDir()
	tel := Setup(context.Background(), Options{Version: "1.2.3", StateDir: dir})
	ctx, end := tel.Start(context.Background(), "index build", attribute.Bool("full", true))
	Logger().WarnContext(ctx, "sent over OTLP", "item.id", "01hx2kq8w3e5r7t9y1v3j5m7pa", Content("title", fakeTitle))
	end(nil)
	tel.Shutdown()

	fc.mu.Lock()
	defer fc.mu.Unlock()
	if fc.traces == 0 {
		t.Error("no spans were sent to /v1/traces")
	}
	var found bool
	for _, req := range fc.logs {
		attrs := map[string]string{}
		for _, a := range req.ResourceLogs[0].Resource.Attributes {
			attrs[a.Key] = a.Value.GetStringValue()
		}
		if attrs["service.name"] != "terrier-cli" || attrs["service.version"] != "1.2.3" {
			t.Errorf("resource = %v", attrs)
		}
		for _, sl := range req.ResourceLogs[0].ScopeLogs {
			for _, r := range sl.LogRecords {
				if len(r.TraceId) != 16 || len(r.SpanId) != 8 {
					t.Errorf("ids missing on %q", r.Body.GetStringValue())
				}
				if r.Body.GetStringValue() == "sent over OTLP" {
					found = true
					if r.SeverityText != "WARN" {
						t.Errorf("severity = %q", r.SeverityText)
					}
				}
				if bytes.Contains([]byte(r.String()), []byte(fakeTitle)) {
					t.Errorf("title leaked over OTLP")
				}
			}
		}
	}
	if !found {
		t.Errorf("the record did not reach the endpoint (%d requests)", len(fc.logs))
	}
	// the file still gets it too
	if l := readLines(t, dir); len(l) < 3 {
		t.Errorf("file lines = %d", len(l))
	}
}

func TestUnreachableEndpointDoesNotBreakFile(t *testing.T) {
	clearEnv(t)
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://127.0.0.1:1")
	dir := t.TempDir()
	start := time.Now()
	tel := Setup(context.Background(), Options{StateDir: dir})
	Logger().Info("still written")
	tel.Shutdown()
	if time.Since(start) > 30*time.Second {
		t.Error("shutdown hung")
	}
	if l := readLines(t, dir); len(l) != 1 {
		t.Errorf("lines = %v", l)
	}
}

func TestDisabled(t *testing.T) {
	clearEnv(t)
	t.Setenv("OTEL_SDK_DISABLED", "true")
	dir := t.TempDir()
	tel := Setup(context.Background(), Options{StateDir: dir})
	Logger().Info("nothing")
	tel.Shutdown()
	if _, err := os.Stat(LogDir(dir)); err == nil {
		t.Error("a log directory was created while disabled")
	}
}

func TestDailyFileRotationAndLimits(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.Local)
	for _, n := range []string{
		"terrier-cli-2026-11-01.jsonl", "terrier-cli-2026-11-24.jsonl", "terrier-cli-2026-11-25.jsonl", "terrier-cli-2026-11-26.jsonl",
		"terrier-app-2026-11-01.jsonl", "notes.txt",
	} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	w := newDailyFile(dir, "terrier-cli")
	w.now = func() time.Time { return now }
	w.max = 10
	if err := w.Write([]byte("12345\n")); err != nil {
		t.Fatal(err)
	}
	if err := w.Write([]byte("67890\n")); err != nil { // over the cap: dropped
		t.Fatal(err)
	}
	now = now.AddDate(0, 0, 1)
	if err := w.Write([]byte("next day\n")); err != nil {
		t.Fatal(err)
	}
	w.Close()
	read := func(n string) string { b, _ := os.ReadFile(filepath.Join(dir, n)); return string(b) }
	if read("terrier-cli-2026-12-09.jsonl") != "12345\n" || read("terrier-cli-2026-12-10.jsonl") != "next day\n" {
		t.Errorf("files: %q %q", read("terrier-cli-2026-12-09.jsonl"), read("terrier-cli-2026-12-10.jsonl"))
	}
	for n, want := range map[string]bool{
		"terrier-cli-2026-11-01.jsonl": false, // older than 14 days: deleted
		"terrier-cli-2026-11-24.jsonl": false,
		"terrier-cli-2026-11-25.jsonl": false,
		"terrier-cli-2026-11-26.jsonl": true, // 14 days back from the 10th
		"terrier-app-2026-11-01.jsonl": true, // another service's file is not ours to delete
		"notes.txt":                    true,
	} {
		if _, err := os.Stat(filepath.Join(dir, n)); (err == nil) != want {
			t.Errorf("%s exists=%v want %v", n, err == nil, want)
		}
	}
	if st, _ := os.Stat(filepath.Join(dir, "terrier-cli-2026-12-09.jsonl")); st.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", st.Mode().Perm())
	}
}

package main

import (
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	collogs "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	"google.golang.org/protobuf/proto"
)

func telemetryEnv(t *testing.T) (tmp, state string) {
	t.Helper()
	tmp = t.TempDir()
	state = filepath.Join(tmp, "state")
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(tmp, "cache"))
	t.Setenv("TERRIER_ROOT", "")
	for _, k := range []string{"OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT",
		"OTEL_EXPORTER_OTLP_PROTOCOL", "OTEL_SDK_DISABLED", "TERRIER_LOG_LEVEL", "TERRIER_LOG_CONTENT"} {
		t.Setenv(k, "")
	}
	return tmp, state
}

func cliLog(t *testing.T, state string) string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(state, "terrier", "logs", "terrier-cli-*.jsonl"))
	if len(files) != 1 {
		t.Fatalf("log files = %v", files)
	}
	b, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// 既定の設定では、作り物の資料の題・URL・本文・パスがログに出ない。
func TestLogsHideContentByDefault(t *testing.T) {
	tmp, state := telemetryEnv(t)
	sqlText, err := os.ReadFile("../../internal/nou/testdata/nou-fixture.sql")
	if err != nil {
		t.Fatal(err)
	}
	dbp := filepath.Join(tmp, "nou.db")
	db, _ := sql.Open("sqlite", dbp)
	if _, err := db.Exec(string(sqlText)); err != nil {
		t.Fatal(err)
	}
	db.Close()
	root := filepath.Join(tmp, "架空の置き場")
	fakeURL := "https://example.invalid/private/fake-article?token=fake"
	for _, args := range [][]string{
		{"nou", "import", "--db", dbp, "--root", root},
		{"index", "build", "--root", root},
		{"inbox", "add", fakeURL, "--root", root, "--note", "架空のメモ", "--title", "架空の題"},
		{"ingest", "--root", root}, // example.invalid は引けないので取り込みは失敗する(エラーの文に URL が入る)
		{"check", "--root", root},
	} {
		if code := realMain(args); code != 0 {
			t.Fatalf("%v → %d", args, code)
		}
	}
	log := cliLog(t, state)
	for _, secret := range []string{"Transformer", "機械学習の資料", "本文です", "example.invalid", "token=fake", "架空の", tmp, "nou.db"} {
		if strings.Contains(log, secret) {
			t.Errorf("ログに %q が出ている", secret)
		}
	}
	for _, want := range []string{`"service.name"`, "terrier-cli", `"stringValue":"ingest"`, "index built", "nou import finished", "capture failed", `"error.type"`, `"traceId"`} {
		if !strings.Contains(log, want) {
			t.Errorf("ログに %q が無い", want)
		}
	}
	// 1 回の実行は 1 つのトレースにまとまる: ingest の記録は同じ traceId を持つ
	traces := map[string]bool{}
	for _, l := range strings.Split(strings.TrimSpace(log), "\n") {
		if strings.Contains(l, "capture failed") || strings.Contains(l, "ingest finished") || strings.Contains(l, "index built") {
			i := strings.Index(l, `"traceId":"`)
			if i < 0 {
				t.Fatalf("traceId が無い: %s", l)
			}
			traces[l[i+11:i+11+32]] = true
		}
	}
	if len(traces) < 2 { // コマンドごと(index build と ingest)に別のトレース
		t.Errorf("traces = %v", traces)
	}
}

func TestLogsSendToEndpoint(t *testing.T) {
	tmp, state := telemetryEnv(t)
	var mu sync.Mutex
	var reqs []*collogs.ExportLogsServiceRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.URL.Path == "/v1/logs" {
			var req collogs.ExportLogsServiceRequest
			if proto.Unmarshal(b, &req) == nil {
				mu.Lock()
				reqs = append(reqs, &req)
				mu.Unlock()
			}
		}
		w.Header().Set("Content-Type", "application/x-protobuf")
	}))
	defer srv.Close()
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", srv.URL)
	root := filepath.Join(tmp, "root")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if code := realMain([]string{"check", "--root", root}); code != 0 {
		t.Fatal(code)
	}
	mu.Lock()
	defer mu.Unlock()
	var msgs []string
	for _, req := range reqs {
		for _, sl := range req.ResourceLogs[0].ScopeLogs {
			for _, r := range sl.LogRecords {
				msgs = append(msgs, r.Body.GetStringValue())
			}
		}
	}
	if strings.Join(msgs, ",") != "started,check finished,finished" {
		t.Errorf("送られた記録 = %v", msgs)
	}
	if !strings.Contains(cliLog(t, state), "check finished") {
		t.Error("ファイルにも出るはず")
	}
}

func TestHelpIsNotLoggedAsFailure(t *testing.T) {
	_, state := telemetryEnv(t)
	if code := realMain([]string{"ingest", "-h"}); code != 0 {
		t.Fatal(code)
	}
	log := cliLog(t, state)
	if strings.Contains(log, `"failed"`) || strings.Contains(log, "ERROR") {
		t.Errorf("-h が失敗として記録された:\n%s", log)
	}
}

func TestCommandNameIsAFixedString(t *testing.T) {
	for args, want := range map[string]string{
		"ingest": "ingest", "index build": "index build", "nou import": "nou import", "inbox add": "inbox add",
		"inbox https://example.invalid/doc?token=fake": "", "nou /Users/fake/x.db": "", "bogus": "", "": "",
	} {
		if got := commandName(strings.Fields(args)); got != want {
			t.Errorf("commandName(%q) = %q, want %q", args, got, want)
		}
	}
}

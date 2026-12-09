package telemetry

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	sdklog "go.opentelemetry.io/otel/sdk/log"
)

const (
	// KeepDays is how many days of log files are kept (older ones are deleted
	// when a process starts logging).
	KeepDays = 14
	// MaxFileBytes caps one day's file; once reached, that day's later records
	// are dropped. The cap and KeepDays bound the directory at about
	// 2 services × 14 days × 8 MiB.
	MaxFileBytes = 8 << 20
)

// LogDir is <state dir>/logs.
func LogDir(stateDir string) string { return filepath.Join(stateDir, "logs") }

// dailyFile appends lines to <dir>/<prefix>-YYYY-MM-DD.jsonl (local date),
// mode 0600 in a 0700 directory, and removes this prefix's files older than
// KeepDays.
type dailyFile struct {
	mu     sync.Mutex
	dir    string
	prefix string
	now    func() time.Time
	max    int64
	keep   int

	f    *os.File
	day  string
	size int64
}

func newDailyFile(dir, prefix string) *dailyFile {
	return &dailyFile{dir: dir, prefix: prefix, now: time.Now, max: MaxFileBytes, keep: KeepDays}
}

func (d *dailyFile) Write(line []byte) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	day := d.now().Format("2006-01-02")
	if d.f == nil || day != d.day {
		if err := d.open(day); err != nil {
			return err
		}
	}
	if d.size+int64(len(line)) > d.max {
		return nil // dropped: this day's file is full
	}
	n, err := d.f.Write(line)
	d.size += int64(n)
	return err
}

func (d *dailyFile) open(day string) error {
	if d.f != nil {
		d.f.Close()
		d.f = nil
	}
	if err := os.MkdirAll(d.dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(d.dir, d.prefix+"-"+day+".jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	d.f, d.day, d.size = f, day, st.Size()
	d.prune(day)
	return nil
}

// prune deletes this prefix's files dated more than keep days before today.
func (d *dailyFile) prune(today string) {
	t, err := time.ParseInLocation("2006-01-02", today, time.Local)
	if err != nil {
		return
	}
	oldest := t.AddDate(0, 0, -d.keep).Format("2006-01-02")
	ents, err := os.ReadDir(d.dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		name := e.Name()
		if !strings.HasPrefix(name, d.prefix+"-") || !strings.HasSuffix(name, ".jsonl") {
			continue
		}
		stamp := strings.TrimSuffix(strings.TrimPrefix(name, d.prefix+"-"), ".jsonl")
		if _, err := time.Parse("2006-01-02", stamp); err != nil {
			continue // not ours (e.g. terrier-cli-foo-… has a longer stamp)
		}
		if stamp < oldest {
			_ = os.Remove(filepath.Join(d.dir, name))
		}
	}
}

func (d *dailyFile) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.f == nil {
		return nil
	}
	err := d.f.Close()
	d.f = nil
	return err
}

// fileExporter writes each log record as one OTLP/JSON line.
type fileExporter struct{ w *dailyFile }

func (e *fileExporter) Export(_ context.Context, records []sdklog.Record) error {
	for _, r := range records {
		line, err := encodeRecord(r)
		if err != nil {
			return err
		}
		if err := e.w.Write(line); err != nil {
			return err
		}
	}
	return nil
}

func (e *fileExporter) Shutdown(context.Context) error   { return e.w.Close() }
func (e *fileExporter) ForceFlush(context.Context) error { return nil }

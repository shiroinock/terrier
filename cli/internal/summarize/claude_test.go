package summarize

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func realOutput(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/claude-real.json")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func kindOf(err error) Kind {
	var e *Error
	if errors.As(err, &e) {
		return e.Kind
	}
	return ""
}

func TestParseOutputOfARealRun(t *testing.T) {
	a, err := parseOutput(realOutput(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Points) != 5 || a.Model != "claude-sonnet-5-5" || !strings.Contains(a.Points[1], "キャッシュ") {
		t.Errorf("%+v", a)
	}
}

func TestParseOutputRejectsWhatDoesNotFitTheSchema(t *testing.T) {
	long := strings.Repeat("あ", 201)
	for name, tc := range map[string]struct {
		in   string
		kind Kind
	}{
		"JSON でない":     {"not json", KindBadOutput},
		"答えが形違い":       {`{"is_error":false,"structured_output":{"summary":"x"}}`, KindBadOutput},
		"点が 0":         {`{"is_error":false,"structured_output":{"points":[]}}`, KindBadOutput},
		"点が 6":         {`{"is_error":false,"structured_output":{"points":["a","b","c","d","e","f"]}}`, KindBadOutput},
		"空の点":          {`{"is_error":false,"structured_output":{"points":["a","  "]}}`, KindBadOutput},
		"長すぎる点":        {`{"is_error":false,"structured_output":{"points":["` + long + `"]}}`, KindBadOutput},
		"空の答え":         {`{"is_error":false,"result":""}`, KindBadOutput},
		"答えのあとに続きがある":  {`{"is_error":false,"result":"{\"points\":[\"a\"]}}"}`, KindBadOutput},
		"定義にない項目":      {`{"is_error":false,"result":"{\"points\":[\"a\"],\"extra\":1}"}`, KindBadOutput},
		"lang が文字列でない": {`{"is_error":false,"result":"{\"points\":[\"a\"],\"lang\":3}"}`, KindBadOutput},
		"空白を詰める前に長い":   {`{"is_error":false,"structured_output":{"points":["` + strings.Repeat("あ ", 101) + `"]}}`, KindBadOutput},
		"ログインが切れた(文)":  {`{"is_error":true,"result":"Not logged in · Please run /login"}`, KindLogin},
		"認証が拒まれた":      {`{"is_error":true,"result":"x","api_error_status":401}`, KindLogin},
		"利用上限":         {`{"is_error":true,"result":"Claude usage limit reached"}`, KindLimit},
		"混み合い":         {`{"is_error":true,"result":"x","api_error_status":529}`, KindLimit},
		"claude のエラー":  {`{"is_error":true,"result":"something broke"}`, KindFailed},
	} {
		if _, err := parseOutput([]byte(tc.in)); kindOf(err) != tc.kind {
			t.Errorf("%s: %v", name, err)
		}
	}
	// structured_output が無ければ result の JSON を読む。点は 1 行にそろえる
	a, err := parseOutput([]byte(`{"is_error":false,"result":"{\"points\":[\"一 行目\\n二行目\"]}"}`))
	if err != nil || a.Points[0] != "一 行目 二行目" || a.Model != "sonnet" {
		t.Errorf("%+v %v", a, err)
	}
}

// fakeClaude writes a script that records how it was called and prints `body`.
func fakeClaude(t *testing.T, dir, body string, exit int) string {
	t.Helper()
	p := filepath.Join(dir, "claude")
	script := "#!/bin/sh\n" +
		"printf '%s\\n' \"$@\" > \"" + dir + "/argv\"\n" +
		"pwd > \"" + dir + "/cwd\"\n" +
		"cat > \"" + dir + "/stdin\"\n" +
		"if [ -f \"" + dir + "/sleep\" ]; then exec sleep 30; fi\n" +
		"cat \"" + dir + "/out\"\n" +
		"exit " + string(rune('0'+exit)) + "\n"
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "out"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestClaudeCallShape(t *testing.T) {
	dir := t.TempDir()
	bin := fakeClaude(t, dir, string(realOutput(t)), 0)
	work := filepath.Join(t.TempDir(), "claude-cwd")
	c := &Claude{Bin: bin, Dir: work}
	a, err := c.Run(context.Background(), "秘密の本文 PROMPT")
	if err != nil || len(a.Points) != 5 {
		t.Fatalf("%v %v", a, err)
	}
	argv, _ := os.ReadFile(filepath.Join(dir, "argv"))
	args := strings.Split(strings.TrimSpace(string(argv)), "\n")
	has := func(a ...string) bool {
		for i := range args {
			ok := i+len(a) <= len(args)
			for j := 0; ok && j < len(a); j++ {
				ok = args[i+j] == a[j]
			}
			if ok {
				return true
			}
		}
		return false
	}
	for _, w := range [][]string{{"-p"}, {"--no-session-persistence"}, {"--output-format", "json"}, {"--json-schema", Schema}, {"--tools", ""},
		{"--strict-mcp-config"}, {"--permission-mode", "dontAsk"}, {"--setting-sources", "user"}, {"--model", "sonnet"}} {
		if !has(w...) {
			t.Errorf("%v が無い: %v", w, args)
		}
	}
	if strings.Contains(string(argv), "秘密の本文") {
		t.Error("投稿の文が引数(ps で見える)に出た")
	}
	if in, _ := os.ReadFile(filepath.Join(dir, "stdin")); string(in) != "秘密の本文 PROMPT" {
		t.Errorf("標準入力: %q", in)
	}
	if cwd, _ := os.ReadFile(filepath.Join(dir, "cwd")); !strings.HasSuffix(strings.TrimSpace(string(cwd)), "claude-cwd") {
		t.Errorf("作業のフォルダ: %q", cwd)
	}
}

func TestClaudeFailures(t *testing.T) {
	dir := t.TempDir()
	// 形の違う答え
	bin := fakeClaude(t, dir, `{"is_error":false,"structured_output":{"points":[]}}`, 0)
	if _, err := (&Claude{Bin: bin, Dir: t.TempDir()}).Run(context.Background(), "p"); kindOf(err) != KindBadOutput {
		t.Errorf("形の違い: %v", err)
	}
	// 終わりのコードが 0 でない + ログインの文(標準出力の JSON)
	bin = fakeClaude(t, dir, `{"is_error":true,"result":"Not logged in · Please run /login"}`, 1)
	if _, err := (&Claude{Bin: bin, Dir: t.TempDir()}).Run(context.Background(), "p"); kindOf(err) != KindLogin {
		t.Errorf("ログイン: %v", err)
	}
	// 時間切れ
	bin = fakeClaude(t, dir, string(realOutput(t)), 0)
	_ = os.WriteFile(filepath.Join(dir, "sleep"), nil, 0o644)
	start := time.Now()
	if _, err := (&Claude{Bin: bin, Dir: t.TempDir(), Timeout: 300 * time.Millisecond}).Run(context.Background(), "p"); kindOf(err) != KindTimeout {
		t.Errorf("時間切れ: %v", err)
	}
	if time.Since(start) > 10*time.Second {
		t.Error("時間切れで止まらなかった")
	}
	// 起動できない: 指した実行ファイルが無い・PATH にも無い
	if _, err := (&Claude{Bin: filepath.Join(dir, "nothing"), Dir: t.TempDir()}).Run(context.Background(), "p"); kindOf(err) != KindUnavailable {
		t.Errorf("起動できない: %v", err)
	}
	t.Setenv("TERRIER_CLAUDE", "")
	realPath := os.Getenv("PATH") // the fake script needs cat: not the same /usr/bin on every system
	t.Setenv("PATH", t.TempDir())
	if _, err := (&Claude{Dir: t.TempDir()}).Run(context.Background(), "p"); kindOf(err) != KindUnavailable {
		t.Errorf("PATH に無い: %v", err)
	}
	t.Setenv("PATH", realPath)
	t.Setenv("TERRIER_CLAUDE", bin)
	_ = os.Remove(filepath.Join(dir, "sleep"))
	if a, err := (&Claude{Dir: t.TempDir()}).Run(context.Background(), "p"); err != nil || len(a.Points) != 5 {
		t.Errorf("$TERRIER_CLAUDE で指す: %v", err)
	}
}

// 本物の claude で、作り物の投稿を 1 回だけ流す。TERRIER_REAL_CLAUDE=1 のときだけ(契約の使用量を使う)。
func TestRealClaudeOnce(t *testing.T) {
	if os.Getenv("TERRIER_REAL_CLAUDE") != "1" {
		t.Skip("TERRIER_REAL_CLAUDE=1 のときだけ流す")
	}
	c := &Claude{Dir: t.TempDir()}
	p := Prompt(Input{Name: "作り物の太郎", Username: "sample_taro", Published: "2026-12-19T22:03:00+09:00",
		Post: "キャッシュを量子化すると推論が速くなる、という話。8bit に落としても精度はほとんど変わらず、速度は 1.4 倍になった。"})
	a, err := c.Run(context.Background(), p)
	if err != nil || len(a.Points) < 1 || !strings.Contains(a.Model, "sonnet") {
		t.Fatalf("%+v %v", a, err)
	}
}

// claude が終わったあとも、残した子がパイプを持ち続けるとき(ErrWaitDelay)は、出た答えを読む。
func TestAChildHoldingThePipeDoesNotHideTheAnswer(t *testing.T) {
	old := waitDelay
	waitDelay = 200 * time.Millisecond
	defer func() { waitDelay = old }()
	dir := t.TempDir()
	bin := filepath.Join(dir, "claude")
	script := "#!/bin/sh\ncat > /dev/null\nprintf '%s' '{\"is_error\":false,\"structured_output\":{\"points\":[\"要点\"]}}'\nsleep 5 &\nexit 0\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	a, err := (&Claude{Bin: bin, Dir: dir}).Run(context.Background(), "p")
	if err != nil || len(a.Points) != 1 {
		t.Fatalf("%+v %v", a, err)
	}
}

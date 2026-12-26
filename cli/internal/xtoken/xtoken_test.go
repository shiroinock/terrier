package xtoken

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func rec() Record {
	return Record{ClientID: "CID", Refresh: "refresh-ONE_two~3", Access: "acc+/=", ExpiresAt: time.Date(2026, 12, 21, 3, 0, 0, 0, time.UTC)}
}

func TestFileStore(t *testing.T) {
	s := &FileStore{Dir: filepath.Join(t.TempDir(), "state")}
	if _, err := s.Load("123"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("%v", err)
	}
	if err := s.Save("123", rec()); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load("123")
	if err != nil || got.Refresh != rec().Refresh || !got.ExpiresAt.Equal(rec().ExpiresAt) {
		t.Fatalf("%+v %v", got, err)
	}
	if st, _ := os.Stat(s.path("123")); st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode())
	}
	if ents, _ := os.ReadDir(s.Dir); len(ents) != 1 {
		t.Errorf("一時ファイルが残った: %v", ents)
	}
	r2 := rec()
	r2.Refresh = "next"
	if err := s.Save("123", r2); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Load("123"); got.Refresh != "next" {
		t.Errorf("上書きされない: %+v", got)
	}
	if err := s.Delete("123"); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete("123"); err != nil {
		t.Errorf("無いものを消して失敗: %v", err)
	}
	if _, err := s.Load("../x"); err == nil {
		t.Error("数字でないアカウントを受けた")
	}
}

// fakeSecurity is a shell script that behaves like the three commands of `security` that are used,
// keeping the items in files; it records the arguments it was given.
func fakeSecurity(t *testing.T) (bin, dir string) {
	t.Helper()
	dir = t.TempDir()
	script := `#!/bin/sh
d="` + dir + `"
echo "$@" >> "$d/argv"
item() { echo "$d/item-$1"; }
add() { # add-generic-password -U -s S -a A -w V
  a=""; w=""
  while [ $# -gt 0 ]; do case "$1" in -a) a="$2"; shift;; -w) w="$2"; shift;; esac; shift; done
  [ -n "$FAIL_ADD" ] && return 0
  printf '%s' "$w" > "$(item "$a")"
}
if [ "$1" = "-i" ]; then
  read -r line
  echo "stdin: $line" >> "$d/stdin"
  set -- $line
  case "$1" in add-generic-password) shift; add "$@";; esac
  exit 0
fi
case "$1" in
  find-generic-password) a=""; while [ $# -gt 0 ]; do [ "$1" = "-a" ] && a="$2"; shift; done
    [ -f "$(item "$a")" ] || exit 44; cat "$(item "$a")"; echo;;
  delete-generic-password) a=""; while [ $# -gt 0 ]; do [ "$1" = "-a" ] && a="$2"; shift; done
    if [ -z "$a" ]; then f=$(ls "$d"/item-* 2>/dev/null | head -1); [ -n "$f" ] || exit 44; rm "$f"
    else [ -f "$(item "$a")" ] || exit 44; rm "$(item "$a")"; fi;;
  *) exit 1;;
esac
`
	bin = filepath.Join(dir, "security")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, dir
}

func TestKeychainStoreNeverPutsTheTokenInTheArguments(t *testing.T) {
	bin, dir := fakeSecurity(t)
	s := &KeychainStore{Bin: bin}
	if _, err := s.Load("123"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("%v", err)
	}
	if err := s.Save("123", rec()); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load("123")
	if err != nil || got.Refresh != rec().Refresh || got.Access != rec().Access || got.ClientID != "CID" {
		t.Fatalf("%+v %v", got, err)
	}
	argv, _ := os.ReadFile(filepath.Join(dir, "argv"))
	for _, secret := range []string{"refresh-ONE", "acc+", "CID"} {
		if strings.Contains(string(argv), secret) {
			t.Errorf("引数に %q が出た(ps で見える):\n%s", secret, argv)
		}
	}
	in, _ := os.ReadFile(filepath.Join(dir, "stdin"))
	if !strings.Contains(string(in), "add-generic-password -U -s terrier-x -a 123 -w ") {
		t.Errorf("標準入力: %s", in)
	}
	if err := s.Delete("123"); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete("123"); err != nil {
		t.Errorf("無いものを消して失敗: %v", err)
	}
	if _, err := s.Load("123"); !errors.Is(err, ErrNotFound) {
		t.Errorf("%v", err)
	}
}

func TestKeychainSaveThatDidNotWorkIsAnError(t *testing.T) {
	bin, _ := fakeSecurity(t)
	t.Setenv("FAIL_ADD", "1") // security -i says nothing when a command fails: the read-back finds it
	err := (&KeychainStore{Bin: bin}).Save("123", rec())
	if err == nil || !strings.Contains(err.Error(), "読み返せない") {
		t.Errorf("%v", err)
	}
}

func TestKeychainWithoutTheCommand(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if _, err := (&KeychainStore{}).Load("123"); err == nil || !strings.Contains(err.Error(), "security") {
		t.Errorf("%v", err)
	}
}

func TestOpen(t *testing.T) {
	t.Setenv("TERRIER_X_TOKEN_STORE", "file")
	if s, err := Open(t.TempDir()); err != nil || s.Name() != "ファイル" {
		t.Errorf("%v %v", s, err)
	}
	t.Setenv("TERRIER_X_TOKEN_STORE", "keychain")
	if s, err := Open(t.TempDir()); err != nil || s.Name() != "キーチェーン" {
		t.Errorf("%v %v", s, err)
	}
	t.Setenv("TERRIER_X_TOKEN_STORE", "さあ")
	if _, err := Open(t.TempDir()); err == nil {
		t.Error("知らない指定を受けた")
	}
}

func TestDeleteAllTakesTheTokensOfEveryAccount(t *testing.T) {
	bin, _ := fakeSecurity(t)
	k := &KeychainStore{Bin: bin}
	for _, a := range []string{"111", "222", "333"} {
		if err := k.Save(a, rec()); err != nil {
			t.Fatal(err)
		}
	}
	if err := k.DeleteAll(); err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{"111", "222", "333"} {
		if _, err := k.Load(a); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s が残っている: %v", a, err)
		}
	}
	if err := k.DeleteAll(); err != nil {
		t.Errorf("何も無いときは成功: %v", err)
	}
	dir := t.TempDir()
	f := &FileStore{Dir: dir}
	for _, a := range []string{"111", "222"} {
		if err := f.Save(a, rec()); err != nil {
			t.Fatal(err)
		}
	}
	other := filepath.Join(dir, "other.json")
	_ = os.WriteFile(other, []byte("{}"), 0o600)
	if err := f.DeleteAll(); err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "x-token-*.json")); len(left) != 0 {
		t.Errorf("%v", left)
	}
	if _, err := os.Stat(other); err != nil {
		t.Error("トークンでないファイルを消した")
	}
	var _ Purger = k
	var _ Purger = f
}

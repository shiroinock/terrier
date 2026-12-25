// Package xtoken keeps the tokens of the X login: in the macOS keychain, or (where there is no
// keychain) in a file only the person can read. The refresh token of X is used once and replaced at
// every refresh, so it is written back each time.
package xtoken

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// Service is the name of the keychain item.
const Service = "terrier-x"

// Record is what is kept for one login.
type Record struct {
	ClientID  string    `json:"client_id"`
	Refresh   string    `json:"refresh_token"`
	Access    string    `json:"access_token,omitempty"`
	ExpiresAt time.Time `json:"expires_at,omitempty"` // when Access stops working
}

// ErrNotFound is returned when nothing is stored for the account.
var ErrNotFound = errors.New("トークンが無い")

// ErrCorrupt is returned when what is stored cannot be read (a half-written file, a garbled value).
var ErrCorrupt = errors.New("保存したトークンが読めない")

// Store keeps the record of one account (the X user id).
type Store interface {
	Load(account string) (*Record, error)
	Save(account string, r Record) error
	Delete(account string) error
	Name() string
}

// Purger is a Store that can also delete the tokens of every account at once (the end of the contract:
// the account is not known when the state of the sync cannot be read).
type Purger interface {
	DeleteAll() error
}

var accountForm = regexp.MustCompile(`^[0-9]{1,20}$`)

func checkAccount(a string) error {
	if !accountForm.MatchString(a) {
		return errors.New("アカウントの id が数字でない")
	}
	return nil
}

// ---- file ----

// FileStore keeps a record in Dir/x-token-<account>.json (mode 0600).
type FileStore struct{ Dir string }

// Name says where the tokens are.
func (s *FileStore) Name() string { return "ファイル" }

func (s *FileStore) path(a string) string { return filepath.Join(s.Dir, "x-token-"+a+".json") }

// Load reads the record.
func (s *FileStore) Load(a string) (*Record, error) {
	if err := checkAccount(a); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(s.path(a))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var r Record
	if err := json.Unmarshal(b, &r); err != nil || r.Refresh == "" {
		return nil, ErrCorrupt
	}
	return &r, nil
}

// Save writes the record: a temporary file next to it, then a rename.
func (s *FileStore) Save(a string, r Record) error {
	if err := checkAccount(a); err != nil {
		return err
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(s.Dir, ".x-token-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(append(b, '\n')); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, s.path(a))
}

// Delete removes the record; nothing to remove is fine.
func (s *FileStore) Delete(a string) error {
	if err := checkAccount(a); err != nil {
		return err
	}
	if err := os.Remove(s.path(a)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// DeleteAll removes the records of every account in Dir.
func (s *FileStore) DeleteAll() error {
	files, err := filepath.Glob(filepath.Join(s.Dir, "x-token-*.json"))
	if err != nil {
		return err
	}
	// what a Save that was cut short left behind holds a token too
	left, err := filepath.Glob(filepath.Join(s.Dir, ".x-token-*"))
	if err != nil {
		return err
	}
	files = append(files, left...)
	var errs []error
	for _, f := range files {
		if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// ---- keychain ----

// KeychainStore keeps a record in the macOS login keychain through the `security` command, found on
// PATH (or Bin). The value is given on the standard input of `security -i`, never as an argument, so
// it does not show in the process list.
type KeychainStore struct{ Bin string }

// Name says where the tokens are.
func (s *KeychainStore) Name() string { return "キーチェーン" }

func (s *KeychainStore) bin() (string, error) {
	if s.Bin != "" {
		return s.Bin, nil
	}
	p, err := exec.LookPath("security")
	if err != nil {
		return "", errors.New("security コマンドが PATH に無い(macOS のキーチェーンを使えない)")
	}
	return p, nil
}

// The value is the record as JSON in base64url: nothing in it needs quoting.
func encode(r Record) (string, error) {
	b, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func decode(s string) (*Record, error) {
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return nil, ErrCorrupt
	}
	var r Record
	if err := json.Unmarshal(b, &r); err != nil || r.Refresh == "" {
		return nil, ErrCorrupt
	}
	return &r, nil
}

// notFound is the exit status of `security` when the item does not exist.
const notFound = 44

func (s *KeychainStore) run(stdin string, args ...string) (string, int, error) {
	bin, err := s.bin()
	if err != nil {
		return "", -1, err
	}
	cmd := exec.Command(bin, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err = cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return out.String(), ee.ExitCode(), nil
	}
	if err != nil {
		return "", -1, err
	}
	return out.String(), 0, nil
}

// Load reads the record.
func (s *KeychainStore) Load(a string) (*Record, error) {
	if err := checkAccount(a); err != nil {
		return nil, err
	}
	out, code, err := s.run("", "find-generic-password", "-s", Service, "-a", a, "-w")
	if err != nil {
		return nil, err
	}
	switch code {
	case 0:
		return decode(out)
	case notFound:
		return nil, ErrNotFound
	}
	return nil, fmt.Errorf("キーチェーンから読めない(security が %d で終わった)", code)
}

// Save writes the record, then reads it back: `security -i` does not say through its exit status
// whether a command worked.
func (s *KeychainStore) Save(a string, r Record) error {
	if err := checkAccount(a); err != nil {
		return err
	}
	v, err := encode(r)
	if err != nil {
		return err
	}
	if _, code, err := s.run("add-generic-password -U -s "+Service+" -a "+a+" -w "+v+"\n", "-i"); err != nil {
		return err
	} else if code != 0 {
		return fmt.Errorf("キーチェーンに書けない(security が %d で終わった)", code)
	}
	got, err := s.Load(a)
	if err != nil {
		return fmt.Errorf("キーチェーンに書いたが読み返せない: %w", err)
	}
	if got.Refresh != r.Refresh || got.ClientID != r.ClientID {
		return errors.New("キーチェーンに書いた値が読み返しと合わない")
	}
	return nil
}

// Delete removes the record; nothing to remove is fine.
func (s *KeychainStore) Delete(a string) error {
	if err := checkAccount(a); err != nil {
		return err
	}
	_, code, err := s.run("", "delete-generic-password", "-s", Service, "-a", a)
	if err != nil {
		return err
	}
	if code != 0 && code != notFound {
		return fmt.Errorf("キーチェーンから消せない(security が %d で終わった)", code)
	}
	return nil
}

// DeleteAll removes every item of the service: `security` deletes one match at a time, so it is asked
// again until it says there is none.
func (s *KeychainStore) DeleteAll() error {
	for i := 0; i < 100; i++ {
		_, code, err := s.run("", "delete-generic-password", "-s", Service)
		if err != nil {
			return err
		}
		switch code {
		case 0:
		case notFound:
			return nil
		default:
			return fmt.Errorf("キーチェーンから消せない(security が %d で終わった)", code)
		}
	}
	return errors.New("キーチェーンのトークンが多すぎて消し切れない")
}

// Open picks the store: the keychain on macOS, a file elsewhere. TERRIER_X_TOKEN_STORE=file or
// keychain forces one. dir is where the file store keeps its file (the state directory).
func Open(dir string) (Store, error) {
	switch v := os.Getenv("TERRIER_X_TOKEN_STORE"); v {
	case "file":
		return &FileStore{Dir: dir}, nil
	case "keychain":
		return &KeychainStore{}, nil
	case "":
		if runtime.GOOS == "darwin" {
			if _, err := exec.LookPath("security"); err == nil {
				return &KeychainStore{}, nil
			}
		}
		return &FileStore{Dir: dir}, nil
	default:
		return nil, fmt.Errorf("TERRIER_X_TOKEN_STORE は file か keychain: %q", v)
	}
}

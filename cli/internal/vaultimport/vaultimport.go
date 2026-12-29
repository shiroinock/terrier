// Package vaultimport copies nou's exported Vault (ciphertext only) into the library's vault/ folder.
// It never sees a key: it only checks that nothing was lost or changed on the way.
// The layout is read by TerrierKit's VaultStore.
package vaultimport

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	_ "modernc.org/sqlite"
)

const format = "terrier-vault-import-1"

type Options struct {
	From   string // vault.db・r2/<画像の ID>.bin・SHA256SUMS のあるフォルダ
	Root   string
	DryRun bool
}

type Report struct {
	Records, Tombstones, Blobs int
	Bytes                      int64
	Already                    bool // 同じ写しが、もう置き場にある
}

type record struct {
	ID            string `json:"id"`
	Type          string `json:"record_type"`
	Nonce         string `json:"nonce"`
	Ciphertext    string `json:"ciphertext"`
	CryptoVersion int    `json:"crypto_version"`
	SchemaVersion int    `json:"schema_version"`
	Tombstone     int    `json:"tombstone"`
	UpdatedAt     string `json:"updated_at"`
	Version       int    `json:"version"`
}

type blob struct {
	ID         string `json:"id"`
	ByteSize   int64  `json:"byte_size"`
	OwnerToken string `json:"owner_token"` // 持ち主の資料。鍵が無いと、どれかは分からない
}

type body struct {
	Format  string   `json:"format"`
	VaultID string   `json:"vault_id"`
	Records []record `json:"records"`
	Blobs   []blob   `json:"blobs"`
}

// The app refuses other names too (VaultStore.isSafeName): the ids become file names.
var safeName = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]{0,199}$`)

// Run checks the export, copies it, and reads the copy back.
func Run(o Options) (*Report, error) {
	if inside(o.From, filepath.Join(o.Root, "vault")) {
		return nil, errors.New("書き出しが置き場の vault/ の中にある。元を書き換えないように、外に置いて流す")
	}
	sums, err := verifySums(o.From)
	if err != nil {
		return nil, err
	}
	envelope, b, err := readVerified(filepath.Join(o.From, "vault.db"), sums["vault.db"])
	if err != nil {
		return nil, err
	}
	rep := &Report{Records: len(b.Records), Blobs: len(b.Blobs)}
	for _, r := range b.Records {
		if r.Tombstone != 0 {
			rep.Tombstones++
		}
	}
	src := func(id string) string { return filepath.Join(o.From, "r2", id+".bin") }
	for _, a := range b.Blobs {
		if _, ok := sums["r2/"+a.ID+".bin"]; !ok {
			return nil, fmt.Errorf("SHA256SUMS に無い画像がある")
		}
		st, err := os.Stat(src(a.ID))
		if err != nil {
			return nil, fmt.Errorf("画像の暗号文が無い: %w", err)
		}
		if st.Size() != a.ByteSize {
			return nil, fmt.Errorf("画像の暗号文の大きさが、記録と違う: %s", src(a.ID))
		}
		rep.Bytes += a.ByteSize
	}
	if n := len(sums) - 1; n != len(b.Blobs) { // vault.db のほか
		return nil, fmt.Errorf("画像の数が合わない: 記録は %d 枚、ファイルは %d 枚", len(b.Blobs), n)
	}

	raw, err := json.Marshal(b)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(o.Root, "vault", b.VaultID)
	used, err := inUse(dir)
	if err != nil {
		return nil, err
	}
	if used != "" {
		// もう使い始めた保管庫に、写し直して混ぜない
		if same(filepath.Join(dir, "import.vault"), raw) && same(filepath.Join(dir, "key.json"), envelope) {
			rep.Already = true
			return rep, verifyCopy(dir, b, sums)
		}
		return nil, fmt.Errorf("この保管庫は、もう置き場にある(%s)。中身が写しと違うか、iCloud からまだ落ちてきていない。上書きしないので、止めた", used)
	}
	if p := filepath.Join(dir, "import.vault"); !same(p, raw) {
		if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			return nil, errors.New("この保管庫の別の写しが、もう置き場にある。上書きしないので、止めた")
		}
	}
	if o.DryRun {
		return rep, nil
	}
	for _, a := range b.Blobs {
		c, err := os.ReadFile(src(a.ID))
		if err != nil {
			return nil, err
		}
		// 確かめたあとに元が変わっていたら、置く前に止まる
		if fmt.Sprintf("%x", sha256.Sum256(c)) != sums["r2/"+a.ID+".bin"] {
			return nil, fmt.Errorf("写しているあいだに、元の画像が変わった: %s", src(a.ID))
		}
		if err := place(filepath.Join(dir, "blobs", a.ID), c); err != nil {
			return nil, err
		}
	}
	if err := place(filepath.Join(dir, "import.vault"), raw); err != nil {
		return nil, err
	}
	if err := verifyCopy(dir, b, sums); err != nil {
		return nil, err
	}
	// アプリは key.json のあるフォルダを保管庫と見る。全部そろってから、最後に置く
	return rep, place(filepath.Join(dir, "key.json"), envelope)
}

// inside reports whether p is dir or under it, following symlinks.
func inside(p, dir string) bool {
	real := func(s string) string {
		if a, err := filepath.Abs(s); err == nil {
			s = a
		}
		if e, err := filepath.EvalSymlinks(s); err == nil {
			s = e
		}
		return s
	}
	rel, err := filepath.Rel(real(dir), real(p))
	return err == nil && filepath.IsLocal(rel)
}

// inUse returns what shows that the vault is already in the library, "" if nothing does. key.json is written
// last, so a run that stopped half way does not count. A file that iCloud has not downloaded yet is there as
// ".<name>.icloud", and the files of another Mac may arrive before its key.json.
func inUse(dir string) (string, error) {
	for _, n := range []string{"key.json", ".key.json.icloud", ".import.vault.icloud"} {
		if _, err := os.Lstat(filepath.Join(dir, n)); err == nil {
			return n, nil
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
	}
	for _, sub := range []string{"base", "changes", "blobs"} {
		ents, err := os.ReadDir(filepath.Join(dir, sub))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		for _, e := range ents {
			if sub != "blobs" || strings.HasSuffix(e.Name(), ".icloud") {
				return sub, nil
			}
		}
	}
	return "", nil
}

func same(path string, want []byte) bool {
	got, err := os.ReadFile(path)
	return err == nil && bytes.Equal(got, want)
}

// place writes a new file. An existing one is kept if it is the same (a run that stopped half way), and never overwritten.
func place(path string, data []byte) error {
	if same(path, data) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".writing-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err = errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	if err := os.Link(tmp.Name(), path); err != nil { // rename と違い、あるものを上書きしない
		return fmt.Errorf("置けなかった(もう別の中身のファイルがある?): %w", err)
	}
	return nil
}

func verifyCopy(dir string, b *body, sums map[string]string) error {
	for _, a := range b.Blobs {
		got, err := sum(filepath.Join(dir, "blobs", a.ID))
		if err != nil {
			return err
		}
		if got != sums["r2/"+a.ID+".bin"] {
			return fmt.Errorf("写した画像のハッシュが合わない: %s", filepath.Join(dir, "blobs", a.ID))
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, "import.vault"))
	if err != nil {
		return err
	}
	var back body
	if err := json.Unmarshal(raw, &back); err != nil {
		return err
	}
	if back.VaultID != b.VaultID || len(back.Records) != len(b.Records) || !slices.Equal(back.Blobs, b.Blobs) {
		return errors.New("写した記録か画像の一覧が、元と違う")
	}
	for i := range back.Records {
		if back.Records[i] != b.Records[i] {
			return errors.New("写した記録が、元と違う")
		}
	}
	return nil
}

func sum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// verifySums checks every file listed in SHA256SUMS, and returns path → hash.
func verifySums(dir string) (map[string]string, error) {
	f, err := os.Open(filepath.Join(dir, "SHA256SUMS"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		hash, name, ok := strings.Cut(line, " ")
		name = strings.TrimPrefix(strings.TrimLeft(name, " *"), "./")
		if !ok || len(hash) != 64 || !filepath.IsLocal(name) {
			return nil, errors.New("SHA256SUMS が読めない行を含む")
		}
		if name != "vault.db" && !strings.HasPrefix(name, "r2/") {
			continue // 書き出しの SQL など、写しに使わないもの
		}
		got, err := sum(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		if got != strings.ToLower(hash) {
			return nil, fmt.Errorf("ハッシュが合わない: %s", name)
		}
		out[name] = got
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if _, ok := out["vault.db"]; !ok {
		return nil, errors.New("SHA256SUMS に vault.db が無い")
	}
	return out, nil
}

// readVerified reads a private copy of the database whose bytes match the hash, so that what is
// imported is what was checked even if the original is replaced meanwhile.
func readVerified(path, want string) ([]byte, *body, error) {
	// immutable で開くと、-wal に残っている分は見えない。抜けたまま写さない
	for _, suffix := range []string{"-wal", "-journal"} {
		if st, err := os.Stat(path + suffix); err == nil && st.Size() > 0 {
			return nil, nil, fmt.Errorf("vault.db%s が残っている。書き出しを閉じ終えて(sqlite3 で開いて PRAGMA wal_checkpoint(TRUNCATE))、SHA256SUMS を作り直す", suffix)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != want {
		return nil, nil, errors.New("確かめているあいだに、vault.db が変わった")
	}
	tmp, err := os.MkdirTemp("", "terrier-vault-")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(tmp)
	copied := filepath.Join(tmp, "vault.db")
	if err := os.WriteFile(copied, data, 0o600); err != nil {
		return nil, nil, err
	}
	return readDB(copied)
}

func readDB(path string) (envelope []byte, b *body, err error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, nil, err
	}
	// immutable: 元のフォルダに -wal や -shm を作らない
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: abs, RawQuery: "mode=ro&immutable=1"}).String())
	if err != nil {
		return nil, nil, err
	}
	defer db.Close()
	b = &body{Format: format, Records: []record{}, Blobs: []blob{}}
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM vaults`).Scan(&n); err != nil {
		return nil, nil, err
	}
	if n != 1 {
		return nil, nil, fmt.Errorf("保管庫が %d つある(1 つだけを写せる)", n)
	}
	var env string
	if err := db.QueryRow(`SELECT id, envelope FROM vaults`).Scan(&b.VaultID, &env); err != nil {
		return nil, nil, err
	}
	var e struct {
		VaultID   string `json:"vault_id"`
		Version   int    `json:"version"`
		KDF       string `json:"kdf"`
		Salt      string `json:"salt"`
		Algorithm string `json:"wrap_algorithm"`
		Nonce     string `json:"nonce"`
		Wrapped   string `json:"wrapped_master_key"`
		Verifier  string `json:"auth_verifier"`
	}
	if err := json.Unmarshal([]byte(env), &e); err != nil {
		return nil, nil, errors.New("鍵を包んだものが読めない")
	}
	if e.VaultID != b.VaultID || e.Version != 1 || !safeName.MatchString(b.VaultID) {
		return nil, nil, errors.New("鍵を包んだものが、保管庫と合わないか、知らない版")
	}
	// アプリが読む項目(TerrierKit の VaultEnvelope)
	if e.KDF != "HKDF-SHA-256" || e.Algorithm != "AES-256-GCM" || e.Salt == "" || e.Nonce == "" || e.Wrapped == "" || e.Verifier == "" {
		return nil, nil, errors.New("鍵を包んだものに、足りない項目か、知らない方式がある")
	}
	rows, err := db.Query(`SELECT id, record_type, nonce, ciphertext, crypto_version, schema_version, tombstone, updated_at, version FROM vault_records WHERE vault_id = ? ORDER BY id`, b.VaultID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var r record
		if err := rows.Scan(&r.ID, &r.Type, &r.Nonce, &r.Ciphertext, &r.CryptoVersion, &r.SchemaVersion, &r.Tombstone, &r.UpdatedAt, &r.Version); err != nil {
			return nil, nil, err
		}
		if r.CryptoVersion != 1 || r.SchemaVersion != 1 {
			return nil, nil, fmt.Errorf("知らない暗号の版の記録がある(%d/%d)", r.CryptoVersion, r.SchemaVersion)
		}
		b.Records = append(b.Records, r)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	at, err := db.Query(`SELECT id, byte_size, owner_token FROM vault_attachments WHERE vault_id = ? ORDER BY id`, b.VaultID)
	if err != nil {
		return nil, nil, err
	}
	defer at.Close()
	for at.Next() {
		var a blob
		if err := at.Scan(&a.ID, &a.ByteSize, &a.OwnerToken); err != nil {
			return nil, nil, err
		}
		if !safeName.MatchString(a.ID) {
			return nil, nil, errors.New("ファイル名にできない画像の ID がある")
		}
		b.Blobs = append(b.Blobs, a)
	}
	return []byte(env), b, at.Err()
}

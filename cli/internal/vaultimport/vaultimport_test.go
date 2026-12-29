package vaultimport

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const env = `{"version":1,"vault_id":"v-1","kdf":"HKDF-SHA-256","salt":"s","wrap_algorithm":"AES-256-GCM","nonce":"n","wrapped_master_key":"w","auth_verifier":"a"}`

// 中身は暗号文のつもりの、作り物の文字。
func export(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "vault.db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE vaults (id TEXT PRIMARY KEY, envelope TEXT, auth_verifier TEXT, created_at TEXT, updated_at TEXT, version INTEGER)`,
		`CREATE TABLE vault_records (vault_id TEXT, id TEXT, record_type TEXT, nonce TEXT, ciphertext TEXT, crypto_version INTEGER, schema_version INTEGER, tombstone INTEGER, updated_at TEXT, version INTEGER)`,
		`CREATE TABLE vault_attachments (vault_id TEXT, id TEXT, owner_token TEXT, object_key TEXT, byte_size INTEGER, created_at TEXT)`,
		`INSERT INTO vaults VALUES ('v-1', '` + env + `', '', '', '', 1)`,
		`INSERT INTO vault_records VALUES ('v-1','a','item','n1','c1',1,1,0,'2026-01-01T00:00:00.000Z',3), ('v-1','b','item','n2','c2',1,1,1,'2026-01-01T00:00:00.000Z',4)`,
		`INSERT INTO vault_attachments VALUES ('v-1','img-1','o','k',5,'')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	write(t, filepath.Join(dir, "r2", "img-1.bin"), "bytes")
	resum(t, dir)
	return dir
}

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func resum(t *testing.T, dir string) {
	t.Helper()
	var out strings.Builder
	files, _ := filepath.Glob(filepath.Join(dir, "r2", "*"))
	for _, f := range append(files, filepath.Join(dir, "vault.db")) {
		b, _ := os.ReadFile(f)
		rel, _ := filepath.Rel(dir, f)
		fmt.Fprintf(&out, "%x  %s\n", sha256.Sum256(b), rel)
	}
	write(t, filepath.Join(dir, "SHA256SUMS"), out.String())
}

func tree(t *testing.T, dir string) string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, _ error) error {
		if d != nil && !d.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			b, _ := os.ReadFile(p)
			out = append(out, fmt.Sprintf("%s %x", rel, sha256.Sum256(b)))
		}
		return nil
	})
	return strings.Join(out, "\n")
}

func TestRun(t *testing.T) {
	from, root := export(t), t.TempDir()
	before := tree(t, from)
	if _, err := Run(Options{From: from, Root: root, DryRun: true}); err != nil {
		t.Fatal(err)
	}
	if got := tree(t, root); got != "" {
		t.Fatalf("試しに流しただけで書いた: %s", got)
	}
	// 途中で止まった前の回の残りがあっても続けられる
	write(t, filepath.Join(root, "vault/v-1/blobs/img-1"), "bytes")
	rep, err := Run(Options{From: from, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if *rep != (Report{Records: 2, Tombstones: 1, Blobs: 1, Bytes: 5}) {
		t.Errorf("%+v", *rep)
	}
	if tree(t, from) != before {
		t.Error("元のフォルダが変わった")
	}
	want := `{"format":"terrier-vault-import-1","vault_id":"v-1","records":[{"id":"a","record_type":"item","nonce":"n1","ciphertext":"c1","crypto_version":1,"schema_version":1,"tombstone":0,"updated_at":"2026-01-01T00:00:00.000Z","version":3},`
	if b, _ := os.ReadFile(filepath.Join(root, "vault/v-1/import.vault")); !strings.HasPrefix(string(b), want) {
		t.Errorf("import.vault: %s", b)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "vault/v-1/import.vault")); !strings.HasSuffix(string(b), `"blobs":[{"id":"img-1","byte_size":5,"owner_token":"o"}]}`) {
		t.Errorf("画像の一覧: %s", b)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "vault/v-1/key.json")); string(b) != env {
		t.Errorf("key.json: %s", b)
	}
	copied := tree(t, root)
	if strings.Contains(copied, ".writing") {
		t.Error("書きかけが残った")
	}
	rep, err = Run(Options{From: from, Root: root})
	if err != nil || !rep.Already || tree(t, root) != copied {
		t.Errorf("2 回目: %+v %v", rep, err)
	}
	// アプリが詰め直したあと(import.vault が無い)には、写し直さない
	os.Remove(filepath.Join(root, "vault/v-1/import.vault"))
	copied = tree(t, root)
	if _, err := Run(Options{From: from, Root: root}); err == nil || tree(t, root) != copied {
		t.Errorf("使い始めた保管庫に書いた: %v", err)
	}
}

func TestRunStopsWhenSomethingIsWrong(t *testing.T) {
	exec := func(q string) func(*testing.T, string) {
		return func(t *testing.T, dir string) {
			db, _ := sql.Open("sqlite", filepath.Join(dir, "vault.db"))
			defer db.Close()
			if _, err := db.Exec(q); err != nil {
				t.Fatal(err)
			}
			db.Close()
			resum(t, dir)
		}
	}
	for name, breakIt := range map[string]func(*testing.T, string){
		"画像が変わった":    func(t *testing.T, d string) { write(t, filepath.Join(d, "r2/img-1.bin"), "BYTES") },
		"DB が変わった":   func(t *testing.T, d string) { write(t, filepath.Join(d, "vault.db"), "x") },
		"画像が無い":      func(t *testing.T, d string) { os.Remove(filepath.Join(d, "r2/img-1.bin")) },
		"一覧に無い画像":    exec(`INSERT INTO vault_attachments VALUES ('v-1','img-2','o','k2',5,'')`),
		"大きさが違う":     exec(`UPDATE vault_attachments SET byte_size = 6`),
		"余った画像":      exec(`DELETE FROM vault_attachments`),
		"知らない暗号の版":   exec(`UPDATE vault_records SET crypto_version = 2`),
		"外へ出る画像の名前":  exec(`UPDATE vault_attachments SET id = '../img-1'`),
		"外へ出る保管庫の名前": exec(`UPDATE vaults SET id = '..', envelope = replace(envelope, 'v-1', '..')`),
		"鍵が別の保管庫のもの": exec(`UPDATE vaults SET envelope = replace(envelope, 'v-1', 'other')`),
		"鍵の項目が足りない":  exec(`UPDATE vaults SET envelope = json_remove(envelope, '$.salt')`),
		"WAL が残っている": func(t *testing.T, d string) { write(t, filepath.Join(d, "vault.db-wal"), "x") },
	} {
		t.Run(name, func(t *testing.T) {
			from, root := export(t), t.TempDir()
			breakIt(t, from)
			if _, err := Run(Options{From: from, Root: root}); err == nil {
				t.Error("止まらなかった")
			}
			if got := tree(t, root); got != "" {
				t.Errorf("書いた: %s", got)
			}
		})
	}
}

// ほかの Mac が使い始めた保管庫の一部だけが、iCloud から届いている。
func TestRunDoesNotMixIntoAVaultStillArriving(t *testing.T) {
	for _, f := range []string{".key.json.icloud", ".import.vault.icloud", "base/x.vault", "changes/.x.vault.icloud", "blobs/.img-1.icloud", "import.vault"} {
		from, root := export(t), t.TempDir()
		write(t, filepath.Join(root, "vault/v-1", f), "x")
		before := tree(t, root)
		if _, err := Run(Options{From: from, Root: root}); err == nil || tree(t, root) != before {
			t.Errorf("%s があるのに書いた: %v", f, err)
		}
	}
}

func TestRunDoesNotWriteIntoTheExport(t *testing.T) {
	from, root := export(t), t.TempDir()
	in := filepath.Join(root, "vault", "v-1")
	if err := os.MkdirAll(filepath.Dir(in), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(from, in); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(in, link); err != nil {
		t.Fatal(err)
	}
	before := tree(t, root)
	for _, f := range []string{in, link} {
		if _, err := Run(Options{From: f, Root: root}); err == nil || tree(t, root) != before {
			t.Errorf("元のフォルダに書いた: %v", err)
		}
	}
}

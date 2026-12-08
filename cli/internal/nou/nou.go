// Package nou imports an exported nou D1 database (sqlite, opened read-only)
// into the terrier folder layout (design §2).
package nou

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/shiroinock/terrier/cli/internal/doc"
	"github.com/shiroinock/terrier/cli/internal/slug"
	"github.com/shiroinock/terrier/cli/internal/ulid"
	"gopkg.in/yaml.v3"
	_ "modernc.org/sqlite"
)

var jst = time.FixedZone("JST", 9*3600)

// Options of Import.
type Options struct {
	DB          string // exported nou sqlite
	Root        string // terrier folder
	Attachments string // folder with downloaded R2 objects (optional)
	DryRun      bool
}

// Report is what Import did.
type Report struct {
	Created     map[string]int // by type: clip / note / video / collection
	Updated     int
	Unchanged   int
	EditedLocal []string // nou ids not rewritten because they were edited here
	MergedTags  []string
	MixedStatus []string
	NoParent    []string // collections without a parent
	Dropped     map[string]int
	Attachments struct{ Copied, Missing int }
	MissingAtt  []string
}

type nouItem struct {
	ID, Title, URL, Thumb, VideoID, Status string
	Created, Updated, Archived, Published  string
	IsCollection                           bool
	Kind                                   string
	Order                                  sql.NullInt64
}

type sub struct {
	ID, SourceURL, Kind, Name, Folder, Videos, Shorts string
}

type att struct {
	Key, Filename string
	Position      int
}

type existing struct {
	Path, ID, Updated, NouUpdated string
	Unreadable                    bool // frontmatter is broken: never overwrite
}

// Import runs the import. It is safe to run again.
func Import(o Options) (*Report, error) {
	db, err := openRO(o.DB)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("nou の DB が開けない: %w", err)
	}
	if !tableExists(db, "items") {
		return nil, fmt.Errorf("%s に items 表が無い(nou の書き出しではない?)", o.DB)
	}
	rep := &Report{Created: map[string]int{}, Dropped: map[string]int{}}

	items, order, err := loadItems(db)
	if err != nil {
		return nil, err
	}
	subs, err := loadSubs(db)
	if err != nil {
		return nil, err
	}

	// YouTube channel: the channel collection absorbs its 通常動画 / Shorts children.
	channelOf := map[string]*sub{}    // collection id -> channel sub (channel folder itself)
	absorbed := map[string]string{}   // child folder id -> channel folder id
	shortsFolder := map[string]bool{} // child folder ids that mean Shorts
	for i := range subs {
		s := &subs[i]
		if s.Kind != "youtube_channel" {
			continue
		}
		channelOf[s.Folder] = s
		if s.Videos != "" {
			absorbed[s.Videos] = s.Folder
		}
		if s.Shorts != "" {
			absorbed[s.Shorts] = s.Folder
			shortsFolder[s.Shorts] = true
		}
	}

	// relations
	type rel struct{ src, tgt, typ, status string }
	var rels []rel
	rows, err := db.Query(`SELECT source_item_id, target_item_id, relation_type, status FROM item_relations ORDER BY source_item_id, target_item_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r rel
		if err := rows.Scan(&r.src, &r.tgt, &r.typ, &r.status); err != nil {
			rows.Close()
			return nil, err
		}
		rels = append(rels, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	parentsOf := map[string][]string{} // collection nou id -> parent nou ids
	collsOf := map[string][]string{}   // item nou id -> collection nou ids
	relatedOf := map[string][]string{} // item -> referenced items
	relStatuses := map[string]map[string]bool{}
	isShorts := map[string]bool{}
	for _, r := range rels {
		switch r.typ {
		case "contains":
			src := r.src
			if ch, ok := absorbed[src]; ok {
				if shortsFolder[src] {
					isShorts[r.tgt] = true
				}
				src = ch
			}
			child, ok := items[r.tgt]
			if !ok || items[r.src] == nil {
				continue
			}
			if _, skip := absorbed[r.tgt]; skip {
				continue
			}
			if child.IsCollection {
				parentsOf[r.tgt] = appendUnique(parentsOf[r.tgt], src)
			} else {
				collsOf[r.tgt] = appendUnique(collsOf[r.tgt], src)
				if relStatuses[r.tgt] == nil {
					relStatuses[r.tgt] = map[string]bool{}
				}
				relStatuses[r.tgt][r.status] = true
			}
		case "references":
			if items[r.src] != nil && items[r.tgt] != nil {
				relatedOf[r.src] = appendUnique(relatedOf[r.src], r.tgt)
			}
		}
	}

	// tags (merged by lower-case name)
	tagName := map[string]string{} // tag id -> chosen name
	canon := map[string]string{}   // lower name -> chosen name
	rows, err = db.Query(`SELECT id, name FROM tags ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			rows.Close()
			return nil, err
		}
		key := strings.ToLower(strings.TrimSpace(name))
		if c, ok := canon[key]; ok {
			rep.MergedTags = append(rep.MergedTags, fmt.Sprintf("%s → %s", name, c))
			tagName[id] = c
			continue
		}
		name = strings.TrimSpace(name)
		canon[key] = name
		tagName[id] = name
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	tagsOf := map[string][]string{}
	rows, err = db.Query(`SELECT item_id, tag_id FROM item_tags ORDER BY item_id, created_at, tag_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var item, tag string
		if err := rows.Scan(&item, &tag); err != nil {
			rows.Close()
			return nil, err
		}
		if n, ok := tagName[tag]; ok {
			tagsOf[item] = appendUnique(tagsOf[item], n)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	// playback progress
	type prog struct {
		completed bool
		duration  float64
		updated   string
	}
	progress := map[string]prog{}
	if tableExists(db, "item_playback_progress") {
		rows, err = db.Query(`SELECT item_id, completed, duration_seconds, updated_at FROM item_playback_progress`)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			var c int
			var p prog
			if err := rows.Scan(&id, &c, &p.duration, &p.updated); err != nil {
				rows.Close()
				return nil, err
			}
			p.completed = c == 1
			progress[id] = p
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}

	// attachments
	attsOf := map[string][]att{}
	if tableExists(db, "item_attachments") {
		rows, err = db.Query(`SELECT item_id, object_key, filename, position FROM item_attachments ORDER BY item_id, position`)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			var a att
			if err := rows.Scan(&id, &a.Key, &a.Filename, &a.Position); err != nil {
				rows.Close()
				return nil, err
			}
			attsOf[id] = append(attsOf[id], a)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}

	exist, err := scanExisting(o.Root)
	if err != nil {
		return nil, err
	}

	mdStmt, err := db.Prepare(`SELECT COALESCE(markdown,'') FROM items WHERE id=?`)
	if err != nil {
		return nil, err
	}
	defer mdStmt.Close()

	// IDs: reuse the ID of a file already imported, else derive one.
	idOf := map[string]string{}
	for _, nid := range order {
		it := items[nid]
		if _, skip := absorbed[nid]; skip {
			continue
		}
		if e, ok := exist[nid]; ok && e.ID != "" {
			idOf[nid] = e.ID
		} else {
			idOf[nid] = ulid.Deterministic(parseTime(it.Created), nid)
		}
	}
	mapIDs := func(in []string) []string {
		var out []string
		for _, n := range in {
			if id, ok := idOf[n]; ok {
				out = appendUnique(out, id)
			}
		}
		return out
	}

	for _, nid := range order {
		it := items[nid]
		if _, skip := absorbed[nid]; skip {
			continue
		}
		if parseTime(it.Created).IsZero() || parseTime(it.Updated).IsZero() {
			return nil, fmt.Errorf("item %s の日時が読めない(created_at=%q updated_at=%q)", nid, it.Created, it.Updated)
		}
		var md string
		if err := mdStmt.QueryRow(nid).Scan(&md); err != nil {
			return nil, err
		}
		id := idOf[nid]
		typ := itemType(it)
		d := doc.New()
		var relPath string
		e, have := exist[nid]
		if have {
			relPath = e.Path
		}
		if it.IsCollection {
			buildCollection(d, it, id, mapIDs(parentsOf[nid]), channelOf[nid], md)
			if len(parentsOf[nid]) == 0 {
				rep.NoParent = append(rep.NoParent, fmt.Sprintf("%s(%s)", it.Title, id))
			}
			if !have {
				relPath = filepath.Join("collections", slug.FileName(id, it.Title))
			}
			typ = "collection"
		} else {
			chName := ""
			for _, c := range collsOf[nid] {
				if s := channelOf[c]; s != nil {
					chName = s.Name
					break
				}
			}
			buildItem(d, it, id, typ, md, mapIDs(collsOf[nid]), tagsOf[nid], mapIDs(relatedOf[nid]),
				progress[nid].completed, progress[nid].duration, progress[nid].updated, hasKey(progress, nid),
				chName, isShorts[nid])
			if len(relStatuses[nid]) > 1 || (len(relStatuses[nid]) == 1 && !relStatuses[nid][it.Status]) {
				rep.MixedStatus = append(rep.MixedStatus, fmt.Sprintf("%s(%s)", it.Title, id))
			}
			if !have {
				relPath = itemPath(it, typ, id, chName)
			}
		}

		// decide
		abs := filepath.Join(o.Root, relPath)
		var data []byte
		if have && e.Unreadable {
			rep.EditedLocal = append(rep.EditedLocal, fmt.Sprintf("%s(%s)(frontmatter が読めない)", it.Title, id))
			continue
		}
		if !have {
			if _, err := os.Stat(abs); err == nil {
				rep.EditedLocal = append(rep.EditedLocal, fmt.Sprintf("%s(%s)(同じ名前のファイルが既にあるので作らなかった)", it.Title, id))
				continue
			}
		}
		if have {
			newer := parseTime(it.Updated).Truncate(time.Second).After(parseTime(e.NouUpdated))
			if e.Updated != e.NouUpdated { // edited here: never overwrite
				if newer {
					rep.EditedLocal = append(rep.EditedLocal, fmt.Sprintf("%s(%s)", it.Title, id))
				} else {
					rep.Unchanged++
				}
				copyAttachments(o, rep, abs, attsOf[nid])
				continue
			}
			cur, err := os.ReadFile(abs)
			if err != nil {
				rep.EditedLocal = append(rep.EditedLocal, fmt.Sprintf("%s(%s)(既存のファイルが読めない: %v)", it.Title, id, err))
				continue
			}
			// what the file would be if nou's side were written onto it now
			merged, err := mergeExisting(abs, d)
			if err != nil {
				rep.EditedLocal = append(rep.EditedLocal, fmt.Sprintf("%s(%s)(既存のファイルが読めない: %v)", it.Title, id, err))
				continue
			}
			want, plain, err := stampHash(merged)
			if err != nil {
				return nil, err
			}
			recorded, hasHash := recordedHash(cur)
			if hasHash && recorded != contentHash(cur) {
				// body or frontmatter was written here without moving updated
				if newer {
					rep.EditedLocal = append(rep.EditedLocal, fmt.Sprintf("%s(%s)(nou_hash と内容が合わない=手元で書き換えられた)", it.Title, id))
				} else {
					rep.Unchanged++
				}
				copyAttachments(o, rep, abs, attsOf[nid])
				continue
			}
			if !hasHash && !bytes.Equal(cur, plain) {
				// written by stage 1 (no nou_hash): only a file identical to nou's version counts as untouched
				rep.EditedLocal = append(rep.EditedLocal, fmt.Sprintf("%s(%s)(nou_hash が無く、内容が nou の版と違う)", it.Title, id))
				copyAttachments(o, rep, abs, attsOf[nid])
				continue
			}
			data = want
			if bytes.Equal(cur, data) {
				rep.Unchanged++
				copyAttachments(o, rep, abs, attsOf[nid])
				continue
			}
			if !hasHash {
				rep.Unchanged++ // only the hash is new
			} else {
				rep.Updated++
			}
		} else {
			rep.Created[typ]++
			var err error
			if data, _, err = stampHash(d); err != nil {
				return nil, err
			}
		}
		if o.DryRun {
			continue
		}
		if err := doc.WriteFileAtomic(abs, data); err != nil {
			return nil, err
		}
		copyAttachments(o, rep, abs, attsOf[nid])
	}

	// dropped tables
	for _, t := range []string{
		"classification_rules", "classification_rule_requirements", "classification_rule_assignments",
		"classification_rule_requirement_exceptions", "item_tag_suggestions", "youtube_feed_activation_jobs",
		"x_connections", "x_bookmark_entries", "vaults", "vault_records", "ordinary_mcp_grants",
	} {
		if tableExists(db, t) {
			rep.Dropped[t] = countRows(db, t)
		}
	}
	if !o.DryRun {
		if err := writeExports(o, db); err != nil {
			return nil, err
		}
		if err := writeConfigs(o, db, subs, idOf); err != nil {
			return nil, err
		}
		if err := writeReport(o, rep); err != nil {
			return nil, err
		}
	}
	return rep, nil
}

// mergeExisting puts nou's keys onto the file already there, keeping keys nou
// does not know about, and a watch state that is no longer owned by nou.
func mergeExisting(path string, d *doc.Doc) (*doc.Doc, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	old, err := doc.Parse(b)
	if err != nil {
		return nil, err
	}
	for i := 0; i+1 < len(d.Meta.Content); i += 2 {
		k := d.Meta.Content[i].Value
		if k == "watch" && old.Get("watch") != nil {
			by := ""
			if w := old.Get("watch"); w.Kind == yaml.MappingNode {
				for j := 0; j+1 < len(w.Content); j += 2 {
					if w.Content[j].Value == "by" {
						by = w.Content[j+1].Value
					}
				}
			}
			if by == "app" { // changed here, no longer nou's
				continue
			}
		}
		old.Set(k, d.Meta.Content[i+1])
	}
	old.Body = d.Body
	return old, nil
}

// nou_hash records what import wrote: sha256 of the file rendered without the
// nou_hash key itself and without watch (the app writes watch without moving
// updated; mergeExisting looks after it). A different hash later means somebody
// wrote to the file here.
func hashInput(d *doc.Doc) ([]byte, error) {
	cp := *d
	m := *d.Meta
	m.Content = nil
	for i := 0; i+1 < len(d.Meta.Content); i += 2 {
		if k := d.Meta.Content[i].Value; k != "nou_hash" && k != "watch" {
			m.Content = append(m.Content, d.Meta.Content[i], d.Meta.Content[i+1])
		}
	}
	cp.Meta = &m
	return cp.Render()
}

func sumOf(b []byte) string {
	h := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(h[:])
}

// contentHash is the hash of a file as it is now ("" when it can not be read).
func contentHash(b []byte) string {
	d, err := doc.Parse(b)
	if err != nil {
		return ""
	}
	in, err := hashInput(d)
	if err != nil {
		return ""
	}
	return sumOf(in)
}

func recordedHash(b []byte) (string, bool) {
	d, err := doc.Parse(b)
	if err != nil || d.String("nou_hash") == "" {
		return "", false
	}
	return d.String("nou_hash"), true
}

// stampHash renders d with its nou_hash. plain is the rendering without the
// nou_hash key (what a stage 1 file looks like).
func stampHash(d *doc.Doc) (data, plain []byte, err error) {
	for i := 0; i+1 < len(d.Meta.Content); i += 2 {
		if d.Meta.Content[i].Value == "nou_hash" {
			d.Meta.Content = append(d.Meta.Content[:i], d.Meta.Content[i+2:]...)
			break
		}
	}
	if plain, err = d.Render(); err != nil {
		return nil, nil, err
	}
	in, err := hashInput(d)
	if err != nil {
		return nil, nil, err
	}
	d.Set("nou_hash", doc.Str(sumOf(in)))
	data, err = d.Render()
	return data, plain, err
}

func hasKey[V any](m map[string]V, k string) bool { _, ok := m[k]; return ok }

func appendUnique(s []string, v string) []string {
	for _, x := range s {
		if x == v {
			return s
		}
	}
	return append(s, v)
}

func tableExists(db *sql.DB, name string) bool {
	var n int
	_ = db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&n)
	return n > 0
}

func countRows(db *sql.DB, table string) int {
	var n int
	_ = db.QueryRow(`SELECT count(*) FROM "` + strings.ReplaceAll(table, `"`, `""`) + `"`).Scan(&n)
	return n
}

func loadItems(db *sql.DB) (map[string]*nouItem, []string, error) {
	rows, err := db.Query(`SELECT id, COALESCE(title,''), COALESCE(url,''), COALESCE(thumbnail_url,''),
		COALESCE(youtube_video_id,''), COALESCE(status,'inbox'), created_at, updated_at,
		COALESCE(archived_at,''), COALESCE(published_at,''), is_collection,
		COALESCE(collection_kind,''), collection_order FROM items ORDER BY created_at, id`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	items := map[string]*nouItem{}
	var order []string
	for rows.Next() {
		var it nouItem
		var isc int
		if err := rows.Scan(&it.ID, &it.Title, &it.URL, &it.Thumb, &it.VideoID, &it.Status, &it.Created,
			&it.Updated, &it.Archived, &it.Published, &isc, &it.Kind, &it.Order); err != nil {
			return nil, nil, err
		}
		it.IsCollection = isc == 1
		items[it.ID] = &it
		order = append(order, it.ID)
	}
	return items, order, rows.Err()
}

func loadSubs(db *sql.DB) ([]sub, error) {
	if !tableExists(db, "feed_subscriptions") {
		return nil, nil
	}
	rows, err := db.Query(`SELECT id, source_url, source_kind, name, folder_id,
		COALESCE(videos_folder_id,''), COALESCE(shorts_folder_id,'') FROM feed_subscriptions ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []sub
	for rows.Next() {
		var s sub
		if err := rows.Scan(&s.ID, &s.SourceURL, &s.Kind, &s.Name, &s.Folder, &s.Videos, &s.Shorts); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func itemType(it *nouItem) string {
	switch {
	case it.IsCollection:
		return "collection"
	case it.VideoID != "":
		return "video"
	case it.URL != "":
		return "clip"
	}
	return "note"
}

func parseTime(s string) time.Time {
	for _, l := range []string{time.RFC3339Nano, "2006-01-02 15:04:05", "2006-01-02T15:04:05"} {
		if t, err := time.Parse(l, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

// ts converts a nou timestamp to ISO 8601 in +09:00; "" stays "".
func ts(s string) string {
	if s == "" {
		return ""
	}
	t := parseTime(s)
	if t.IsZero() {
		return "" // unreadable time: leave it out rather than write garbage
	}
	return t.In(jst).Format("2006-01-02T15:04:05-07:00")
}

func itemPath(it *nouItem, typ, id, channelName string) string {
	t := parseTime(it.Created).In(jst)
	name := slug.FileName(id, it.Title)
	switch typ {
	case "video":
		if s := slug.Make(channelName); s != "" {
			return filepath.Join("items", "video", s, name)
		}
		return filepath.Join("items", "video", "_", t.Format("2006"), t.Format("01"), name)
	default:
		return filepath.Join("items", typ, t.Format("2006"), t.Format("01"), name)
	}
}

func siteOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

func buildCollection(d *doc.Doc, it *nouItem, id string, parents []string, ch *sub, md string) {
	kind := "normal"
	link := it.URL
	switch {
	case ch != nil:
		kind = "youtube_channel"
		link = ch.SourceURL
	case it.Kind == "youtube_playlist":
		kind = "youtube_playlist"
	}
	order := 0
	if it.Order.Valid {
		order = int(it.Order.Int64)
	}
	d.Set("id", doc.Str(id))
	d.Set("type", doc.Str("collection"))
	d.Set("title", doc.Str(it.Title))
	d.Set("kind", doc.Str(kind))
	d.Set("parents", doc.List(parents))
	d.Set("order", doc.Int(order))
	d.Set("sort", doc.Str("added_desc"))
	d.Set("url", doc.OptStr(link))
	d.Set("created", doc.TS(ts(it.Created)))
	d.Set("updated", doc.TS(ts(it.Updated)))
	d.Set("nou_id", doc.Str(it.ID))
	d.Set("nou_updated", doc.TS(ts(it.Updated)))
	if strings.TrimSpace(md) != "" {
		d.Body = strings.TrimRight(md, "\n") + "\n"
	}
}

func buildItem(d *doc.Doc, it *nouItem, id, typ, md string, colls, tags, related []string,
	completed bool, duration float64, progressUpdated string, hasProgress bool, channelName string, shorts bool) {
	d.Set("id", doc.Str(id))
	d.Set("type", doc.Str(typ))
	d.Set("title", doc.OptStr(it.Title))
	d.Set("url", doc.OptStr(it.URL))
	d.Set("site", doc.OptStr(siteOf(it.URL)))
	d.Set("collections", doc.List(colls))
	sort.Strings(tags)
	d.Set("tags", doc.List(tags))
	d.Set("status", doc.Str(it.Status))
	d.Set("archived", doc.TS(ts(it.Archived)))
	d.Set("created", doc.TS(ts(it.Created)))
	d.Set("updated", doc.TS(ts(it.Updated)))
	d.Set("published", doc.TS(ts(it.Published)))
	d.Set("thumbnail", doc.OptStr(it.Thumb))
	hasBody := strings.TrimSpace(md) != ""
	if typ != "note" {
		state := "skipped"
		if hasBody {
			state = "done"
		}
		d.Set("capture", doc.Map("state", doc.Str(state), "at", doc.Null(), "error", doc.Null()))
	}
	d.Set("related", doc.List(related))
	if typ == "video" {
		dur := 0
		if hasProgress {
			dur = int(duration + 0.5)
		}
		d.Set("video", doc.Map("id", doc.Str(it.VideoID), "channel", doc.Null(),
			"channel_name", doc.OptStr(channelName), "duration", doc.Int(dur), "shorts", doc.Bool(shorts)))
		if hasProgress && completed {
			d.Set("watch", doc.Map("state", doc.Str("watched"), "at", doc.TS(ts(progressUpdated)), "by", doc.Str("nou")))
		} else {
			d.Set("watch", doc.Map("state", doc.Str("unwatched"), "at", doc.Null(), "by", doc.Null()))
		}
	}
	d.Set("nou_id", doc.Str(it.ID))
	d.Set("nou_updated", doc.TS(ts(it.Updated)))
	if hasBody {
		body := strings.TrimRight(md, "\n") + "\n"
		if typ != "note" {
			body = "## メモ\n\n" + body
		}
		d.Body = body
	}
}

// scanExisting maps nou_id to the files already written.
func scanExisting(root string) (map[string]existing, error) {
	out := map[string]existing{}
	for _, sub := range []string{"items", "collections"} {
		base := filepath.Join(root, sub)
		if _, err := os.Stat(base); err != nil {
			continue
		}
		err := filepath.WalkDir(base, func(p string, de os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !de.IsDir() && strings.HasPrefix(de.Name(), ".") && strings.HasSuffix(de.Name(), ".md.icloud") {
				return fmt.Errorf("iCloud から落ちていないファイルがある(%s)。Finder でダウンロードしてから流し直す", p)
			}
			if de.IsDir() || !strings.HasSuffix(p, ".md") {
				return nil
			}
			d, err := doc.ReadHead(p)
			if err != nil {
				nid, gerr := grepNouID(p)
				if gerr != nil {
					return fmt.Errorf("既存のファイルが読めない(%s): %w", p, gerr)
				}
				if nid != "" {
					rel, _ := filepath.Rel(root, p)
					out[nid] = existing{Path: rel, Unreadable: true}
				}
				return nil
			}
			nid := d.String("nou_id")
			if nid == "" {
				return nil
			}
			rel, _ := filepath.Rel(root, p)
			out[nid] = existing{Path: rel, ID: d.String("id"), Updated: d.String("updated"), NouUpdated: d.String("nou_updated")}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// attName keeps an attachment from being read as a document by index build.
func attName(n string) string {
	if strings.HasSuffix(strings.ToLower(n), ".md") {
		return n + ".attachment"
	}
	return n
}

// grepNouID finds "nou_id: X" in the head of a file whose frontmatter is broken.
func grepNouID(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	for i, l := range strings.Split(string(b), "\n") {
		if i > 200 {
			break
		}
		if v, ok := strings.CutPrefix(l, "nou_id:"); ok {
			return strings.Trim(strings.TrimSpace(v), `"'`), nil
		}
	}
	return "", nil
}

func copyAttachments(o Options, rep *Report, itemFile string, atts []att) {
	if o.Attachments == "" || len(atts) == 0 || o.DryRun {
		return
	}
	dir := strings.TrimSuffix(itemFile, ".md")
	used := map[string]bool{}
	for _, a := range atts {
		base := safeName(a.Filename)
		name := attName(base)
		for n := 0; used[name]; n++ {
			name = attName(fmt.Sprintf("%d-%s", a.Position+n, base))
		}
		used[name] = true
		dst := filepath.Join(dir, name)
		if _, err := os.Stat(dst); err == nil {
			continue
		}
		src := filepath.Join(o.Attachments, filepath.FromSlash(a.Key))
		if !within(o.Attachments, src) {
			rep.Attachments.Missing++
			rep.MissingAtt = append(rep.MissingAtt, a.Key)
			continue
		}
		if err := copyFile(src, dst); err != nil {
			rep.Attachments.Missing++
			rep.MissingAtt = append(rep.MissingAtt, a.Key)
			continue
		}
		rep.Attachments.Copied++
	}
}

func within(base, p string) bool {
	rel, err := filepath.Rel(base, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func safeName(s string) string {
	ext := slug.Make(filepath.Ext(s)) // no control characters or separators
	if ext != "" && !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}
	s = slug.Make(strings.TrimSuffix(s, filepath.Ext(s))) + ext
	if strings.TrimSpace(s) == "" || s == ext {
		return "file"
	}
	return s
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			os.Remove(tmp)
		}
	}()
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return err
	}
	ok = true
	return nil
}

package nou

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/shiroinock/terrier/cli/internal/doc"
	"gopkg.in/yaml.v3"
)

func dumpTable(db *sql.DB, query string) ([]map[string]any, error) {
	rows, err := db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		m := map[string]any{}
		for i, c := range cols {
			if b, ok := vals[i].([]byte); ok {
				m[c] = string(b)
			} else {
				m[c] = vals[i]
			}
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return doc.WriteFileAtomic(path, append(data, '\n'))
}

// writeOnce writes a config file only when it does not exist yet, so edits
// made here (enabled: false, …) survive a re-import.
func writeOnce(path string, data []byte) error {
	if _, err := os.Stat(path); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	return doc.WriteFileAtomic(path, data)
}

// writeExports keeps what is not carried over, as JSON, under nou-export/.
func writeExports(o Options, db *sql.DB) error {
	dir := filepath.Join(o.Root, "nou-export")
	rules := map[string]any{}
	for _, t := range []string{"classification_rules", "classification_rule_requirements",
		"classification_rule_assignments", "classification_rule_requirement_exceptions"} {
		if !tableExists(db, t) {
			continue
		}
		rs, err := dumpTable(db, `SELECT * FROM `+t)
		if err != nil {
			return err
		}
		rules[t] = rs
	}
	if len(rules) > 0 {
		if err := writeJSON(filepath.Join(dir, "classification-rules.json"), rules); err != nil {
			return err
		}
	}
	if tableExists(db, "item_tag_suggestions") {
		rs, err := dumpTable(db, `SELECT * FROM item_tag_suggestions WHERE status='pending'`)
		if err != nil {
			return err
		}
		if err := writeJSON(filepath.Join(dir, "tag-suggestions.json"), rs); err != nil {
			return err
		}
	}
	return nil
}

// writeConfigs writes config/feeds.yaml (+ seen URLs) and config/views.yaml.
func writeConfigs(o Options, db *sql.DB, subs []sub, idOf map[string]string) error {
	dir := filepath.Join(o.Root, "config")
	if len(subs) > 0 {
		type feed struct {
			ID         string `yaml:"id"`
			Name       string `yaml:"name"`
			Kind       string `yaml:"kind"`
			SourceURL  string `yaml:"source_url"`
			FeedURL    string `yaml:"feed_url"`
			Collection string `yaml:"collection"`
			Enabled    bool   `yaml:"enabled"`
			LastSeen   string `yaml:"last_success,omitempty"`
		}
		var feeds []feed
		extra := map[string]struct {
			FeedURL string
			Enabled bool
			Last    string
		}{}
		rows, err := db.Query(`SELECT id, feed_url, enabled, COALESCE(last_success_at,'') FROM feed_subscriptions`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id, fu, last string
			var en int
			if err := rows.Scan(&id, &fu, &en, &last); err != nil {
				rows.Close()
				return err
			}
			extra[id] = struct {
				FeedURL string
				Enabled bool
				Last    string
			}{fu, en == 1, last}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		for _, s := range subs {
			x := extra[s.ID]
			kind := "note"
			if s.Kind == "youtube_channel" {
				kind = "youtube_channel"
			}
			feeds = append(feeds, feed{ID: s.ID, Name: s.Name, Kind: kind, SourceURL: s.SourceURL, FeedURL: x.FeedURL,
				Collection: idOf[s.Folder], Enabled: x.Enabled, LastSeen: ts(x.Last)})
		}
		// feeds.yaml may have been edited here: keep the file as it is and only
		// append subscriptions it does not know yet.
		if err := mergeFeeds(filepath.Join(dir, "feeds.yaml"), feeds); err != nil {
			return err
		}
		if tableExists(db, "feed_entries") {
			rows, err := db.Query(`SELECT subscription_id, article_url FROM feed_entries ORDER BY subscription_id, article_url`)
			if err != nil {
				return err
			}
			seenPath := filepath.Join(dir, "feeds-seen.tsv")
			lines := map[string]bool{}
			var order []string
			if old, err := os.ReadFile(seenPath); err == nil {
				for _, l := range strings.Split(string(old), "\n") {
					if l != "" && !lines[l] {
						lines[l] = true
						order = append(order, l)
					}
				}
			}
			for rows.Next() {
				var a, u string
				if err := rows.Scan(&a, &u); err != nil {
					rows.Close()
					return err
				}
				if l := a + "\t" + u; !lines[l] {
					lines[l] = true
					order = append(order, l)
				}
			}
			var b strings.Builder
			sort.Strings(order)
			for _, l := range order {
				b.WriteString(l + "\n")
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				return err
			}
			rows.Close()
			if err := doc.WriteFileAtomic(filepath.Join(dir, "feeds-seen.tsv"), []byte(b.String())); err != nil {
				return err
			}
		}
	}
	if tableExists(db, "youtube_feed_preferences") {
		rs, err := dumpTable(db, `SELECT root_item_id, channel_ids_json, include_shorts FROM youtube_feed_preferences ORDER BY root_item_id`)
		if err != nil {
			return err
		}
		type view struct {
			Collection    string   `yaml:"collection"`
			Channels      []string `yaml:"channels"`
			IncludeShorts bool     `yaml:"include_shorts"`
		}
		var views []view
		for _, r := range rs {
			var ch []string
			_ = json.Unmarshal([]byte(fmt.Sprint(r["channel_ids_json"])), &ch)
			views = append(views, view{Collection: idOf[fmt.Sprint(r["root_item_id"])], Channels: ch,
				IncludeShorts: fmt.Sprint(r["include_shorts"]) == "1"})
		}
		if len(views) > 0 {
			data, err := yaml.Marshal(map[string]any{"views": views})
			if err != nil {
				return err
			}
			return writeOnce(filepath.Join(dir, "views.yaml"), data)
		}
	}
	return nil
}

func writeReport(o Options, r *Report) error {
	var b strings.Builder
	b.WriteString("# nou の移し替えの報告\n\n")
	b.WriteString("## 件数\n\n")
	types := []string{"clip", "note", "video", "collection"}
	for _, t := range types {
		fmt.Fprintf(&b, "- 新しく作った %s: %d\n", t, r.Created[t])
	}
	fmt.Fprintf(&b, "- 書き直した: %d\n- 変わりなし: %d\n", r.Updated, r.Unchanged)
	list := func(title string, items []string) {
		fmt.Fprintf(&b, "\n## %s(%d)\n\n", title, len(items))
		for _, s := range items {
			fmt.Fprintf(&b, "- %s\n", s)
		}
	}
	list("手元で編集済みのため書き直さなかった資料", r.EditedLocal)
	list("まとめた同名のタグ", r.MergedTags)
	list("置き場所ごとの状態が混ざっていた資料", r.MixedStatus)
	list("親の無いコレクション", r.NoParent)
	fmt.Fprintf(&b, "\n## 添付\n\n- 写した: %d\n- 取り損ね: %d\n", r.Attachments.Copied, r.Attachments.Missing)
	for _, k := range r.MissingAtt {
		fmt.Fprintf(&b, "  - %s\n", k)
	}
	b.WriteString("\n## 落とした表の件数\n\n")
	names := make([]string, 0, len(r.Dropped))
	for k := range r.Dropped {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		fmt.Fprintf(&b, "- %s: %d\n", k, r.Dropped[k])
	}
	return doc.WriteFileAtomic(filepath.Join(o.Root, "nou-export", "import-report.md"), []byte(b.String()))
}

// AttachmentsScript writes the shell script that downloads attachments from the R2 bucket.
func AttachmentsScript(dbPath, outDir, bucket string, w *os.File) error {
	if bucket == "" {
		return fmt.Errorf("バケット名が要る")
	}
	db, err := openRO(dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	if !tableExists(db, "item_attachments") {
		return fmt.Errorf("%s に item_attachments 表が無い", dbPath)
	}
	rows, err := db.Query(`SELECT object_key FROM item_attachments ORDER BY object_key`)
	if err != nil {
		return err
	}
	defer rows.Close()
	outDir, err = filepath.Abs(outDir)
	if err != nil {
		return err
	}
	fmt.Fprintln(w, "#!/bin/sh")
	fmt.Fprintln(w, "# nou のチェックアウトで流す(wrangler にログイン済みであること)")
	fmt.Fprintln(w, "set -u")
	fmt.Fprintln(w, "failed=0")
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return err
		}
		dst := filepath.Join(outDir, filepath.FromSlash(key))
		if !within(outDir, dst) {
			fmt.Fprintf(w, "# 行き先が out の外になるので飛ばした: %s\n", strings.ReplaceAll(key, "\n", " "))
			continue
		}
		fmt.Fprintf(w, "mkdir -p %s\n", shq(filepath.Dir(dst)))
		fmt.Fprintf(w, "pnpm exec wrangler r2 object get %s --remote --file %s || { echo \"取れなかった: \"%s >&2; failed=1; }\n", shq(bucket+"/"+key), shq(dst), shq(key))
	}
	if err := rows.Err(); err != nil {
		return err
	}
	fmt.Fprintln(w, "exit $failed")
	return nil
}

func mergeFeeds(path string, feeds any) error {
	// feeds is []feed (declared inside writeConfigs); go through YAML to a node list
	var add yaml.Node
	if err := add.Encode(feeds); err != nil {
		return err
	}
	var root yaml.Node
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err == nil {
		if err := yaml.Unmarshal(b, &root); err != nil {
			return fmt.Errorf("config/feeds.yaml が読めない: %w", err)
		}
	}
	var seq *yaml.Node
	if len(root.Content) == 1 && root.Content[0].Kind == yaml.MappingNode {
		m := root.Content[0]
		for i := 0; i+1 < len(m.Content); i += 2 {
			if m.Content[i].Value == "subscriptions" {
				seq = m.Content[i+1]
				if seq.Kind == yaml.ScalarNode && seq.Tag == "!!null" { // "subscriptions:" with no value
					seq = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
					m.Content[i+1] = seq
				} else if seq.Kind != yaml.SequenceNode {
					return fmt.Errorf("config/feeds.yaml の subscriptions が配列でない")
				}
			}
		}
		if seq == nil {
			seq = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
			m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "subscriptions"}, seq)
		}
	} else if len(root.Content) == 0 {
		seq = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		m := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
			{Kind: yaml.ScalarNode, Tag: "!!str", Value: "subscriptions"}, seq}}
		root = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{m}}
	} else {
		return fmt.Errorf("config/feeds.yaml の形が想定と違う")
	}
	have := map[string]bool{}
	for _, e := range seq.Content {
		for i := 0; i+1 < len(e.Content); i += 2 {
			if e.Content[i].Value == "id" {
				have[e.Content[i+1].Value] = true
			}
		}
	}
	added := 0
	for _, e := range add.Content {
		id := ""
		for i := 0; i+1 < len(e.Content); i += 2 {
			if e.Content[i].Value == "id" {
				id = e.Content[i+1].Value
			}
		}
		if !have[id] {
			seq.Content = append(seq.Content, e)
			added++
		}
	}
	if added == 0 && err == nil {
		return nil
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&root); err != nil {
		return err
	}
	if err := enc.Close(); err != nil {
		return err
	}
	return doc.WriteFileAtomic(path, buf.Bytes())
}

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// openRO opens a sqlite file read-only; the path is escaped for the file: URI.
func openRO(path string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: abs, RawQuery: "mode=ro"}
	return sql.Open("sqlite", u.String())
}

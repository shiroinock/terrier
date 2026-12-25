// Package doc reads and writes Markdown files with YAML frontmatter.
//
// Unknown frontmatter keys are kept as they are: a Doc keeps the
// raw yaml.Node mapping and only touches the keys a caller sets.
package doc

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// Doc is one Markdown file.
type Doc struct {
	Meta *yaml.Node // mapping node
	Body string     // everything after the closing "---" line, verbatim
}

// New returns an empty Doc.
func New() *Doc {
	return &Doc{Meta: &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}}
}

// ErrNoFrontmatter: the file does not begin with a frontmatter (it is not an item).
var ErrNoFrontmatter = errors.New("frontmatter が無い")

// Parse splits data into frontmatter and body.
func Parse(data []byte) (*Doc, error) {
	if bytes.HasPrefix(data, []byte("---")) && bytes.Contains(data[:min(len(data), 64*1024)], []byte("\r\n")) {
		data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	}
	rest, ok := bytes.CutPrefix(data, []byte("---\n"))
	if !ok {
		rest, ok = bytes.CutPrefix(data, []byte("---\r\n"))
		if !ok {
			return nil, ErrNoFrontmatter
		}
	}
	var front, body []byte
	if bytes.HasPrefix(rest, []byte("---\n")) {
		front, body = nil, rest[4:]
	} else if i := bytes.Index(rest, []byte("\n---\n")); i >= 0 {
		front, body = rest[:i+1], rest[i+5:]
	} else if bytes.HasSuffix(rest, []byte("\n---")) {
		front, body = rest[:len(rest)-3], nil
	} else {
		return nil, errors.New("frontmatter が閉じていない")
	}
	return parseFront(front, string(body))
}

func parseFront(front []byte, body string) (*Doc, error) {
	d := New()
	d.Body = body
	if len(bytes.TrimSpace(front)) == 0 {
		return d, nil
	}
	var root yaml.Node
	if err := yaml.Unmarshal(front, &root); err != nil {
		return nil, fmt.Errorf("frontmatter の YAML が読めない: %w", err)
	}
	if len(root.Content) == 0 || root.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("frontmatter が mapping でない")
	}
	d.Meta = root.Content[0]
	return d, nil
}

// ReadHead parses only the frontmatter of a file (the body is not kept).
func ReadHead(path string) (*Doc, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 64*1024)
	first, err := r.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err // it could not be read: that is not "it is not an item"
	}
	if first == "" {
		return nil, errors.New("空のファイル(まだ iCloud から落ちていないかもしれない)")
	}
	if strings.TrimRight(first, "\r\n") != "---" {
		return nil, ErrNoFrontmatter
	}
	if err != nil { // "---" and then the end: cut short
		return nil, errors.New("frontmatter が閉じていない")
	}
	var buf bytes.Buffer
	for {
		line, err := r.ReadString('\n')
		if strings.TrimRight(line, "\r\n") == "---" {
			return parseFront(buf.Bytes(), "")
		}
		buf.WriteString(line)
		if err != nil {
			return nil, errors.New("frontmatter が閉じていない")
		}
	}
}

// Get returns the value node of key, or nil.
func (d *Doc) Get(key string) *yaml.Node {
	for i := 0; i+1 < len(d.Meta.Content); i += 2 {
		if d.Meta.Content[i].Value == key {
			return d.Meta.Content[i+1]
		}
	}
	return nil
}

// String returns the scalar text of key ("" when missing or null).
func (d *Doc) String(key string) string {
	n := d.Get(key)
	if n == nil || n.Kind != yaml.ScalarNode || n.Tag == "!!null" {
		return ""
	}
	return n.Value
}

// Set replaces the value of key or appends the key at the end.
func (d *Doc) Set(key string, v *yaml.Node) {
	for i := 0; i+1 < len(d.Meta.Content); i += 2 {
		if d.Meta.Content[i].Value == key {
			d.Meta.Content[i+1] = v
			return
		}
	}
	d.Meta.Content = append(d.Meta.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, v)
}

// SetFields sets the given keys inside the mapping at key, leaving other keys of
// that mapping (written by other tools) alone. It creates the mapping if needed.
func (d *Doc) SetFields(key string, kv ...any) {
	m := d.Get(key)
	if m == nil || m.Kind != yaml.MappingNode {
		d.Set(key, Map(kv...))
		return
	}
	for i := 0; i+1 < len(kv); i += 2 {
		k, v := kv[i].(string), kv[i+1].(*yaml.Node)
		found := false
		for j := 0; j+1 < len(m.Content); j += 2 {
			if m.Content[j].Value == k {
				m.Content[j+1] = v
				found = true
				break
			}
		}
		if !found {
			m.Content = append(m.Content, Str(k), v)
		}
	}
}

// DeleteFields removes the given keys from the mapping at key (other keys stay).
func (d *Doc) DeleteFields(key string, subs ...string) {
	m := d.Get(key)
	if m == nil || m.Kind != yaml.MappingNode {
		return
	}
	var keep []*yaml.Node
	for j := 0; j+1 < len(m.Content); j += 2 {
		drop := false
		for _, s := range subs {
			if m.Content[j].Value == s {
				drop = true
			}
		}
		if !drop {
			keep = append(keep, m.Content[j], m.Content[j+1])
		}
	}
	m.Content = keep
}

// Nested returns the string value of key.sub ("" when absent or null).
func (d *Doc) Nested(key, sub string) string {
	m := d.Get(key)
	if m == nil || m.Kind != yaml.MappingNode {
		return ""
	}
	for j := 0; j+1 < len(m.Content); j += 2 {
		if m.Content[j].Value == sub {
			if v := m.Content[j+1]; v.Tag != "!!null" {
				return v.Value
			}
		}
	}
	return ""
}

// Decode decodes the frontmatter into out.
func (d *Doc) Decode(out any) error { return d.Meta.Decode(out) }

// Render returns the file bytes.
func (d *Doc) Render() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString("---\n")
	if len(d.Meta.Content) > 0 {
		enc := yaml.NewEncoder(&buf)
		enc.SetIndent(2)
		if err := enc.Encode(d.Meta); err != nil {
			return nil, err
		}
		if err := enc.Close(); err != nil {
			return nil, err
		}
	}
	buf.WriteString("---\n")
	buf.WriteString(d.Body)
	return buf.Bytes(), nil
}

// Node builders. Timestamps are written as plain scalars (no quotes).

// Str is a string node.
func Str(s string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s} }

// Null is a null node.
func Null() *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"} }

// TS is a plain timestamp node; "" gives null.
func TS(s string) *yaml.Node {
	if s == "" {
		return Null()
	}
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!timestamp", Value: s}
}

// OptStr is a string node, or null for "".
func OptStr(s string) *yaml.Node {
	if s == "" {
		return Null()
	}
	return Str(s)
}

// Int is an integer node.
func Int(n int) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: fmt.Sprint(n)}
}

// Bool is a boolean node.
func Bool(b bool) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: fmt.Sprint(b)}
}

// List is a block sequence of strings (flow style for tags is not used).
func List(items []string) *yaml.Node {
	n := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	if len(items) == 0 {
		n.Style = yaml.FlowStyle
	}
	for _, s := range items {
		n.Content = append(n.Content, Str(s))
	}
	return n
}

// Map builds a mapping from alternating key / node arguments.
func Map(kv ...any) *yaml.Node {
	n := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for i := 0; i+1 < len(kv); i += 2 {
		n.Content = append(n.Content, Str(kv[i].(string)), kv[i+1].(*yaml.Node))
	}
	return n
}

// WriteFileAtomic writes data to path through a temporary file and a rename,
// creating parent directories.
func WriteFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, werr := f.Write(data)
	cerr := f.Close()
	if werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(tmp, 0o644)
	}
	if werr != nil {
		os.Remove(tmp)
		return werr
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

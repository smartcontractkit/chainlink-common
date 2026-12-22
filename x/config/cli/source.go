package cli

import (
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/smartcontractkit/chainlink-common/x/config/commentparsing"
	"github.com/smartcontractkit/chainlink-common/x/config/internal/decode"
	"github.com/smartcontractkit/chainlink-common/x/config/markup"
)

// SourceKind is the kind of source a value came from.
type SourceKind int

// SourceKind values, prefixed so they sort together.
const (
	// SourceFlag is a command-line flag, such as --chain.id.
	SourceFlag SourceKind = iota
	// SourceEnv is an env var, such as APP_CHAIN_ID.
	SourceEnv
	// SourceFile is a --config file, named by its path.
	SourceFile
	// SourceBaseConfig is [Options].BaseConfig.
	SourceBaseConfig
	// SourceProfile is a profile, named by its key.
	SourceProfile
)

// Source names a source without its value, so it is safe to log.
type Source struct {
	Kind SourceKind
	// Name is the flag, the env var, the config file's path, or the profile's key.
	Name string
}

// Sources reports, after a command's decode, which source supplied each value its structs hold. Keys are config keys
// with map entries expanded, such as chains.mainnet.rpc. A key left at its struct's own value is absent, and only the
// source that won is reported. Values are never included, so the result is safe to log.
//
// Sources returns nil before the command's first decode.
func (b *Binder) Sources(cmd *cobra.Command) map[string]Source {
	return b.sources[cmd].flatten()
}

// sourceSet records each value's winning source by path segments, so a map key holding '.' stays one key. It also
// records the map entries a source replaced whole, since such a replacement drops every value inside the entry.
type sourceSet struct {
	values   map[string]sourceValue
	replaced map[string]struct{}
}

type sourceValue struct {
	path   []string
	source Source
}

func newSourceSet() *sourceSet {
	return &sourceSet{values: map[string]sourceValue{}, replaced: map[string]struct{}{}}
}

// pathKey encodes segments losslessly, so a prefix test finds only descendants.
func pathKey(path []string) string {
	var b strings.Builder
	for _, segment := range path {
		b.WriteString(strconv.Itoa(len(segment)))
		b.WriteByte(':')
		b.WriteString(segment)
	}

	return b.String()
}

func (s *sourceSet) record(path []string, source Source) {
	s.values[pathKey(path)] = sourceValue{path: path, source: source}
}

func (s *sourceSet) source(path []string) (Source, bool) {
	v, ok := s.values[pathKey(path)]
	return v.source, ok
}

func (s *sourceSet) replaceEntry(path []string) {
	prefix := pathKey(path)
	for key := range s.values {
		if strings.HasPrefix(key, prefix) {
			delete(s.values, key)
		}
	}

	s.replaced[prefix] = struct{}{}
}

// replacedWithin reports whether a source replaced an entry the path is inside.
func (s *sourceSet) replacedWithin(path []string) bool {
	for i := 1; i <= len(path); i++ {
		if _, ok := s.replaced[pathKey(path[:i])]; ok {
			return true
		}
	}

	return false
}

func (s *sourceSet) flatten() map[string]Source {
	if s == nil {
		return nil
	}

	out := make(map[string]Source, len(s.values))
	for _, key := range slices.Sorted(maps.Keys(s.values)) {
		v := s.values[key]
		out[strings.Join(v.path, ".")] = v.source
	}

	return out
}

// fieldPath splits a field's key, whose segments never hold a '.'.
func fieldPath(key string) []string { return strings.Split(key, ".") }

// documentSources records which config keys a document sets. It reads the document again as generic values, since a
// decoded struct no longer tells a key it left out from one set to the zero value.
type documentSources struct {
	lang   markup.Markup
	source Source
	out    *sourceSet
}

// addDocumentSources records the config keys doc sets in e's struct.
func (e *typedEntry[T]) addDocumentSources(s *documentSources, doc map[string]any) {
	t := commentparsing.DerefType(reflect.TypeFor[T]())
	path := []string(nil)
	if e.ns != "" {
		sub, ok := documentValue(doc, e.ns, s.lang)
		if !ok {
			return
		}

		if doc, ok = asDocument(sub); !ok {
			return
		}

		path = []string{decode.Kebab(e.ns)}
	}

	s.structValue(t, doc, path, []reflect.Type{t})
}

// Mirrors walkField's reading of a struct, so a source names the same keys the binder binds.
func (s *documentSources) structValue(t reflect.Type, doc map[string]any, path []string, ancestors []reflect.Type) {
	for f := range t.Fields() {
		key, read, err := s.lang.Key(f)
		// Register already rejected a language disagreement, so an error here can't happen.
		if err != nil {
			continue
		}

		// The markup's decoder never reads it, so the binder doesn't bind it either.
		if !read || (!f.IsExported() && key != "") {
			continue
		}

		elem := commentparsing.DerefType(f.Type)
		if key == "" {
			// A flattened field's keys sit in its parent's table.
			if elem.Kind() == reflect.Struct && !slices.Contains(ancestors, elem) {
				s.structValue(elem, doc, path, append(slices.Clone(ancestors), elem))
			}

			continue
		}

		raw, ok := documentValue(doc, key, s.lang)
		if !ok {
			continue
		}

		// A null leaves the field's presence pointer nil, so the document doesn't set it.
		if raw == nil {
			continue
		}

		childPath := append(slices.Clone(path), decode.Kebab(key))
		if decode.IsDiscard(f.Type) {
			continue
		}

		if s.isLeaf(f.Type, elem, ancestors) {
			if elem.Kind() == reflect.Map && s.expandsEntries(f.Type, ancestors) {
				s.mapEntries(f.Type, raw, childPath, ancestors)
			} else {
				s.record(childPath)
			}

			continue
		}

		sub, ok := asDocument(raw)
		if !ok {
			continue
		}

		s.structValue(elem, sub, childPath, append(slices.Clone(ancestors), elem))
	}
}

func (s *documentSources) isLeaf(t, elem reflect.Type, ancestors []reflect.Type) bool {
	return decode.IsDiscard(t) || elem.Kind() != reflect.Struct || s.lang.IsLeaf(t) || s.lang.IsLeaf(elem) ||
		slices.Contains(ancestors, elem)
}

// Mirrors bindEntries: a map expands into its entries only when the binder binds a flag for each entry.
func (s *documentSources) expandsEntries(t reflect.Type, ancestors []reflect.Type) bool {
	t = commentparsing.DerefType(t)
	return t.Kind() == reflect.Map && decode.MergesByKey(t, s.lang) && canText(t.Key()) &&
		!decode.HoldsIdentityKind(t.Key()) && !slices.Contains(ancestors, t)
}

// mapEntries mirrors the entry flags bindEntries adds, expanding each key as the entry's own key.
func (s *documentSources) mapEntries(t reflect.Type, raw any, path []string, ancestors []reflect.Type) {
	doc, ok := asDocument(raw)
	if !ok {
		return
	}

	t = commentparsing.DerefType(t)
	withMap := append(slices.Clone(ancestors), t)
	seen := map[any]string{}
	for _, rawKey := range slices.Sorted(maps.Keys(doc)) {
		key, err := decode.MapKey(t.Key(), rawKey, seen)
		if err != nil {
			continue
		}

		// A later document replaces the whole entry, not just the keys it holds.
		entryPath := append(slices.Clone(path), decode.KeyText(key))
		s.replaceEntry(entryPath)

		elem := commentparsing.DerefType(t.Elem())
		if elem.Kind() == reflect.Struct && !s.lang.IsLeaf(t.Elem()) && !s.lang.IsLeaf(elem) &&
			!slices.Contains(withMap, elem) {
			sub, ok := asDocument(doc[rawKey])
			if !ok {
				continue
			}

			s.structValue(elem, sub, entryPath, append(slices.Clone(withMap), elem))
			continue
		}

		if elem.Kind() == reflect.Map && s.expandsEntries(t.Elem(), withMap) {
			s.mapEntries(t.Elem(), doc[rawKey], entryPath, withMap)
			continue
		}

		s.record(entryPath)
	}
}

func (s *documentSources) record(path []string) {
	s.out.record(path, s.source)
}

// entryPath names a value set inside a map as segments, with each key kept whole so a key holding '.' can't read as
// nested keys.
func entryPath(leaf *entryLeaf, keys []reflect.Value) []string {
	parts := strings.Split(leaf.key, "."+cliKeyPlaceholder)
	path := strings.Split(parts[0], ".")
	for i, key := range keys {
		path = append(path, decode.KeyText(key))
		if rest := parts[i+1]; rest != "" {
			path = append(path, strings.Split(strings.TrimPrefix(rest, "."), ".")...)
		}
	}

	return path
}

// entrySourceName drops the entry key a whole-map source was split with, keeping the source itself.
func entrySourceName(source string) string {
	name, _, _ := strings.Cut(source, " (key ")
	return name
}

// recordMapSources names each entry a map value sets, as a flag for that entry would.
func recordMapSources(key string, m reflect.Value, src Source, out *sourceSet) {
	path := fieldPath(key)
	if !canText(m.Type().Key()) {
		out.record(path, src)
		return
	}

	for _, entry := range m.MapKeys() {
		out.record(append(slices.Clone(path), decode.KeyText(entry)), src)
	}
}

func (s *documentSources) replaceEntry(path []string) {
	s.out.replaceEntry(path)
}

// documentValue reads a document's key as the markup would, including its case rules.
func documentValue(doc map[string]any, key string, lang markup.Markup) (any, bool) {
	if v, ok := doc[key]; ok {
		return v, true
	}

	for _, name := range slices.Sorted(maps.Keys(doc)) {
		if lang.MatchesKey(name, key) {
			return doc[name], true
		}
	}

	return nil, false
}

// asDocument reads a table decoded as generic values, whatever map type the markup produced.
func asDocument(v any) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	return m, ok
}

package cli

import (
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/smartcontractkit/chainlink-common/x/config/commentparsing"
	"github.com/smartcontractkit/chainlink-common/x/config/internal/decode"
	"github.com/smartcontractkit/chainlink-common/x/config/markup"
)

// SourceKind is the kind of source a value came from.
type SourceKind int

// SourceKind values, suffixed because Profile is the profile option's function.
const (
	// FlagSource is a command-line flag, such as --chain.id.
	FlagSource SourceKind = iota
	// EnvSource is an env var, such as APP_CHAIN_ID.
	EnvSource
	// FileSource is a --config file, named by its path.
	FileSource
	// BaseConfigSource is [Options].BaseConfig.
	BaseConfigSource
	// ProfileSource is a profile, named by its key.
	ProfileSource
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
	return maps.Clone(b.sources[cmd])
}

// documentSources records which config keys a document sets. It reads the document again as generic values, since a
// decoded struct no longer tells a key it left out from one set to the zero value.
type documentSources struct {
	lang   markup.Markup
	source Source
	out    map[string]Source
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

		path = []string{kebab(e.ns)}
	}

	s.structValue(t, doc, path, []reflect.Type{t})
}

// Mirrors walkField's reading of a struct, so a source names the same keys the binder binds.
func (s *documentSources) structValue(t reflect.Type, doc map[string]any, path []string, ancestors []reflect.Type) {
	for f := range t.Fields() {
		key, read := s.lang.Key(f)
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

		childPath := append(slices.Clone(path), kebab(key))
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
		entryPath := append(slices.Clone(path), textOf(key))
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
	s.out[strings.Join(path, ".")] = s.source
}

// entryKey names a value set inside a map as the entry's flag would, with each key filled in.
func entryKey(leaf *entryLeaf, keys []reflect.Value) string {
	parts := strings.Split(leaf.key, "."+cliKeyPlaceholder)
	var b strings.Builder
	b.WriteString(parts[0])
	for i, key := range keys {
		b.WriteByte('.')
		b.WriteString(textOf(key))
		b.WriteString(parts[i+1])
	}

	return b.String()
}

// entrySourceName drops the entry key a whole-map source was split with, keeping the source itself.
func entrySourceName(source string) string {
	name, _, _ := strings.Cut(source, " (key ")
	return name
}

// recordMapSources names each entry a map value sets, as a flag for that entry would.
func recordMapSources(key string, m reflect.Value, src Source, out map[string]Source) {
	if !canText(m.Type().Key()) {
		out[key] = src
		return
	}

	for _, entryKey := range m.MapKeys() {
		out[key+"."+textOf(entryKey)] = src
	}
}

func (s *documentSources) replaceEntry(path []string) {
	prefix := strings.Join(path, ".") + "."
	exact := strings.Join(path, ".")
	for key := range s.out {
		if key == exact || strings.HasPrefix(key, prefix) {
			delete(s.out, key)
		}
	}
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

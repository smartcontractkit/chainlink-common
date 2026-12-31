package cli

import (
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"

	"github.com/spf13/pflag"

	"github.com/smartcontractkit/chainlink-common/x/config/commentparsing"
	"github.com/smartcontractkit/chainlink-common/x/config/internal/decode"
)

// Stand for a map key in an entry's flag name, such as chains.<key>.rpc, and its env vars'.
const cliKeyPlaceholder = "<key>"
const envKeyPlaceholder = "<KEY>"

// entryLeaf sets one value inside a map's entries, as a struct's leaf does inside the struct: chains.<key>.rpc for
// Chains map[string]Chain, or labels.<key> for Labels map[string]string.
type entryLeaf struct {
	// key holds cliKeyPlaceholder for each map key.
	key string
	// keyTypes[i] parses map key i, and paths[i] leads from its entry to the next map or the value.
	keyTypes []reflect.Type
	paths    [][]string
	goType   reflect.Type
	// each sets one entry of the map this leaf holds, so a whole map can be split into its entries.
	each *entryLeaf
}

type entryScope struct {
	owner    *leafKey
	keyTypes []reflect.Type
	// paths[i] leads from an entry of map i to map i+1. The path inside the innermost entry is the walk's goPath, as
	// it is still growing.
	paths [][]string
}

// bindEntries adds a flag for each value inside t's entries and returns the one that sets a whole entry. A map read
// whole, or keyed by something with no text form, has none.
func (e *typedEntry[T]) bindEntries(owner *leafKey, t reflect.Type, scope walkScope, doc string) (*entryLeaf, error) {
	t = commentparsing.DerefType(t)
	lang := e.b.opts.Markup
	if !decode.MergesByKey(t, lang) || !canText(t.Key()) || decode.HoldsIdentityKind(t.Key()) || slices.Contains(scope.ancestors, t) {
		return nil, nil
	}

	in := &entryScope{owner: owner, keyTypes: []reflect.Type{t.Key()}}
	if scope.entry != nil {
		in.keyTypes = append(slices.Clone(scope.entry.keyTypes), t.Key())
		in.paths = append(slices.Clone(scope.entry.paths), scope.goPath)
	}

	next := scope
	next.key += "." + cliKeyPlaceholder
	next.goPath = nil
	next.entry = in
	next.ancestors = append(slices.Clone(scope.ancestors), t)

	elem := commentparsing.DerefType(t.Elem())
	if elem.Kind() == reflect.Struct && !lang.IsLeaf(t.Elem()) && !lang.IsLeaf(elem) && !slices.Contains(next.ancestors, elem) {
		next.ancestors = append(next.ancestors, elem)
		return nil, e.walk(reflect.Zero(elem), next)
	}

	return e.bindEntryLeaf(next, t.Elem(), doc)
}

// The flag added here only shows in --help: pflag parses one with the keys filled in, which entryFlag adds.
func (e *typedEntry[T]) bindEntryLeaf(scope walkScope, t reflect.Type, doc string) (*entryLeaf, error) {
	leaf := &entryLeaf{
		key:      scope.key,
		keyTypes: scope.entry.keyTypes,
		paths:    append(slices.Clone(scope.entry.paths), scope.goPath),
		goType:   t,
	}

	usage := doc
	if envs := e.envVars(leafKey{key: leaf.key}); len(envs) > 0 {
		usage = strings.TrimSpace(usage + " [env " + strings.Join(envs, ", ") + "]")
	}

	key := strings.ReplaceAll(leaf.key, "_", "-")
	if f, _ := newFlag(key, t, reflect.Zero(commentparsing.DerefType(t)), usage, e.b.opts.ZeroIsUnset); f != nil {
		flags := e.cmd.PersistentFlags()
		if flags.Lookup(f.Name) != nil {
			return nil, fmt.Errorf("%s: flag --%s is already defined on %s", leaf.key, f.Name, e.cmd.Name())
		}

		f.Value = templateValue{f.Value}
		flags.AddFlag(f)
		e.b.entryTemplates[f] = leaf
		scope.entry.owner.entries = append(scope.entry.owner.entries, leaf)
		if doc == "" {
			e.addUndocumented(leaf.key)
		}
	}

	var err error
	leaf.each, err = e.bindEntries(scope.entry.owner, t, scope, doc)
	return leaf, err
}

type templateValue struct{ pflag.Value }

func (templateValue) Set(string) error {
	return fmt.Errorf("replace %s with a map key", cliKeyPlaceholder)
}

type errValue struct {
	pflag.Value
	err error
}

func (v errValue) Set(string) error { return v.err }

type entryFlag struct {
	leaf  *entryLeaf
	keys  []reflect.Value
	value func() reflect.Value
}

// addsEntryFlags returns a normalization func with which pflag, looking up a flag it doesn't have while parsing, finds
// one for the map entry its name holds, such as --chains.mainnet.rpc. cobra parses flags before any hook runs, so this
// is the only chance.
func (b *Binder) addsEntryFlags(existing func(*pflag.FlagSet, string) pflag.NormalizedName) func(*pflag.FlagSet, string) pflag.NormalizedName {
	return func(f *pflag.FlagSet, name string) pflag.NormalizedName {
		n := pflag.NormalizedName(name)
		if existing != nil {
			n = existing(f, name)
		}

		// Looking up and adding a flag normalize its name too.
		if b.addingEntryFlag || !f.Parsed() || strings.Contains(string(n), cliKeyPlaceholder) {
			return n
		}

		b.addingEntryFlag = true
		defer func() { b.addingEntryFlag = false }()
		if f.Lookup(string(n)) == nil {
			if flag := b.entryFlag(f, string(n)); flag != nil {
				f.AddFlag(flag)
			}
		}

		return n
	}
}

// A key that doesn't parse still gets a flag, which fails when set. For Chains map[uint32]string, --chains.x fails with
// key "x": strconv.ParseUint: parsing "x": invalid syntax, rather than unknown flag: --chains.x.
func (b *Binder) entryFlag(f *pflag.FlagSet, name string) *pflag.Flag {
	var templates []*pflag.Flag
	var names []string
	f.VisitAll(func(template *pflag.Flag) {
		if _, ok := b.entryTemplates[template]; ok {
			templates = append(templates, template)
			names = append(names, template.Name)
		}
	})

	i, texts, err := readName(names, cliKeyPlaceholder, ".", name)
	if i < 0 {
		return nil
	}

	leaf := b.entryTemplates[templates[i]]
	defaultVal := reflect.Zero(commentparsing.DerefType(leaf.goType))
	flag, get := newFlag(name, leaf.goType, defaultVal, templates[i].Usage, b.opts.ZeroIsUnset)
	if err != nil {
		flag.Value = errValue{flag.Value, err}
		return flag
	}

	keys := make([]reflect.Value, len(texts))
	for i, text := range texts {
		key, err := decode.MapKey(leaf.keyTypes[i], text, map[any]string{})
		if err != nil {
			flag.Value = errValue{flag.Value, err}
			return flag
		}

		keys[i] = key
	}

	b.entryFlags[flag] = entryFlag{leaf, keys, get}
	return flag
}

// A flag added some other way, such as cmd.Flags().String("map.a", ...) beside Map map[string]string, would be parsed
// in place of the entry flag for map.a, so it's an error.
func (b *Binder) shadowedEntries(flags *pflag.FlagSet) error {
	var templates []*pflag.Flag
	flags.VisitAll(func(f *pflag.Flag) {
		if _, ok := b.entryTemplates[f]; ok {
			templates = append(templates, f)
		}
	})

	var err error
	flags.VisitAll(func(f *pflag.Flag) {
		_, isTemplate := b.entryTemplates[f]
		if _, isEntry := b.entryFlags[f]; isEntry || isTemplate || err != nil {
			return
		}

		for _, template := range templates {
			if len(readKeys(template.Name, cliKeyPlaceholder, ".", f.Name)) > 0 {
				err = fmt.Errorf("flag --%s would set --%s; rename it", f.Name, template.Name)
				return
			}
		}
	})

	return err
}

// readName returns the index of the template name fills and the keys it fills it with, or -1 if it fills none. A key
// holds as few segments as it can, so name reads as the templates with the most segments that it fills, and filling
// those more than one way is an error. With chains.<key>.rpc and chains.<key>.labels.<key>, chains.a.labels.rpc sets
// entry rpc in a's labels, not rpc in entry a.labels. On error, the index is still one name fills.
func readName(templates []string, placeholder, sep, name string) (int, []string, error) {
	type reading struct {
		i    int
		keys []string
	}

	var found []reading
	most := 0
	for i, template := range templates {
		segments := strings.Count(template, sep) + 1
		if segments < most {
			continue
		}

		readings := readKeys(template, placeholder, sep, name)
		if len(readings) == 0 {
			continue
		}

		if segments > most {
			found, most = nil, segments
		}

		for _, keys := range readings {
			found = append(found, reading{i, keys})
		}
	}

	switch len(found) {
	case 0:
		return -1, nil, nil
	case 1:
		return found[0].i, found[0].keys, nil
	default:
		a := found[0]
		b := found[1]
		return a.i, nil, fmt.Errorf("%s could be %s with keys %q or %s with keys %q",
			name, templates[a.i], a.keys, templates[b.i], b.keys)
	}
}

// readKeys returns each way name fills template's placeholders, such as [[mainnet]] for chains.mainnet.rpc and
// chains.<key>.rpc. A key may span segments: chains.main.net.rpc fills it with main.net.
func readKeys(template, placeholder, sep, name string) [][]string {
	return fill(strings.Split(template, sep), strings.Split(name, sep), placeholder, sep)
}

func fill(want, got []string, placeholder, sep string) [][]string {
	switch {
	case len(want) == 0 && len(got) == 0:
		return [][]string{nil}
	case len(want) == 0 || len(got) == 0:
		return nil
	case want[0] != placeholder:
		if want[0] != got[0] {
			return nil
		}

		return fill(want[1:], got[1:], placeholder, sep)
	}

	var readings [][]string
	// Each segment left in want needs one of got.
	for n := 1; n <= len(got)-len(want)+1; n++ {
		key := strings.Join(got[:n], sep)
		if key == "" {
			continue
		}

		for _, rest := range fill(want[1:], got[n:], placeholder, sep) {
			readings = append(readings, append([]string{key}, rest...))
		}
	}

	return readings
}

// overlap returns a name both templates match, if there is one: a placeholder matches any segment.
func overlap(a, b, placeholder, sep string) (string, bool) {
	as, bs := strings.Split(a, sep), strings.Split(b, sep)
	if len(as) != len(bs) {
		return "", false
	}

	name := make([]string, len(as))
	for i := range as {
		switch {
		case as[i] == placeholder && bs[i] == placeholder:
			name[i] = strings.Trim(placeholder, "<>")
		case as[i] == placeholder:
			name[i] = bs[i]
		case bs[i] == placeholder || as[i] == bs[i]:
			name[i] = as[i]
		default:
			return "", false
		}
	}

	return strings.Join(name, sep), true
}

// entrySet is one value a source sets inside a map, such as rpc in entry mainnet.
type entrySet struct {
	leaf   *entryLeaf
	keys   []reflect.Value
	value  reflect.Value
	source string
	kind   SourceKind
	// rank is the env var prefix's index, as the first prefix set wins.
	rank int
}

// decodeEntries layers a map's sources lowest first, each setting whole entries or values inside them, so
// --chains.mainnet.rpc changes only rpc in the file's mainnet. It returns how the sources layer over a map, nil if
// none set it.
func (e *typedEntry[T]) decodeEntries(k leafKey, cc commandConfig, dst reflect.Value) (sourceLayer, error) {
	t := commentparsing.DerefType(k.goType)
	var file reflect.Value
	if raw, ok := cc.keys.Lookup(cc.fileValues, k.fileKey); ok {
		var err error
		if file, _, err = decode.FromFile(t, raw, k.zero); err != nil {
			return nil, err
		}
	}

	envSets, err := e.envEntrySets(k, cc)
	if err != nil {
		return nil, err
	}

	layers := [][]entrySet{envSets, e.flagEntrySets(k, cc.flags, cc)}
	if !file.IsValid() && len(layers[0]) == 0 && len(layers[1]) == 0 {
		return nil, nil
	}

	layer := func(under reflect.Value) (reflect.Value, error) {
		m := decode.MergeMaps(t, k.zero, under)
		if file.IsValid() {
			m = decode.MergeMaps(t, k.zero, m, file)
		}

		for _, sets := range layers {
			unique, uerr := oneValueEach(sets)
			if uerr != nil {
				return reflect.Value{}, uerr
			}

			for _, s := range unique {
				path := entryPath(s.leaf, s.keys)
				setEntry(m, s.leaf, s.keys, 0, s.value)
				if s.replacesEntry() {
					cc.sources.replaceEntry(path)
				}

				cc.sources.record(path, Source{s.kind, entrySourceName(s.source)})
			}
		}

		return m, nil
	}

	f := decode.AllocateField(dst, k.goPath)
	for f.Kind() == reflect.Pointer {
		if f.IsNil() {
			f.Set(reflect.New(f.Type().Elem()))
		}

		f = f.Elem()
	}

	// A profile replaces its section's maps, so the sources layer over the profile's map when it applies this layer.
	if slices.ContainsFunc(e.profileSelectors, func(s leafKey) bool { return inScope(k, s.goPath[:len(s.goPath)-1]) }) {
		return layer, nil
	}

	v, err := layer(readField(dst, k.goPath))
	if err != nil {
		return nil, err
	}

	f.Set(v)
	return layer, nil
}

func (e *typedEntry[T]) envEntrySets(k leafKey, cc commandConfig) ([]entrySet, error) {
	var sets []entrySet
	if k.flag != nil {
		for rank, name := range e.envVars(k) {
			if s := os.Getenv(name); s != "" {
				val, err := parseText(k.goType, s, e.b.opts.ZeroIsUnset)
				if err != nil {
					return nil, fmt.Errorf("invalid value %q for %s: %w", s, name, err)
				}

				sets = append(sets, splitEntries(k.each, nil, val, name, SourceEnv, rank)...)
				// A whole map is never unset, so the first prefix's value wins as without the option.
				break
			}
		}
	}

	for _, ev := range cc.entryEnvVars {
		if !slices.Contains(k.entries, ev.leaf) {
			continue
		}

		keys := make([]reflect.Value, len(ev.keys))
		for i, text := range ev.keys {
			key, err := decode.MapKey(ev.leaf.keyTypes[i], text, map[any]string{})
			if err != nil {
				return nil, fmt.Errorf("%s: %w", ev.name, err)
			}

			keys[i] = key
		}

		val, err := parseText(ev.leaf.goType, ev.value, e.b.opts.ZeroIsUnset)
		if err != nil {
			return nil, fmt.Errorf("invalid value %q for %s: %w", ev.value, ev.name, err)
		}

		sets = append(sets, entrySets(ev.leaf, keys, val, ev.name, SourceEnv, ev.rank)...)
	}

	return e.dropZero(k, cc, sets), nil
}

// entryEnvVar is an env var that sets a value inside a map, its keys as written.
type entryEnvVar struct {
	name, value string
	leaf        *entryLeaf
	rank        int
	keys        []string
}

// entryEnvVars reads every env var as the map entry it names, if any, choosing among all the maps of a command at once,
// as readName does for flags. An env var a field uses sets that field, even if its name also reads as a map entry:
// with TelemetryAuthHeaders and TelemetryAuthHeadersTTL, APP_TELEMETRY_AUTH_HEADERS_TTL is the latter.
func entryEnvVars(entries []targetEntry, fieldEnvVars map[string]string) ([]entryEnvVar, error) {
	var templates []string
	var leaves []*entryLeaf
	var ranks []int
	for _, e := range entries {
		for _, k := range e.keys() {
			for _, leaf := range k.entries {
				for rank, template := range e.envVars(leafKey{key: leaf.key}) {
					templates = append(templates, template)
					leaves = append(leaves, leaf)
					ranks = append(ranks, rank)
				}
			}
		}
	}

	environ := os.Environ()
	slices.Sort(environ)
	var out []entryEnvVar
	for _, kv := range environ {
		name, s, _ := strings.Cut(kv, "=")
		if _, isField := fieldEnvVars[name]; s == "" || isField {
			continue
		}

		i, keys, err := readName(templates, envKeyPlaceholder, "_", name)
		if err != nil {
			return nil, err
		}

		if i >= 0 {
			out = append(out, entryEnvVar{name, s, leaves[i], ranks[i], keys})
		}
	}

	return out, nil
}

func (e *typedEntry[T]) flagEntrySets(k leafKey, flags *pflag.FlagSet, cc commandConfig) []entrySet {
	var sets []entrySet
	if k.flag != nil && k.flag.Changed {
		sets = splitEntries(k.each, nil, k.value(), "--"+k.flagName, SourceFlag, 0)
	}

	flags.Visit(func(f *pflag.Flag) {
		if ef, ok := e.b.entryFlags[f]; ok && slices.Contains(k.entries, ef.leaf) {
			sets = append(sets, entrySets(ef.leaf, ef.keys, ef.value(), "--"+f.Name, SourceFlag, 0)...)
		}
	})

	return e.dropZero(k, cc, sets)
}

// dropZero records and skips a set whose value is the zero the option ignores, before oneValueEach picks the
// highest-precedence value, so a lower prefix's or flag's value can still win.
func (e *typedEntry[T]) dropZero(k leafKey, cc commandConfig, sets []entrySet) []entrySet {
	if !k.zero {
		return sets
	}

	var out []entrySet
	for _, s := range sets {
		if decode.UnsetZero(s.leaf.goType, s.value) {
			cc.sources.ignore(entryPath(s.leaf, s.keys), Source{s.kind, s.source})
			continue
		}

		out = append(out, s)
	}

	return out
}

// Reads without allocating, so an optional section left out stays nil.
func readField(v reflect.Value, path []string) reflect.Value {
	for _, p := range path {
		v = derefOrZero(v).FieldByName(p)
	}

	return derefOrZero(v)
}

// Splits a whole map into its entries: --labels a=1,b=2 becomes the same as --labels.a 1 --labels.b 2, so giving
// --labels a=1 --labels.a 3 is caught as setting it twice.
func splitEntries(each *entryLeaf, keys []reflect.Value, m reflect.Value, source string, kind SourceKind, rank int) []entrySet {
	var sets []entrySet
	for key, val := range m.Seq2() {
		entrySource := fmt.Sprintf("%s (key %q)", source, textOf(key))
		sets = append(sets, entrySets(each, append(slices.Clone(keys), key), val, entrySource, kind, rank)...)
	}

	return sets
}

func entrySets(leaf *entryLeaf, keys []reflect.Value, val reflect.Value, source string, kind SourceKind, rank int) []entrySet {
	if leaf.each != nil && val.Kind() == reflect.Map {
		return splitEntries(leaf.each, keys, val, source, kind, rank)
	}

	return []entrySet{{leaf: leaf, keys: keys, value: val, source: source, kind: kind, rank: rank}}
}

// replacesEntry reports whether the set writes the whole entry rather than a value inside it.
func (s entrySet) replacesEntry() bool {
	if s.leaf == nil || len(s.leaf.paths) != len(s.keys) {
		return false
	}

	return len(s.leaf.paths[len(s.keys)-1]) == 0
}

// Within one source, two values for one entry are an error, as two keys for one are. Across env var prefixes the
// first prefix wins, as for any env var.
func oneValueEach(sets []entrySet) ([]entrySet, error) {
	var out []entrySet
next:
	for _, s := range sets {
		for i, o := range out {
			if o.leaf != s.leaf || !slices.EqualFunc(o.keys, s.keys, reflect.Value.Equal) {
				continue
			}

			switch {
			case o.rank == s.rank:
				return nil, fmt.Errorf("%s and %s set the same value", o.source, s.source)
			case s.rank < o.rank:
				out[i] = s
			}

			continue next
		}

		out = append(out, s)
	}

	return out, nil
}

// Copies entries, map and pointer on the way down, so one a lower source or the default holds isn't changed in place.
func setEntry(m reflect.Value, leaf *entryLeaf, keys []reflect.Value, depth int, val reflect.Value) {
	entry := reflect.New(m.Type().Elem()).Elem()
	if old := m.MapIndex(keys[depth]); old.IsValid() {
		entry.Set(old)
	}

	target := ownedField(entry, leaf.paths[depth])
	if depth == len(keys)-1 {
		target.Set(val)
	} else {
		inner := decode.MergeMaps(target.Type(), false, target)
		target.Set(inner)
		setEntry(inner, leaf, keys, depth+1, val)
	}

	m.SetMapIndex(keys[depth], entry)
}

func ownedField(v reflect.Value, path []string) reflect.Value {
	v = ownPointers(v)
	for _, p := range path {
		v = ownPointers(v.FieldByName(p))
	}

	return v
}

func ownPointers(v reflect.Value) reflect.Value {
	for v.Kind() == reflect.Pointer {
		owned := reflect.New(v.Type().Elem())
		if !v.IsNil() {
			owned.Elem().Set(v.Elem())
		}

		v.Set(owned)
		v = owned.Elem()
	}

	return v
}

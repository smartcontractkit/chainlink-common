package decode

import (
	"cmp"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
)

// KeyNode is the key tree of the structs a document is decoded against, one node per key segment; the cli builds one
// from every struct a command runs with, markup.Decode from its target. See Binder.commandConfig for an example.
type KeyNode struct {
	leaf     reflect.Type
	field    reflect.StructField
	children map[string]*KeyNode
	index    int
}

// A key the markup can't tell from another, such as Value and VALUE when it matches case-insensitively, would set both
// fields, so it is rejected too.
func (n *KeyNode) Add(path []string, leaf reflect.Type, field reflect.StructField, lang Markup) error {
	if n.children == nil {
		n.children = map[string]*KeyNode{}
	}

	node := n
	for i, segment := range path {
		at := strings.Join(path[:i+1], ".")
		for name := range node.children {
			if name != segment && lang.MatchesKey(segment, name) {
				return fmt.Errorf("%s and %s differ only in case, so a config file key would set both",
					strings.Join(append(slices.Clone(path[:i]), name), "."), at)
			}
		}

		isLeaf := i == len(path)-1
		child, exists := node.children[segment]
		switch {
		case !exists:
			child = &KeyNode{children: map[string]*KeyNode{}}
			if isLeaf {
				child.leaf = leaf
				child.field = field
			}

			node.children[segment] = child
		case isLeaf || child.leaf != nil:
			return fmt.Errorf("two fields hold %s, so a config file key would set both", at)
		}

		node = child
	}

	return nil
}

// Pointers tell a key the file left out from one set to the zero value. Tags, not names, match keys, so the F<n> names
// only show in the markup's errors.
func (n *KeyNode) FileValuesType(lang Markup) reflect.Type {
	names := slices.Sorted(maps.Keys(n.children))
	fields := make([]reflect.StructField, len(names))
	for i, name := range names {
		child := n.children[name]
		child.index = i
		t := child.leaf
		if t == nil {
			t = child.FileValuesType(lang)
		}

		// A section has no field of its own, so its key stands in for one.
		field := child.field
		if field.Type == nil {
			field = reflect.StructField{Name: name}
		}

		fields[i] = reflect.StructField{
			Name: fmt.Sprintf("F%d", i),
			Type: reflect.PointerTo(t),
			Tag:  lang.RenameTag(field),
		}
	}

	return reflect.StructOf(fields)
}

// A list replaces rather than merges, or a later file could never shorten it. With zeroIsUnset, a later leaf whose
// value is the zero ZeroIsUnset treats as unset leaves the value beneath, so a lower file's or a default's shows
// through.
func (n *KeyNode) Overlay(dst, src reflect.Value, lang Markup, zeroIsUnset bool) {
	for _, child := range n.children {
		s, d := src.Field(child.index), dst.Field(child.index)
		switch {
		case s.IsNil():
		case child.leaf != nil && FieldZeroIsUnset(child.field, zeroIsUnset) && UnsetSlot(child.field.Type, s.Elem()):
		case child.leaf == nil:
			// A section the lower layers don't hold yet is allocated, so its leaves' zero checks still run; copying
			// it wholesale would let its zeros win over the defaults beneath.
			if d.IsNil() {
				d.Set(reflect.New(d.Type().Elem()))
			}

			child.Overlay(d.Elem(), s.Elem(), lang, zeroIsUnset)
		case d.IsNil():
			d.Set(s)
		case MergesByKey(child.leaf, lang):
			// The slots share their element type with the field, whose zeros are what the merge judges; the keys are
			// the slots' own, already read as text.
			d.Elem().Set(MergeMaps(d.Elem().Type(), FieldZeroIsUnset(child.field, zeroIsUnset), d.Elem(), s.Elem()))
		default:
			d.Set(s)
		}
	}
}

func (n *KeyNode) Lookup(v reflect.Value, path []string) (reflect.Value, bool) {
	node := n
	for _, segment := range path {
		node = node.children[segment]
		if v = v.Field(node.index); v.IsNil() {
			return reflect.Value{}, false
		}

		v = v.Elem()
	}

	return v, true
}

var (
	stringType = reflect.TypeFor[string]()
	anyType    = reflect.TypeFor[any]()
)

// Config file map keys are text, so every key is read as a string and parsed as its flag would be (see SetText), even
// one the markup could read itself, so two texts for one key are always caught.
//
// A recursive type that needs converting, such as type M map[uint32]*M, is an error: the inner M can't be converted.
// With zeroIsUnset, a text type the language can only fill through its own UnmarshalText, such as pkg/config.Duration,
// is widened to string, so an empty text is seen before that method, which fails on "".
func FileValueType(t reflect.Type, lang Markup, zeroIsUnset bool) (reflect.Type, error) {
	return fileTyper{lang: lang, visiting: map[reflect.Type]bool{}}.valueType(t, zeroIsUnset)
}

type fileTyper struct {
	lang Markup
	// visiting holds the types being converted, false until one is reached again inside itself.
	visiting map[reflect.Type]bool
}

func (ft fileTyper) valueType(t reflect.Type, zeroIsUnset bool) (reflect.Type, error) {
	// any is the slot the markup parses into, so a table, an array or a scalar all decode.
	if IsDiscard(t) {
		return anyType, nil
	}

	// Only a value at a config key of its own reads an empty text as unset, and only one whose UnmarshalText fails
	// on "" needs widening to see it first: one that reads "" decodes as the markup says, and its zero is judged
	// then, so the markup's own decoding of any other value stands. A map's values and a list's elements merge and
	// replace as wholes, so their empty texts stay the markup's to reject, as a flag's element's are.
	if zeroIsUnset && ReadsText(t) {
		if _, err := FromText(t, ""); err != nil {
			return stringType, nil
		}
	}

	if _, ok := ft.visiting[t]; ok {
		ft.visiting[t] = true
		// Recursion itself is not an error, for example, nothing should stop the type below from being used.
		// type Endpoint struct {
		// 	 URL      string
		// 	 Fallback *Endpoint
		// }
		// We only prevent recursive definitions if we need to modify the type
		// type Endpoint struct {
		// 	 URLs      map[int32]string
		// 	 Fallback *Endpoint
		// }
		// because Go's reflection can't redefine it for the string parsing of the key as
		// <runtime type> struct {
		// 	 URLs      map[string]string
		// 	 Fallback *<runtime type>
		// }
		return t, nil
	}

	if ft.lang.IsLeaf(t) {
		return t, nil
	}

	ft.visiting[t] = false
	defer delete(ft.visiting, t)
	out, err := ft.convert(t, zeroIsUnset)
	if err != nil {
		return nil, err
	}

	if ft.visiting[t] && out != t {
		return nil, fmt.Errorf("%s holds itself and a map with non-string keys, which a config file can't set; "+
			"key the map by string", t)
	}

	return out, nil
}

func (ft fileTyper) convert(t reflect.Type, zeroIsUnset bool) (reflect.Type, error) {
	var wrap func(reflect.Type) reflect.Type
	// A map's values, a list's elements and a pointer's element merge or replace as wholes, so none of them reads an
	// empty text as unset.
	if t.Kind() != reflect.Struct {
		zeroIsUnset = false
	}

	switch t.Kind() {
	case reflect.Map:
		if HoldsIdentityKind(t.Key()) {
			return nil, fmt.Errorf("%s has keys that hold a pointer, channel or interface, which can compare by address, "+
				"so 2 and 2 could be different keys; key it by value", t)
		}

		wrap = func(elem reflect.Type) reflect.Type { return reflect.MapOf(stringType, elem) }
	case reflect.Slice:
		wrap = reflect.SliceOf
	case reflect.Array:
		wrap = func(elem reflect.Type) reflect.Type { return reflect.ArrayOf(t.Len(), elem) }
	case reflect.Pointer:
		wrap = reflect.PointerTo
	case reflect.Struct:
		return ft.structType(t, zeroIsUnset)
	default:
		return t, nil
	}

	elem, err := ft.valueType(t.Elem(), zeroIsUnset)
	if err != nil {
		return nil, err
	}

	// !readsText ensures that a type backed by a string is still given a chance to detect duplicate parsing
	// to the same value. For example if type foo string has an UnmarshalText that lower cases input, we need to ensure
	// 'foo' and 'Foo' are considered collisions instead of silently replacing them.
	if elem == t.Elem() && (t.Kind() != reflect.Map || t.Key().Kind() == reflect.String && !ReadsText(t.Key())) {
		return t, nil
	}

	return wrap(elem), nil
}

// Unexported fields, which reflect.StructOf can't make, and fields the markup ignores are never set from a file, so
// they're left out. StructOf doesn't promote an embedded field's methods either, so a struct that embeds one can't be
// rebuilt.
func (ft fileTyper) structType(t reflect.Type, zeroIsUnset bool) (reflect.Type, error) {
	var fields []reflect.StructField
	changed, embeds := false, false
	for f := range t.Fields() {
		_, read, err := ft.lang.Key(f)
		if err != nil {
			return nil, err
		}

		if !read || (!f.IsExported() && !f.Anonymous) {
			continue
		}

		// A pointer's or a kept zero's presence is never unset, so neither is widened.
		fieldType, err := ft.valueType(f.Type, FieldZeroIsUnset(f, zeroIsUnset))
		if err != nil {
			return nil, err
		}

		changed = changed || fieldType != f.Type
		embeds = embeds || f.Anonymous
		fields = append(fields, reflect.StructField{Name: f.Name, Type: fieldType, Tag: f.Tag})
	}

	switch {
	case !changed:
		return t, nil
	case embeds:
		return nil, fmt.Errorf("%s holds a map with non-string keys and embeds a field, so it can't be rebuilt to read "+
			"the keys as text; name the embedded field", t)
	default:
		return reflect.StructOf(fields), nil
	}
}

// FromFile turns a value decoded as FileValueType(t) back into t, parsing the map keys that were read as strings.
// zeroIsUnset must already be false for a pointer field, whose presence is never unset. It reports whether v is the
// zero ZeroIsUnset leaves unset: a caller merging by key keeps the value beneath, and a struct's unset field keeps the
// zero it was made with.
func FromFile(t reflect.Type, v reflect.Value, zeroIsUnset bool) (reflect.Value, bool, error) {
	if IsDiscard(t) {
		return reflect.Zero(t), false, nil
	}

	// A map's, a struct's and a pointer's zeros are judged below, even when the value already has the type, as a
	// converted map's does when it merges over another file's — except a text scalar's, which is one value even
	// when a map or a struct backs it: its entries are not config keys, so it is judged whole.
	if v.Type() == t && (ReadsText(t) || !zeroIsUnset || t.Kind() != reflect.Map && t.Kind() != reflect.Struct &&
		t.Kind() != reflect.Pointer) {
		return v, zeroIsUnset && UnsetZero(t, v), nil
	}

	// The string slot a text type was widened to; a string kind that didn't was returned by the check above.
	if v.Kind() == reflect.String {
		if v.String() == "" {
			return reflect.Zero(t), true, nil
		}

		val, err := FromText(t, v.String())
		if err != nil {
			return reflect.Value{}, false, err
		}

		return val, zeroIsUnset && UnsetZero(t, val), nil
	}

	switch t.Kind() {
	case reflect.Map:
		out := reflect.MakeMapWithSize(t, v.Len())
		// The keys are already parsed, so only the values' zeros are judged.
		if v.Type() == t {
			for key, val := range v.Seq2() {
				elem, unset, err := FromFile(t.Elem(), val, zeroIsUnset)
				if err != nil {
					return reflect.Value{}, false, err
				}

				// An unset value leaves the key out, so the map it merges over keeps its own.
				if !unset {
					out.SetMapIndex(key, elem)
				}
			}

			return out, false, nil
		}

		seen := map[any]string{}
		// Sorted, so a collision is reported the same way every run.
		rawKeys := v.MapKeys()
		slices.SortFunc(rawKeys, func(a, b reflect.Value) int { return cmp.Compare(a.String(), b.String()) })
		for _, rawKey := range rawKeys {
			key, err := MapKey(t.Key(), rawKey.String(), seen)
			if err != nil {
				return reflect.Value{}, false, err
			}

			elem, unset, err := FromFile(t.Elem(), v.MapIndex(rawKey), zeroIsUnset)
			if err != nil {
				return reflect.Value{}, false, err
			}

			// An unset value leaves the key out, so the map it merges over keeps its own.
			if !unset {
				out.SetMapIndex(key, elem)
			}
		}

		return out, false, nil
	case reflect.Slice, reflect.Array:
		out := reflect.New(t).Elem()
		if t.Kind() == reflect.Slice {
			out = reflect.MakeSlice(t, v.Len(), v.Len())
		}

		for i := range v.Len() {
			// A list replaces whole, so its elements get no zero handling.
			elem, _, err := FromFile(t.Elem(), v.Index(i), false)
			if err != nil {
				return reflect.Value{}, false, err
			}

			out.Index(i).Set(elem)
		}

		return out, false, nil
	case reflect.Struct:
		// A text scalar, even one that is a struct such as pkg/config.Duration, is judged whole: its zero may hold
		// state no field loop can see or write.
		if zeroIsUnset && UnsetZero(t, v) {
			return reflect.Zero(t), true, nil
		}

		out := reflect.New(t).Elem()
		if v.Type() == t {
			out.Set(v)
		}

		for i := range t.NumField() {
			// Reflection can't write an unexported field, and a config file can't set one, so the copy keeps it.
			if !t.Field(i).IsExported() {
				continue
			}

			src := v.FieldByName(t.Field(i).Name)
			if !src.IsValid() {
				continue
			}

			field, unset, err := FromFile(t.Field(i).Type, src, FieldZeroIsUnset(t.Field(i), zeroIsUnset))
			if err != nil {
				return reflect.Value{}, false, err
			}

			// An unset field leaves the zero the copy holds, or the zero it was made with.
			if !unset {
				out.Field(i).Set(field)
			}
		}

		return out, false, nil
	case reflect.Pointer:
		if v.IsNil() {
			return reflect.Zero(t), false, nil
		}

		// A pointer replaces whole, so its contents get no zero handling: a key it loses to the option could never
		// be recovered from beneath.
		elem, _, err := FromFile(t.Elem(), v.Elem(), false)
		if err != nil {
			return reflect.Value{}, false, err
		}

		out := reflect.New(t.Elem())
		out.Elem().Set(elem)
		return out, false, nil
	default:
		return reflect.Value{}, false, fmt.Errorf("cannot read %s from %s", t, v.Type())
	}
}

// Pointers and channels compare by identity, so two parses of one text are different keys. An interface may hold
// either, or a value that can't be a key at all. Arrays and structs are the only composite key types, and neither can
// hold itself except through a pointer.
func HoldsIdentityKind(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Pointer, reflect.UnsafePointer, reflect.Chan, reflect.Interface:
		return true
	case reflect.Array:
		return HoldsIdentityKind(t.Elem())
	case reflect.Struct:
		for field := range t.Fields() {
			if HoldsIdentityKind(field.Type) {
				return true
			}
		}

		return false
	default:
		return false
	}
}

// seen makes two texts that parse to one key, such as 16 and 0x10, an error rather than one silently replacing the
// other.
func MapKey(keyType reflect.Type, keyText string, seen map[any]string) (reflect.Value, error) {
	key := reflect.New(keyType).Elem()
	if err := SetText(key, keyText); err != nil {
		return reflect.Value{}, fmt.Errorf("key %q: %w", keyText, err)
	}

	// NaN never equals itself, nor does a key holding one, so each would be its own key and no lookup could find one.
	if !key.Equal(key) {
		return reflect.Value{}, fmt.Errorf("key %q never equals itself, as NaN doesn't, so it can't be looked up", keyText)
	}

	if other, dup := seen[key.Interface()]; dup && other != keyText {
		return reflect.Value{}, fmt.Errorf("keys %q and %q are both %v", other, keyText, key.Interface())
	}

	seen[key.Interface()] = keyText
	return key, nil
}

// A map read whole, by the markup or as a flag's text, is one value, so a later source replaces it.
func MergesByKey(t reflect.Type, lang Markup) bool {
	return t.Kind() == reflect.Map && !lang.IsLeaf(t) && !ReadsText(t)
}

// MergeMaps merges srcs in order, later keys winning. The first source is the value beneath, so its entries are its
// own, zeros and all: zeroIsUnset applies only to the later sources, where a scalar zero is unset, so the value under
// its key shows through, and a later entry's struct merges field by field the same way.
func MergeMaps(t reflect.Type, zeroIsUnset bool, srcs ...reflect.Value) reflect.Value {
	out := reflect.MakeMap(t)
	for i, m := range srcs {
		check := zeroIsUnset && i > 0
		for key, val := range m.Seq2() {
			old := out.MapIndex(key)
			if check {
				if !old.IsValid() && UnsetZero(t.Elem(), val) {
					continue
				}

				if old.IsValid() {
					merged, keep := overZero(t.Elem(), old, val)
					if !keep {
						continue
					}

					val = merged
				}
			}

			out.SetMapIndex(key, val)
		}
	}

	return out
}

// overZero merges val over old for one map entry of elem type, val's zeros keeping old's. keep is false when val is
// itself the zero that ZeroIsUnset leaves to old.
func overZero(elem reflect.Type, old, val reflect.Value) (merged reflect.Value, keep bool) {
	if UnsetZero(elem, val) {
		return old, false
	}

	// A text scalar, even one a map or a struct backs, is one value: its entries and fields aren't config keys, so
	// val replaces old whole rather than key by key.
	if UnsetAsText(elem) {
		return val, true
	}

	if elem.Kind() == reflect.Map {
		return MergeMaps(elem, true, old, val), true
	}

	if elem.Kind() == reflect.Struct {
		out := reflect.New(elem).Elem()
		out.Set(val)
		for i := range elem.NumField() {
			// Reflection can't write an unexported field, and a config file can't set one, so it keeps val's.
			if !elem.Field(i).IsExported() {
				continue
			}

			fType := elem.Field(i).Type
			switch {
			case FieldZeroIsUnset(elem.Field(i), true) && UnsetZero(fType, out.Field(i)):
				out.Field(i).Set(old.Field(i))
			case fType.Kind() == reflect.Map:
				out.Field(i).Set(MergeMaps(fType, true, old.Field(i), out.Field(i)))
			case fType.Kind() == reflect.Struct:
				merged, _ := overZero(fType, old.Field(i), out.Field(i))
				out.Field(i).Set(merged)
			}
		}

		return out, true
	}

	return val, true
}

// Call only to write, so sections are allocated only when something in them is set.
func AllocateField(v reflect.Value, path []string) reflect.Value {
	for _, p := range path {
		for v.Kind() == reflect.Pointer {
			if v.IsNil() {
				if !v.CanSet() {
					return reflect.Value{}
				}

				v.Set(reflect.New(v.Type().Elem()))
			}

			v = v.Elem()
		}

		if v.Kind() != reflect.Struct {
			return reflect.Value{}
		}

		if v = v.FieldByName(p); !v.IsValid() {
			return reflect.Value{}
		}
	}

	return v
}

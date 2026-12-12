package decode

import (
	"encoding"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/go-playground/validator/v10"

	"github.com/smartcontractkit/chainlink-common/pkg/config"
)

// flattenedMarker names an embedded field the markup flattens, so configKey can drop its segment. It can be any string
// that is non-empty (the validator replaces "" with the Go name), is never a config key, and has no '.', '[' or ']'
// (configKey rewrites and splits on those before comparing, so a marker with them would never match).
const flattenedMarker = "\x00"

// With config key names, the validator's namespaces differ from config keys only by the root type's name, [i] indices,
// and flattened embeds, which configKey fixes.
func NewValidator(lang Markup) *validator.Validate {
	v := validator.New()
	v.RegisterTagNameFunc(func(f reflect.StructField) string {
		key, read, err := lang.Key(f)
		switch {
		case err != nil:
			// Walking every field reports a Multi's disagreement before validation runs.
			return f.Name
		case !read:
			return f.Name
		case key == "":
			return flattenedMarker
		default:
			return key
		}
	})

	return v
}

// RuleError names fields in the error by config key rather than Go path: a field renamed by its tag appears in the
// message under its new name. root is the struct's own type, dereferenced; namespace, if set, is the first segment of
// every key, as the cli's RegisterInNamespace sets it.
func RuleError(lang Markup, namespace string, root reflect.Type, fe validator.FieldError) error {
	rule := fe.Tag()
	if params := strings.Fields(fe.Param()); len(params) > 0 {
		ns := fe.Namespace()
		parent := ns[:strings.LastIndex(ns, ".")]
		siblings := parentType(root, fe.StructNamespace())
		for i, p := range params {
			if f, ok := siblings.FieldByName(p); ok {
				if key, _, err := lang.Key(f); err == nil && key != "" {
					params[i] = configKey(namespace, parent+"."+key)
				}
			}
		}

		rule += "=" + strings.Join(params, " ")
	}

	return fmt.Errorf("%s failed on the '%s' tag", configKey(namespace, fe.Namespace()), rule)
}

func parentType(root reflect.Type, structNS string) reflect.Type {
	t := root
	segments := strings.Split(structNS, ".")
	for _, segment := range segments[1 : len(segments)-1] {
		name, rest, indexed := strings.Cut(segment, "[")
		f, _ := t.FieldByName(name)
		t = DerefType(f.Type)
		for ; indexed; _, rest, indexed = strings.Cut(rest, "[") {
			t = DerefType(t.Elem())
		}
	}

	return t
}

type ValidatedError struct {
	Key []string
	Err error
}

// ValidatedErrors calls ValidateConfig on every value in v that implements pkg/config.Validated. Each failure is
// named by the value's config key, which namespace, if set, starts. A value is called once however it is reached,
// and values are checked inside a Validated one.
func ValidatedErrors(lang Markup, namespace string, v reflect.Value) []ValidatedError {
	var out []ValidatedError
	if namespace != "" {
		validatedErrors(true, []string{namespace}, v, lang, &out)
	} else {
		validatedErrors(true, nil, v, lang, &out)
	}

	return out
}

func validatedErrors(checkInterface bool, path []string, v reflect.Value, lang Markup, out *[]ValidatedError) {
	if checkInterface && v.CanInterface() {
		if vc, ok := v.Interface().(config.Validated); ok {
			if err := vc.ValidateConfig(); err != nil {
				*out = append(*out, ValidatedError{slices.Clone(path), err})
			}
		} else if v.CanAddr() {
			if vc, ok := v.Addr().Interface().(config.Validated); ok {
				if err := vc.ValidateConfig(); err != nil {
					*out = append(*out, ValidatedError{slices.Clone(path), err})
				}
			}
		}
	}

	t := v.Type()
	if t.Kind() == reflect.Pointer {
		if v.IsNil() {
			return
		}

		v, t = v.Elem(), t.Elem()
	}

	switch t.Kind() {
	case reflect.Struct:
		for i := range t.NumField() {
			f := t.Field(i)
			key, read, err := lang.Key(f)
			// The markup's decoder never reads it, so no key of ours may either.
			if err != nil || !read || (!f.IsExported() && key != "") {
				continue
			}

			fv := v.Field(i)
			if fv.Kind() == reflect.Pointer && fv.IsNil() {
				continue
			}

			child := path
			if key != "" {
				child = append(slices.Clone(path), key)
			}

			// An anonymous field's methods are promoted to its parent, so the parent's check covers it.
			validatedErrors(!f.Anonymous, child, fv, lang, out)
		}
	case reflect.Map:
		for iter := v.MapRange(); iter.Next(); {
			mv := iter.Value()
			if mv.Kind() == reflect.Pointer && mv.IsNil() {
				continue
			}

			// A map value has no address of its own, so a validator on a pointer of one is checked on a copy that has one.
			pv := reflect.New(mv.Type())
			pv.Elem().Set(mv)
			validatedErrors(true, append(slices.Clone(path), keyText(iter.Key())), pv.Elem(), lang, out)
		}
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			iv := v.Index(i)
			if iv.Kind() == reflect.Pointer && iv.IsNil() {
				continue
			}

			validatedErrors(true, append(slices.Clone(path), strconv.Itoa(i)), iv, lang, out)
		}
	}
}

// keyText names a map key in a config key. A map's key has no address, so it is copied to one, and fmt's %v alone
// misses a pointer-receiver marshaller.
func keyText(v reflect.Value) string {
	if !v.CanAddr() {
		pv := reflect.New(v.Type())
		pv.Elem().Set(v)
		v = pv.Elem()
	}

	if m, ok := v.Addr().Interface().(encoding.TextMarshaler); ok {
		if text, err := m.MarshalText(); err == nil {
			return string(text)
		}
	}

	return fmt.Sprintf("%v", v)
}

var indexReplacer = strings.NewReplacer("[", ".", "]", "")

// List indices and map keys become segments, as pkg/config.Validate names them: Nodes.1.Name.
func configKey(namespace, ns string) string {
	_, ns, _ = strings.Cut(ns, ".")
	if namespace != "" {
		ns = namespace + "." + ns
	}

	segments := strings.Split(indexReplacer.Replace(ns), ".")
	return strings.Join(slices.DeleteFunc(segments, func(s string) bool { return s == flattenedMarker }), ".")
}

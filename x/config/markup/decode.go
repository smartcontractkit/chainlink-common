package markup

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/go-playground/validator/v10"

	"github.com/smartcontractkit/chainlink-common/x/config/internal/decode"
)

// Decode decodes one document into v strictly, as the cli reads a config file, then checks its validate tags, then
// calls ValidateConfig on every value in v that implements pkg/config.Validated. Map keys are
// parsed as text, so a key type the language can't read itself still works, and two texts for one key are an error.
// Failures are named by config key. ext is the document's file extension without the dot, or "" if it has none.
//
// A key the document leaves out leaves v's own value alone, so defaults can stay in code; only pointer sections on the
// way to a set field are allocated, so an untouched optional *struct stays nil. A map's entries merge by key over the
// field's own value, as they do over a default at every cli source. With [ZeroIsUnset], a zero value in the document
// is unset, so v's own value applies.
func Decode(lang Markup, ext string, data []byte, v any, opts ...DecodeOption) error {
	if lang == nil {
		return Err
	}

	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return errors.New("target must be a non-nil pointer to struct")
	}

	if rv = rv.Elem(); rv.Kind() != reflect.Struct {
		return errors.New("target must be a non-nil pointer to struct")
	}

	w := keyWalker{lang: lang, keys: &decode.KeyNode{}}
	for _, o := range opts {
		w.zeroIsUnset = w.zeroIsUnset || o.zeroIsUnset
	}

	if err := w.walk(rv.Type(), nil, nil, []reflect.Type{rv.Type()}); err != nil {
		return err
	}

	// Pointers tell a key the document left out from one set to the zero value.
	fileValues := reflect.New(w.keys.FileValuesType(lang))
	if err := lang.Unmarshal(ext, data, fileValues.Interface()); err != nil {
		return err
	}

	for _, leaf := range w.leaves {
		raw, ok := w.keys.Lookup(fileValues.Elem(), leaf.fileKey)
		// A discarded value is parsed into any, then dropped.
		if !ok || decode.IsDiscard(leaf.goType) {
			continue
		}

		// Gates every zero check for the leaf, as FromFile's own recursion gates each field of a struct it holds.
		val, unset, err := decode.FromFile(leaf.goType, raw, leaf.zero)
		if err != nil {
			return fmt.Errorf("%s: %w", strings.Join(leaf.fileKey, "."), err)
		}

		if unset {
			continue
		}

		f := decode.AllocateField(rv, leaf.goPath)
		for f.Kind() == reflect.Pointer {
			if f.IsNil() {
				f.Set(reflect.New(f.Type().Elem()))
			}

			f = f.Elem()
		}

		if decode.MergesByKey(f.Type(), lang) {
			f.Set(decode.MergeMaps(f.Type(), leaf.zero, f, val))
		} else {
			f.Set(val)
		}
	}

	err := decode.NewValidator(lang).Struct(rv.Addr().Interface())
	fieldErrs, ok := errors.AsType[validator.ValidationErrors](err)
	if err != nil && !ok {
		return err
	}

	if len(fieldErrs) > 0 {
		// A tag failure can leave a value ValidateConfig can't read, so the tags are checked first.
		errs := make([]error, len(fieldErrs))
		for i, fe := range fieldErrs {
			errs[i] = decode.RuleError(lang, "", rv.Type(), fe)
		}

		return errors.Join(errs...)
	}

	var errs []error
	for _, ve := range decode.ValidatedErrors(lang, "", rv) {
		if key := strings.Join(ve.Key, "."); key != "" {
			errs = append(errs, fmt.Errorf("%s: %w", key, ve.Err))
		} else {
			errs = append(errs, ve.Err)
		}
	}

	return errors.Join(errs...)
}

// DecodeOption customizes one [Decode] call.
type DecodeOption struct {
	zeroIsUnset bool
}

// ZeroIsUnset treats a zero value in the document as unset, so v's own value applies: a text is unset when empty, and
// any other scalar when it decodes to zero, such as 0 or "0s". A map's entry merges field by field, so an entry's
// zeros leave v's own value too, and the value beneath keeps the zeros of its own. A map's values and a list's
// elements are wholes: an empty text there fails to parse, and their other zeros are kept. Bools, pointers, maps,
// slices and structs are never unset whole.
func ZeroIsUnset() DecodeOption {
	return DecodeOption{zeroIsUnset: true}
}

// fileLeaf is one settable field of v: fileKey names it in a document, goPath and goType name it in v.
type fileLeaf struct {
	fileKey []string
	goPath  []string
	goType  reflect.Type
	// zero gates every zero check for the leaf, as FromFile's own recursion gates each field of a struct it holds.
	zero bool
}

// keyWalker builds a struct's key tree in keys and its leaves in leaves, as the cli builds one for a command's structs.
type keyWalker struct {
	lang   Markup
	keys   *decode.KeyNode
	leaves []fileLeaf
	// zeroIsUnset widens a text leaf's file slot to string and skips its zero, so v's own value applies.
	zeroIsUnset bool
}

// A field the markup flattens adds no key segment, a field it never reads is left out, and two fields one document key
// would set are an error.
func (w *keyWalker) walk(t reflect.Type, fileKey, goPath []string, ancestors []reflect.Type) error {
	for f := range t.Fields() {
		key, read, err := w.lang.Key(f)
		if err != nil {
			return err
		}

		// The markup's decoder never reads it, so nothing else may either.
		if !read || (!f.IsExported() && key != "") {
			continue
		}

		elem := decode.DerefType(f.Type)
		fieldPath := append(slices.Clone(goPath), f.Name)
		childKey := fileKey
		if key != "" {
			childKey = append(slices.Clone(fileKey), key)
		}

		// A struct already being walked is a leaf, so a recursive type can't walk forever.
		if decode.IsDiscard(f.Type) || elem.Kind() != reflect.Struct || w.lang.IsLeaf(f.Type) || w.lang.IsLeaf(elem) ||
			slices.Contains(ancestors, elem) {
			fileType, err := decode.FileValueType(elem, w.lang, decode.FieldZeroIsUnset(f, w.zeroIsUnset))
			if err != nil {
				return fmt.Errorf("%s: %w", f.Name, err)
			}

			if err = w.keys.Add(childKey, fileType, f, w.lang); err != nil {
				return err
			}

			w.leaves = append(w.leaves, fileLeaf{
				fileKey: childKey, goPath: fieldPath, goType: elem, zero: decode.FieldZeroIsUnset(f, w.zeroIsUnset),
			})
			continue
		}

		// reflect can't allocate an unexported embedded pointer, so none of its fields could be set.
		if f.Anonymous && !f.IsExported() && f.Type.Kind() == reflect.Pointer {
			return fmt.Errorf("embedded *%s is unexported, so nothing can allocate it; "+
				"export the type or embed it by value", elem.Name())
		}

		if err := w.walk(elem, childKey, fieldPath, append(slices.Clone(ancestors), elem)); err != nil {
			return err
		}
	}

	return nil
}

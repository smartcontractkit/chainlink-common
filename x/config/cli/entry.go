package cli

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"

	"github.com/go-playground/validator/v10"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/smartcontractkit/chainlink-common/x/config/commentparsing"
	"github.com/smartcontractkit/chainlink-common/x/config/internal/decode"
)

type targetEntry interface {
	binder() *Binder
	command() *cobra.Command
	namespace() string
	keys() []leafKey
	addKey(k leafKey)
	undocumented() []string
	addUndocumented(key string)
	envVars(k leafKey) []string

	addDocumentSources(s *documentSources, doc map[string]any)

	// Only pointer sections on the way to a set field are allocated, so an untouched optional *struct stays nil for
	// `required_without` and `excluded_with`.
	decode(cc commandConfig) error

	// Runs after the full decode so cross-field rules see every value.
	validate() error
}

type leafKey struct {
	// key names the flag and env vars, such as server.listen-addr.
	key string

	fileKey []string

	flagName string

	// flag is nil for a config-file-only field, which has no env var either.
	flag  *pflag.Flag
	value func() reflect.Value

	// goPath and goType save walking the struct again.
	goPath []string
	goType reflect.Type

	// fileType is goType with every map key a string, such as map[string]string for map[uint32]string. A config file
	// is decoded into it rather than goType, so decode.FromFile can parse each key as its flag would and catch two texts for
	// one key, such as 16 and 0x10. Flags and env vars are already text, so they don't use it.
	fileType reflect.Type

	// field is the field's own, so the type a config file is decoded into reads the value as the field does.
	field reflect.StructField

	// entries set values inside a map's entries, such as chains.<key>.rpc; each is the one that sets a whole entry.
	entries []*entryLeaf
	each    *entryLeaf

	// required is a `required` rule on the field, which a profile's help leaves to the sources.
	required bool

	// zero gates [Options].ZeroIsUnset for the field: false for a pointer, whose presence is never unset.
	zero bool
}

type typedEntry[T any] struct {
	b      *Binder
	cmd    *cobra.Command
	dst    *T
	leaves []leafKey

	// ns, if set, is the first segment of every key.
	ns string

	// profiles run after the sources are decoded, given the leaves a source set and the sources' keys.
	profiles []func(supplied map[string]sourceLayer, sources *sourceSet) error

	// profileSelectors holds each registered profile's selector, so a new one overlapping its section fails Register:
	// each profile rebuilds its whole section, so two on one section would drop each other's values.
	profileSelectors []leafKey

	undocumentedKeys []string
}

func (e *typedEntry[T]) binder() *Binder { return e.b }

func (e *typedEntry[T]) command() *cobra.Command { return e.cmd }

func (e *typedEntry[T]) namespace() string { return e.ns }

func (e *typedEntry[T]) keys() []leafKey { return e.leaves }

func (e *typedEntry[T]) addKey(k leafKey) { e.leaves = append(e.leaves, k) }

func (e *typedEntry[T]) undocumented() []string { return e.undocumentedKeys }

func (e *typedEntry[T]) addUndocumented(key string) {
	e.undocumentedKeys = append(e.undocumentedKeys, key)
}

func (e *typedEntry[T]) envVars(k leafKey) []string {
	name := decode.EnvName(k.key)
	if len(e.b.opts.Prefixes) == 0 {
		return []string{name}
	}

	names := make([]string, len(e.b.opts.Prefixes))
	for i, prefix := range e.b.opts.Prefixes {
		names[i] = name
		if prefix != "" {
			names[i] = strings.TrimSuffix(strings.ToUpper(prefix), "_") + "_" + name
		}
	}

	return names
}

// sourcedValue is a value a source set, with the source it came from. unset marks a zero that [Options].ZeroIsUnset
// leaves unset for the field.
type sourcedValue struct {
	value  reflect.Value
	source Source
	unset  bool
}

// Highest precedence first. An env var parses as the flag would, so both accept the same input.
func (e *typedEntry[T]) sources(k leafKey, cc commandConfig) ([]sourcedValue, error) {
	var vals []sourcedValue
	if k.flag != nil {
		if k.flag.Changed {
			vals = append(vals, sourcedValue{k.value(), Source{SourceFlag, "--" + k.flagName}, e.zeroUnset(k, k.value())})
		}

		for _, name := range e.envVars(k) {
			// Empty counts as unset, so a stray export can't blank a file value.
			if s := os.Getenv(name); s != "" {
				val, err := parseText(k.goType, s, e.b.opts.ZeroIsUnset)
				if err != nil {
					return nil, fmt.Errorf("invalid value %q for %s: %w", s, name, err)
				}

				unset := e.zeroUnset(k, val)
				vals = append(vals, sourcedValue{val, Source{SourceEnv, name}, unset})
				// A zero the option ignores leaves the next prefix's value to win.
				if !unset {
					break
				}
			}
		}
	}

	if raw, ok := cc.keys.Lookup(cc.fileValues, k.fileKey); ok {
		val, _, err := decode.FromFile(commentparsing.DerefType(k.goType), raw, k.zero)
		if err != nil {
			return nil, err
		}

		// Overlay already dropped the file's zeros, and files are recorded as they are read, so only the value is
		// needed here.
		vals = append(vals, sourcedValue{val, Source{SourceFile, ""}, false})
	}

	return vals, nil
}

// zeroUnset reports whether val is a zero that [Options].ZeroIsUnset leaves unset for k.
func (e *typedEntry[T]) zeroUnset(k leafKey, val reflect.Value) bool {
	return k.zero && decode.UnsetZero(k.goType, val)
}

func (e *typedEntry[T]) validate() error {
	root := commentparsing.DerefType(reflect.TypeFor[T]())
	err := decode.NewValidator(e.b.opts.Markup).Struct(e.dst)
	fieldErrs, ok := errors.AsType[validator.ValidationErrors](err)
	if err != nil && !ok {
		return err
	}

	leaves := make(map[string]leafKey, len(e.leaves))
	for _, k := range e.leaves {
		leaves[strings.Join(k.goPath, ".")] = k
	}

	if len(fieldErrs) > 0 {
		// A tag failure can leave a value ValidateConfig can't read, so the tags are checked first.
		errs := make([]error, len(fieldErrs))
		for i, fe := range fieldErrs {
			errs[i] = decode.RuleError(e.b.opts.Markup, e.ns, root, fe)
			// StructNamespace starts with the root struct's type name, which goPath doesn't hold.
			_, goKey, _ := strings.Cut(fe.StructNamespace(), ".")
			if k, ok := leaves[goKey]; ok {
				errs[i] = fmt.Errorf("%w; set it with %s", errs[i], strings.Join(e.setBy(k), ", "))
			}
		}

		return errors.Join(errs...)
	}

	var errs []error
	for _, ve := range decode.ValidatedErrors(e.b.opts.Markup, e.ns, reflect.ValueOf(e.dst).Elem()) {
		errs = append(errs, e.validatedError(ve))
	}

	return errors.Join(errs...)
}

func (e *typedEntry[T]) validatedError(ve decode.ValidatedError) error {
	key := strings.Join(ve.Key, ".")
	if key == "" {
		return ve.Err
	}

	if k, ok := e.owningLeaf(ve.Key); ok {
		return fmt.Errorf("%s: %w; set it with %s", key, ve.Err, strings.Join(e.setBy(k), ", "))
	}

	return fmt.Errorf("%s: %w", key, ve.Err)
}

// setBy names every way a leaf is set, as a tag error's do.
func (e *typedEntry[T]) setBy(k leafKey) []string {
	var sources []string
	if k.flag != nil {
		sources = append([]string{"--" + k.flagName}, e.envVars(k)...)
	}

	return append(sources, strings.Join(k.fileKey, ".")+" in a config file")
}

func (e *typedEntry[T]) owningLeaf(key []string) (leafKey, bool) {
	best := -1
	for i, k := range e.leaves {
		if len(k.fileKey) <= len(key) && slices.Equal(k.fileKey, key[:len(k.fileKey)]) &&
			(best < 0 || len(e.leaves[best].fileKey) < len(k.fileKey)) {
			best = i
		}
	}

	if best < 0 {
		return leafKey{}, false
	}

	return e.leaves[best], true
}

// sourceLayer puts a map's source values over under, key by key, since maps merge by key at every source. A value that
// isn't a map has none: its source replaces it whole. Keys an env var names resolve against under, which can hold keys
// a profile added, so applying one can fail.
type sourceLayer func(under reflect.Value) (reflect.Value, error)

func (e *typedEntry[T]) decode(cc commandConfig) error {
	dst := reflect.ValueOf(e.dst).Elem()
	supplied := map[string]sourceLayer{}
	for _, k := range e.leaves {
		// A discarded value is parsed into any, then dropped.
		if decode.IsDiscard(k.goType) {
			continue
		}
		if len(k.entries) > 0 {
			layer, err := e.decodeEntries(k, cc, dst)
			if err != nil {
				return fmt.Errorf("%s: %w", k.key, err)
			}

			if layer != nil {
				supplied[k.key] = layer
			}

			continue
		}

		vals, err := e.sources(k, cc)
		if err != nil {
			return fmt.Errorf("%s: %w", k.key, err)
		}

		// A zero that ZeroIsUnset leaves unset drops out, so the value beneath applies; a file's zero drops at Overlay
		// and is named as it is read. Each ignored zero is named in Sources.
		n := 0
		for _, sv := range vals {
			if sv.unset {
				cc.sources.ignore(fieldPath(k.key), sv.source)
				continue
			}

			vals[n] = sv
			n++
		}

		vals = vals[:n]
		if len(vals) == 0 {
			continue
		}

		f := decode.AllocateField(dst, k.goPath)
		for f.Kind() == reflect.Pointer {
			if f.IsNil() {
				f.Set(reflect.New(f.Type().Elem()))
			}

			f = f.Elem()
		}

		if decode.MergesByKey(f.Type(), e.b.opts.Markup) {
			// The struct's own entries first, then sources lowest precedence first, so the highest wins a key.
			slices.Reverse(vals)
			values := make([]reflect.Value, len(vals))
			for i, sv := range vals {
				values[i] = sv.value
			}

			t := f.Type()
			supplied[k.key] = func(under reflect.Value) (reflect.Value, error) {
				return decode.MergeMaps(t, k.zero, append([]reflect.Value{under}, values...)...), nil
			}
			v, err := supplied[k.key](f)
			if err != nil {
				return fmt.Errorf("%s: %w", k.key, err)
			}

			f.Set(v)
			for _, sv := range vals {
				if sv.source.Kind != SourceFile {
					recordMapSources(k.key, sv.value, sv.source, cc.sources)
				}
			}
		} else {
			supplied[k.key] = nil
			f.Set(vals[0].value)
			if vals[0].source.Kind != SourceFile {
				cc.sources.record(fieldPath(k.key), vals[0].source)
			}
		}
	}

	for _, apply := range e.profiles {
		if err := apply(supplied, cc.sources); err != nil {
			return err
		}
	}

	return nil
}

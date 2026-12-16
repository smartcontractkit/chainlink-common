package cli

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/pflag"

	"github.com/smartcontractkit/chainlink-common/x/config/commentparsing"
	"github.com/smartcontractkit/chainlink-common/x/config/internal/decode"
)

// durationType tells time.Duration apart from int64, which shares its Kind.
var durationType = reflect.TypeFor[time.Duration]()

func bindLeafFlag(entry targetEntry, m fieldMeta, doc string) (leafKey, error) {
	zero := decode.FieldZeroIsUnset(m.field, entry.binder().opts.ZeroIsUnset)
	fileType, err := decode.FileValueType(commentparsing.DerefType(m.field.Type), entry.binder().opts.Markup, zero)
	if err != nil {
		return leafKey{}, fmt.Errorf("%s: %s: %w", m.owner, m.field.Name, err)
	}

	flags := entry.command().PersistentFlags()
	leaf := leafKey{
		key:      m.key,
		fileKey:  m.fileKey,
		flagName: strings.ReplaceAll(m.key, "_", "-"),
		goPath:   m.goPath,
		goType:   m.field.Type,
		fileType: fileType,
		field:    m.field,
		required: isRequired(m.field),
		zero:     zero,
	}
	// pflag panics on a redefinition.
	if flags.Lookup(leaf.flagName) != nil {
		return leafKey{}, fmt.Errorf("%s: flag --%s is already defined on %s", m.key, leaf.flagName, entry.command().Name())
	}

	usage := doc
	// Under a pointer section the rule applies only once the section is configured.
	if leaf.required && !m.inOptional {
		usage = strings.TrimSpace(usage + " (required)")
	}

	if envs := entry.envVars(leaf); len(envs) > 0 {
		usage = strings.TrimSpace(usage + " [env " + strings.Join(envs, ", ") + "]")
	}

	f, get := newFlag(leaf.flagName, m.field.Type, m.elem, usage, zero)
	if f != nil {
		flags.AddFlag(f)
		leaf.flag, leaf.value = f, get
		if doc == "" {
			entry.addUndocumented(leaf.key)
		}
	}

	return leaf, nil
}

func fieldDoc(owner reflect.Type, name string) string {
	docs, _ := commentparsing.Lookup(owner)
	return strings.Join(strings.Fields(docs[name].Comment), " ")
}

func isRequired(field reflect.StructField) bool {
	for rule := range strings.SplitSeq(field.Tag.Get("validate"), ",") {
		switch rule {
		case "required":
			return true
		case "dive":
			// The rules after it are a list's or map's elements' (and, between keys and endkeys, a map's keys'), not
			// the field's own: `dive,required` requires every element, not the list.
			return false
		}
	}

	return false
}

// A nil flag means the type has no text form, so the field is config file only. zeroIsUnset leaves an empty text
// unset, before the type's own UnmarshalText, which pkg/config.Duration fails on — never for a pointer, whose
// presence is never unset, so an empty text stays the parse error it is without the option.
func newFlag(name string, t reflect.Type, def reflect.Value, usage string, zeroIsUnset bool) (*pflag.Flag, func() reflect.Value) {
	if t.Kind() == reflect.Pointer {
		zeroIsUnset = false
	}

	t = commentparsing.DerefType(t)
	// A markup may read the type some other way, but a flag's only form is text, which would silently keep its own bytes.
	if decode.UnparsedBytes(t) {
		return nil, nil
	}

	var value pflag.Value
	var get func() reflect.Value
	switch {
	case canText(t):
		v := &textValue{value: reflect.New(t).Elem(), zeroIsUnset: zeroIsUnset}
		if def.IsValid() && def.Type() == t {
			v.value.Set(def)
		}

		value, get = v, func() reflect.Value { return v.value }

	case t.Kind() == reflect.Slice && t.Elem().Kind() != reflect.Pointer && canText(t.Elem()):
		l := &textListValue{list: def}
		value, get = l, func() reflect.Value { return l.list }
	case t.Kind() == reflect.Map && t.Elem().Kind() != reflect.Pointer && canText(t.Key()) && canText(t.Elem()):
		m := &textMapValue{m: reflect.MakeMap(t), def: def, seen: map[any]string{}, zeroIsUnset: zeroIsUnset}
		value, get = m, func() reflect.Value { return m.m }
	default:
		return nil, nil
	}

	f := &pflag.Flag{Name: name, Usage: usage, Value: value, DefValue: value.String()}
	// So --flag alone sets it, as with pflag's own bool flags.
	if t.Kind() == reflect.Bool && !decode.ReadsText(t) {
		f.NoOptDefVal = "true"
	}

	return f, get
}

// Parses into the field's own type, so a named type such as type Port int needs no conversion.
type textValue struct {
	value reflect.Value
	// zeroIsUnset leaves an empty text unset, before the type's own UnmarshalText, which pkg/config.Duration fails on.
	zeroIsUnset bool
}

func (v *textValue) Set(s string) error {
	if v.zeroIsUnset && s == "" && decode.UnsetAsText(v.value.Type()) {
		v.value.SetZero()
		return nil
	}

	p := reflect.New(v.value.Type())
	if err := decode.SetText(p.Elem(), s); err != nil {
		return err
	}

	v.value.Set(p.Elem())
	return nil
}

// Blank when zero, so it doesn't look set; otherwise the type's marshaller, so it parses back and
// pkg/config.SecretString stays redacted.
func (v *textValue) String() string {
	if v.value.IsZero() {
		return ""
	}

	return textOf(v.value)
}

// Named as pflag names its own flags, for consistent --help.
func (v *textValue) Type() string {
	switch t := v.value.Type(); {
	// []byte is set as raw text, such as JSON or PEM, rather than pflag's hex or base64, so the user types a string.
	// Non-byte arrays should already be filtered before this struct is created; the check is for defence in depth.
	case decode.ReadsText(t) || (t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Uint8):
		return "string"
	case t == durationType:
		// pflag's own duration flag reports duration. Without this case it would show int64
		return "duration"
	default:
		return t.Kind().String()
	}
}

// Parsed through a flag, so env vars accept exactly what the flag does. An empty env var counts as unset before this
// runs, and a file's empty text is dropped when the layers merge; zeroIsUnset matters only for a map's entries, whose
// empty texts arrive inside a non-empty value.
func parseText(t reflect.Type, s string, zeroIsUnset bool) (reflect.Value, error) {
	f, get := newFlag("value", t, reflect.Zero(commentparsing.DerefType(t)), "", zeroIsUnset)
	if f == nil {
		return reflect.Value{}, fmt.Errorf("%s has no text form", t)
	}

	if err := f.Value.Set(s); err != nil {
		return reflect.Value{}, err
	}

	return get(), nil
}

// parseMapElem parses one map entry's value as its flag would. With zeroIsUnset, an empty text on a text element is the
// zero, which the merge then drops as any source's zero.
func parseMapElem(t reflect.Type, s string, zeroIsUnset bool) (reflect.Value, error) {
	if zeroIsUnset && s == "" && decode.UnsetAsText(t) {
		return reflect.Zero(t), nil
	}

	return parseText(t, s, false)
}

// Shown for a default that can't be written as text. Angle brackets, unlike fmt's {x}, don't look like a value.
const cannotDisplay = "<cannot display>"

// A type's own marshaller, so the default parses back and secrets stay redacted.
func textOf(v reflect.Value) string {
	if text, ok := decode.MarshalText(v); ok {
		return text
	}

	// By kind, as the flag parses it, rather than through fmt, which would use a String method the flag can't read back.
	switch {
	// Reads text but can't write it, and its kind's form may not parse back.
	case decode.ReadsText(v.Type()):
	case v.Type() == durationType:
		return time.Duration(v.Int()).String()
	case v.CanInt():
		return strconv.FormatInt(v.Int(), 10)
	case v.CanUint():
		return strconv.FormatUint(v.Uint(), 10)
	case v.CanFloat():
		return strconv.FormatFloat(v.Float(), 'g', -1, v.Type().Bits())
	case v.Kind() == reflect.Bool:
		return strconv.FormatBool(v.Bool())
	case v.Kind() == reflect.String:
		return v.String()
	case v.Kind() == reflect.Slice && v.Type().Elem().Kind() == reflect.Uint8:
		return string(v.Bytes())
	}

	return cannotDisplay
}

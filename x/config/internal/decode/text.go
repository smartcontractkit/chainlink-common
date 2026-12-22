package decode

import (
	"encoding"
	"fmt"
	"reflect"
	"strconv"
	"time"
)

// durationType tells time.Duration apart from int64, which shares its Kind.
var durationType = reflect.TypeFor[time.Duration]()

func DerefType(t reflect.Type) reflect.Type {
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	return t
}

// A flag or env var carries only text, as does a document's map key. An interface can't be parsed into, since there's
// no concrete type to make.
func ReadsText(t reflect.Type) bool {
	return t.Kind() != reflect.Interface &&
		(t.Implements(textUnmarshaler) || reflect.PointerTo(t).Implements(textUnmarshaler))
}

var textUnmarshaler = reflect.TypeFor[encoding.TextUnmarshaler]()

// MarshalText names v by the TextMarshaler of its type's, through an addressable copy, so a pointer-receiver one is
// reachable too.
func MarshalText(v reflect.Value) (string, bool) {
	p := reflect.New(v.Type())
	p.Elem().Set(v)
	m, ok := p.Interface().(encoding.TextMarshaler)
	if !ok {
		return "", false
	}

	text, err := m.MarshalText()
	return string(text), err == nil
}

// KeyText names a map key in a config key or source path. Unlike a display text, which shows one placeholder for every
// type that only unmarshals text, it tells such keys apart.
func KeyText(v reflect.Value) string {
	if text, ok := MarshalText(v); ok {
		return text
	}

	switch {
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
	}

	// A type with no kind form, such as a struct that only unmarshals text.
	return fmt.Sprintf("%#v", v.Interface())
}

// rawBytes is the only byte slice that may read text without an UnmarshalText method: SetText keeps the text's own
// bytes, which is what a []byte field is for. A named byte slice means the bytes mean something, such as an address,
// that raw text can't express.
var rawBytes = reflect.TypeFor[[]byte]()

// UnparsedBytes reports whether a flag or env var would silently keep the text's own bytes in t: a named byte slice
// other than []byte itself with no UnmarshalText. A markup may still decode such a type its own way, so this gates
// only the cli's flags.
func UnparsedBytes(t reflect.Type) bool {
	return t != rawBytes && t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Uint8 && !ReadsText(t)
}

// Parsed as a cli flag would be: any Go literal base, and sized, so 256 overflows a uint8. []byte is text (JSON, PEM),
// not a list of numbers.
func SetText(dst reflect.Value, s string) error {
	t := dst.Type()
	switch {
	case ReadsText(t):
		return dst.Addr().Interface().(encoding.TextUnmarshaler).UnmarshalText([]byte(s))
	case t == durationType:
		d, err := time.ParseDuration(s)
		dst.SetInt(int64(d))
		return err
	}

	var err error
	switch t.Kind() {
	case reflect.String:
		dst.SetString(s)
	case reflect.Slice:
		dst.SetBytes([]byte(s))
	case reflect.Bool:
		var b bool
		b, err = strconv.ParseBool(s)
		dst.SetBool(b)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		var n int64
		n, err = strconv.ParseInt(s, 0, t.Bits())
		dst.SetInt(n)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		var n uint64
		n, err = strconv.ParseUint(s, 0, t.Bits())
		dst.SetUint(n)
	case reflect.Float32, reflect.Float64:
		var n float64
		n, err = strconv.ParseFloat(s, t.Bits())
		dst.SetFloat(n)
	default:
		err = fmt.Errorf("%s has no text form", t)
	}

	return err
}

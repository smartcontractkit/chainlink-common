package decode

import (
	"reflect"
)

// FieldZeroIsUnset reports whether ZeroIsUnset applies to field: a pointer's presence is never unset, so it is not
// widened or skipped.
func FieldZeroIsUnset(field reflect.StructField, zeroIsUnset bool) bool {
	return zeroIsUnset && field.Type.Kind() != reflect.Pointer
}

// UnsetAsText reports whether t's zero is empty text, so ZeroIsUnset checks a document's empty string before t's own
// UnmarshalText, which pkg/config.Duration fails on. A string, a time.Duration, and every TextUnmarshaler read text.
func UnsetAsText(t reflect.Type) bool {
	return t.Kind() == reflect.String || t == durationType || ReadsText(t)
}

// UnsetZero reports whether v, a leaf of type t, is the zero ZeroIsUnset treats as unset: 0, 0.0, "" or a text that
// parses to zero, such as "0s". A text type counts as a scalar even when it is a struct, as pkg/config.Duration is;
// other bools, pointers, maps, slices and structs are never unset.
func UnsetZero(t reflect.Type, v reflect.Value) bool {
	if !isZeroable(t) && (t.Kind() == reflect.Pointer || !UnsetAsText(t)) {
		return false
	}

	return v.IsZero()
}

// UnsetSlot reports whether v, the value in a leaf's file slot for a field of type t, is the zero UnsetZero ignores.
// A text leaf's slot was widened to hold the raw text, so a non-empty one parses to be checked, and "0s" counts as
// unset; another leaf's slot holds the value itself.
func UnsetSlot(t reflect.Type, v reflect.Value) bool {
	if t.Kind() == reflect.Pointer || !v.IsValid() {
		return false
	}

	if ReadsText(t) {
		if s := v.String(); s != "" {
			parsed, err := FromText(t, s)
			return err == nil && parsed.IsZero()
		}

		return true
	}

	return UnsetZero(t, v)
}

// UnsetDocumentValue reports whether raw, a document's generic value for a leaf of type t, is the zero UnsetZero
// ignores. A text is parsed, so "0s" counts; a number that the markup reads from text, by a tag such as
// encoding/json's ",string", parses the same way; another scalar compares to zero directly.
func UnsetDocumentValue(t reflect.Type, raw any) bool {
	if t.Kind() == reflect.Pointer {
		return false
	}

	switch v := raw.(type) {
	case string:
		if !UnsetAsText(t) && !isNumber(t) {
			return false
		}

		if v == "" {
			return UnsetAsText(t)
		}

		parsed, err := FromText(t, v)
		return err == nil && parsed.IsZero()
	case int, int64, uint64, float64:
		return isNumber(t) && reflect.ValueOf(v).IsZero()
	}

	return false
}

// FromText parses s into t, as the leaf's flag would, for a leaf whose file slot was widened to string.
func FromText(t reflect.Type, s string) (reflect.Value, error) {
	v := reflect.New(t).Elem()
	if err := SetText(v, s); err != nil {
		return reflect.Value{}, err
	}

	return v, nil
}

func isZeroable(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.String, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return true
	default:
		return false
	}
}

func isNumber(t reflect.Type) bool {
	return t.Kind() != reflect.String && isZeroable(t)
}

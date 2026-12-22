package chainreader

import "fmt"

// RenamedField describes how to rename a field in a decoded (JSON-like) value, and optionally its sub-fields.
type RenamedField struct {
	// The new field name (optional). This does not need to be provided if this field does not need
	// to be renamed.
	NewName string

	// Rename sub-fields. This assumes that the event field value is a struct or a map with string keys.
	SubFieldRenames map[string]RenamedField
}

// MaybeRenameFields applies renames to value in place. value must be a map[string]any, or a
// (possibly nested single-element) []any of map[string]any. When renames is empty, value is not inspected.
func MaybeRenameFields(value any, renames map[string]RenamedField) error {
	// no renames are provided, we don't put any constraint on value
	if len(renames) == 0 {
		return nil
	}

	if m, ok := value.(map[string]any); ok {
		return RenameMapFields(m, renames)
	}

	if s, ok := UnwrapSlice(value); ok {
		for i, elem := range s {
			m, ok := elem.(map[string]any)
			if !ok {
				return fmt.Errorf("sub field renames provided but array element at index %d is not a map: %T", i, elem)
			}
			if err := RenameMapFields(m, renames); err != nil {
				return err
			}
		}
		return nil
	}

	return fmt.Errorf("sub field renames provided but value is not a map or slice of maps: %T", value)
}

// RenameMapFields applies renames to data in place, recursing into SubFieldRenames.
// It returns an error if a field named in renames is missing from data.
func RenameMapFields(data map[string]any, renames map[string]RenamedField) error {
	for origName, rename := range renames {
		subValue, ok := data[origName]
		if !ok {
			return fmt.Errorf("no such field: %s", origName)
		}

		// it's possible we don't want to rename this field, but only want the sub fields to be renamed.
		if rename.NewName != "" && rename.NewName != origName {
			data[rename.NewName] = subValue
			delete(data, origName)
		}

		if err := MaybeRenameFields(subValue, rename.SubFieldRenames); err != nil {
			return fmt.Errorf("sub field renames failed for field %s: %w", origName, err)
		}
	}
	return nil
}

// UnwrapSlice returns value as a []any, unwrapping any directly nested single-element slices.
func UnwrapSlice(value any) ([]any, bool) {
	s, ok := value.([]any)
	if !ok {
		return nil, false
	}
	for len(s) == 1 {
		inner, ok := s[0].([]any)
		if !ok {
			break
		}
		s = inner
	}
	return s, true
}

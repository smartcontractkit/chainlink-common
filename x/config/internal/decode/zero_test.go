package decode

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/smartcontractkit/chainlink-common/pkg/config"
)

type stubMarkup struct{}

func (stubMarkup) Extensions() []string                { return nil }
func (stubMarkup) Unmarshal(string, []byte, any) error { return nil }
func (stubMarkup) Marshal(any) ([]byte, error)         { return nil, nil }
func (stubMarkup) Key(reflect.StructField) (string, bool, error) {
	return "", true, nil
}

func (stubMarkup) RenameTag(f reflect.StructField) reflect.StructTag { return f.Tag }
func (stubMarkup) MatchesKey(string, string) bool                    { return false }
func (stubMarkup) IsLeaf(reflect.Type) bool                          { return false }

// version unmarshals text so UnsetZero treats it as a scalar, though it is a struct of two fields.
type version struct {
	Major, Minor int
}

func (v *version) UnmarshalText(b []byte) error {
	_, err := fmt.Sscanf(string(b), "%d.%d", &v.Major, &v.Minor)
	return err
}

// okText unmarshals text and reads an empty one, so it needs no widening to see "" first.
type okText int

func (t *okText) UnmarshalText(b []byte) error {
	*t = 7
	return nil
}

// wholeMap unmarshals text into a whole map, whose entries are its own, not config keys.
type wholeMap map[string]int

func (m *wholeMap) UnmarshalText(b []byte) error {
	*m = wholeMap{"text": len(b)}
	return nil
}

type hidden struct {
	Count int
	mu    string
}

func TestFieldZeroIsUnset(t *testing.T) {
	field := reflect.StructField{Name: "V", Type: reflect.TypeFor[int]()}
	assert.True(t, FieldZeroIsUnset(field, true))
	assert.False(t, FieldZeroIsUnset(field, false))
	assert.False(t, FieldZeroIsUnset(reflect.StructField{Name: "V", Type: reflect.PointerTo(field.Type)}, true))
}

func TestUnsetAsText(t *testing.T) {
	assert.True(t, UnsetAsText(reflect.TypeFor[string]()))
	assert.True(t, UnsetAsText(reflect.TypeFor[time.Duration]()))
	assert.False(t, UnsetAsText(reflect.TypeFor[int]()))
	assert.False(t, UnsetAsText(reflect.TypeFor[bool]()))
}

func TestUnsetZero(t *testing.T) {
	port := reflect.TypeFor[int]()
	assert.True(t, UnsetZero(port, reflect.ValueOf(0)))
	assert.False(t, UnsetZero(port, reflect.ValueOf(1)))
	assert.True(t, UnsetZero(reflect.TypeFor[string](), reflect.ValueOf("")))
	assert.True(t, UnsetZero(reflect.TypeFor[time.Duration](), reflect.ValueOf(time.Duration(0))))
	assert.True(t, UnsetZero(reflect.TypeFor[config.Duration](), reflect.ValueOf(config.Duration{})))
	assert.False(t, UnsetZero(reflect.TypeFor[bool](), reflect.ValueOf(false)))
	assert.False(t, UnsetZero(reflect.PointerTo(port), reflect.ValueOf(0)))
	assert.False(t, UnsetZero(reflect.TypeFor[[]int](), reflect.ValueOf([]int{})))
	assert.False(t, UnsetZero(reflect.TypeFor[map[string]int](), reflect.ValueOf(map[string]int{})))
	assert.False(t, UnsetZero(reflect.TypeFor[struct{ I int }](), reflect.ValueOf(struct{ I int }{})))
}

func TestFromText(t *testing.T) {
	v, err := FromText(reflect.TypeFor[time.Duration](), "5s")
	require.NoError(t, err)
	assert.Equal(t, 5*time.Second, v.Interface())

	_, err = FromText(reflect.TypeFor[time.Duration](), "junk")
	assert.ErrorContains(t, err, `time: invalid duration "junk"`)
}

func TestUnsetSlot(t *testing.T) {
	port := reflect.TypeFor[int]()
	assert.True(t, UnsetSlot(port, reflect.ValueOf(0)))
	assert.False(t, UnsetSlot(port, reflect.ValueOf(1)))
	assert.True(t, UnsetSlot(reflect.TypeFor[string](), reflect.ValueOf("")))
	assert.True(t, UnsetSlot(reflect.TypeFor[config.Duration](), reflect.ValueOf("0s")))
	assert.False(t, UnsetSlot(reflect.TypeFor[config.Duration](), reflect.ValueOf("5s")))
	// A time.Duration's slot holds the value, not the raw text, so only its zero is unset.
	assert.True(t, UnsetSlot(reflect.TypeFor[time.Duration](), reflect.ValueOf(time.Duration(0))))
	assert.False(t, UnsetSlot(reflect.TypeFor[time.Duration](), reflect.ValueOf(5*time.Second)))
	assert.False(t, UnsetSlot(reflect.TypeFor[bool](), reflect.ValueOf(false)))
	assert.False(t, UnsetSlot(reflect.PointerTo(port), reflect.ValueOf(0)))
	assert.False(t, UnsetSlot(port, reflect.Value{}))
}

func TestUnsetDocumentValue(t *testing.T) {
	duration, port := reflect.TypeFor[time.Duration](), reflect.TypeFor[int]()
	assert.True(t, UnsetDocumentValue(duration, ""))
	assert.True(t, UnsetDocumentValue(duration, "0s"))
	assert.False(t, UnsetDocumentValue(duration, "5s"))
	assert.False(t, UnsetDocumentValue(duration, "junk"))
	assert.False(t, UnsetDocumentValue(port, ""))
	// The markup may read a number from text, by a tag such as encoding/json's ",string".
	assert.True(t, UnsetDocumentValue(port, "0"))
	assert.False(t, UnsetDocumentValue(port, "1"))
	assert.False(t, UnsetDocumentValue(port, "junk"))
	assert.True(t, UnsetDocumentValue(port, int64(0)))
	assert.False(t, UnsetDocumentValue(port, int64(1)))
	assert.True(t, UnsetDocumentValue(port, uint64(0)))
	assert.True(t, UnsetDocumentValue(port, float64(0)))
	assert.False(t, UnsetDocumentValue(reflect.TypeFor[bool](), false))
	assert.False(t, UnsetDocumentValue(reflect.TypeFor[bool](), "false"))
	assert.False(t, UnsetDocumentValue(reflect.PointerTo(port), int64(0)))
	assert.False(t, UnsetDocumentValue(reflect.PointerTo(port), "0"))
}

func TestFileValueTypeWidensText(t *testing.T) {
	t.Run("a leaf", func(t *testing.T) {
		widened, err := FileValueType(reflect.TypeFor[config.Duration](), stubMarkup{}, true)
		require.NoError(t, err)
		assert.Equal(t, reflect.TypeFor[string](), widened)

		typed, err := FileValueType(reflect.TypeFor[config.Duration](), stubMarkup{}, false)
		require.NoError(t, err)
		assert.Equal(t, reflect.TypeFor[config.Duration](), typed)
	})

	// A time.Duration takes a TOML number, which a string slot would refuse.
	t.Run("not a time.Duration", func(t *testing.T) {
		typed, err := FileValueType(reflect.TypeFor[time.Duration](), stubMarkup{}, true)
		require.NoError(t, err)
		assert.Equal(t, reflect.TypeFor[time.Duration](), typed)
	})

	// A type that reads an empty text decodes as the markup says, like one that reads it another way.
	t.Run("not a type whose UnmarshalText reads an empty text", func(t *testing.T) {
		typed, err := FileValueType(reflect.TypeFor[okText](), stubMarkup{}, true)
		require.NoError(t, err)
		assert.Equal(t, reflect.TypeFor[okText](), typed)
	})

	t.Run("a field of a struct, unless a pointer", func(t *testing.T) {
		type holds struct {
			D      config.Duration
			Stable *config.Duration
		}

		widened, err := FileValueType(reflect.TypeFor[holds](), stubMarkup{}, true)
		require.NoError(t, err)
		assert.Equal(t, "struct { D string; Stable *config.Duration }", widened.String())
	})

	t.Run("not a map's values", func(t *testing.T) {
		typed, err := FileValueType(reflect.TypeFor[map[uint32]config.Duration](), stubMarkup{}, true)
		require.NoError(t, err)
		assert.Equal(t, "map[string]config.Duration", typed.String())
	})

	bad := reflect.TypeFor[map[chan int]int]()
	_, err := FileValueType(bad, stubMarkup{}, true)
	assert.ErrorContains(t, err, "keys that hold a pointer")
}

func TestFromFileZeroIsUnset(t *testing.T) {
	duration := reflect.TypeFor[config.Duration]()

	t.Run("a widened text", func(t *testing.T) {
		val, unset, err := FromFile(duration, reflect.ValueOf(""), true)
		require.NoError(t, err)
		assert.True(t, unset)
		assert.Equal(t, config.Duration{}, val.Interface())

		d, _ := config.NewDuration(time.Second)
		val, unset, err = FromFile(duration, reflect.ValueOf("1s"), true)
		require.NoError(t, err)
		assert.False(t, unset)
		assert.Equal(t, d, val.Interface())

		_, unset, err = FromFile(duration, reflect.ValueOf("0s"), true)
		require.NoError(t, err)
		assert.True(t, unset)

		_, _, err = FromFile(duration, reflect.ValueOf("junk"), true)
		assert.ErrorContains(t, err, `time: invalid duration "junk"`)
	})

	t.Run("a list's elements get no zero handling", func(t *testing.T) {
		slot := reflect.ValueOf([]map[string]int{{"a": 0}, {"b": 1}})
		val, _, err := FromFile(reflect.TypeFor[[]map[string]int](), slot, true)
		require.NoError(t, err)
		assert.Equal(t, []map[string]int{{"a": 0}, {"b": 1}}, val.Interface())
	})

	t.Run("a pointer's contents get no zero handling", func(t *testing.T) {
		type entry struct {
			Values map[string]int
		}

		slot := reflect.ValueOf(&entry{Values: map[string]int{"x": 0, "y": 1}})
		val, _, err := FromFile(reflect.TypeFor[*entry](), slot, true)
		require.NoError(t, err)
		assert.Equal(t, map[string]int{"x": 0, "y": 1}, val.Elem().Field(0).Interface())
	})

	t.Run("a text scalar is whole, even one a map backs", func(t *testing.T) {
		slot := reflect.ValueOf(map[string]wholeMap{"a": {"zero": 0, "one": 1}})
		val, _, err := FromFile(reflect.TypeFor[map[string]wholeMap](), slot, true)
		require.NoError(t, err)
		assert.Equal(t, map[string]wholeMap{"a": {"zero": 0, "one": 1}}, val.Interface())
	})

	t.Run("a map's zero values leave the key out", func(t *testing.T) {
		d, _ := config.NewDuration(time.Second)
		slot := reflect.ValueOf(map[string]config.Duration{"a": d, "b": {}, "c": {}})
		val, _, err := FromFile(reflect.TypeFor[map[string]config.Duration](), slot, true)
		require.NoError(t, err)
		assert.Equal(t, map[string]config.Duration{"a": d}, val.Interface())
	})

	t.Run("a map's nil pointer value stays nil", func(t *testing.T) {
		slot := reflect.ValueOf(map[string]*int{"a": nil})
		val, _, err := FromFile(reflect.TypeFor[map[string]*int](), slot, true)
		require.NoError(t, err)
		entry := val.MapIndex(reflect.ValueOf("a"))
		require.True(t, entry.IsValid())
		assert.Nil(t, entry.Interface())
	})

	t.Run("a struct's zero fields keep the zero they were made with", func(t *testing.T) {
		slot := reflect.ValueOf(struct{ A, B string }{A: "0s"})
		val, _, err := FromFile(reflect.TypeFor[struct{ A, B config.Duration }](), slot, true)
		require.NoError(t, err)
		assert.Equal(t, struct{ A, B config.Duration }{}, val.Interface())
	})
}

func TestMergeMapsZeroIsUnset(t *testing.T) {
	d1, _ := config.NewDuration(time.Second)

	t.Run("a scalar zero keeps the value beneath", func(t *testing.T) {
		over := reflect.ValueOf(map[string]int{"a": 0, "b": 2})
		under := reflect.ValueOf(map[string]int{"a": 1, "b": 1, "c": 3})
		assert.Equal(t, map[string]int{"a": 1, "b": 2, "c": 3},
			MergeMaps(reflect.TypeFor[map[string]int](), true, under, over).Interface())
		// A zero over an empty map leaves the key out, so whatever is beneath the merge applies.
		empty := reflect.ValueOf(map[string]int{})
		assert.Equal(t, map[string]int{"b": 2},
			MergeMaps(reflect.TypeFor[map[string]int](), true, empty, over).Interface())
		// The value beneath is its own, so its zeros are kept whether or not a source touches the key.
		baseline := reflect.ValueOf(map[string]int{"a": 0, "b": 1})
		over = reflect.ValueOf(map[string]int{"b": 0, "c": 2})
		assert.Equal(t, map[string]int{"a": 0, "b": 1, "c": 2},
			MergeMaps(reflect.TypeFor[map[string]int](), true, baseline, over).Interface())
	})

	t.Run("a text scalar replaces whole, field by field is for entries", func(t *testing.T) {
		under := reflect.ValueOf(map[string]version{"a": {Major: 1, Minor: 9}})
		over := reflect.ValueOf(map[string]version{"a": {Major: 2}})
		assert.Equal(t, map[string]version{"a": {Major: 2}},
			MergeMaps(reflect.TypeFor[map[string]version](), true, under, over).Interface())
	})

	t.Run("an entry's unexported field is skipped", func(t *testing.T) {
		under := reflect.ValueOf(map[string]hidden{"a": {Count: 1, mu: "keep"}})
		over := reflect.ValueOf(map[string]hidden{"a": {Count: 0, mu: "over"}})
		assert.Equal(t, map[string]hidden{"a": {Count: 1, mu: "over"}},
			MergeMaps(reflect.TypeFor[map[string]hidden](), true, under, over).Interface())
	})

	t.Run("a text scalar replaces whole, even one a map backs", func(t *testing.T) {
		under := reflect.ValueOf(map[string]wholeMap{"a": {"default": 1}})
		over := reflect.ValueOf(map[string]wholeMap{"a": {"text": 2}})
		assert.Equal(t, map[string]wholeMap{"a": {"text": 2}},
			MergeMaps(reflect.TypeFor[map[string]wholeMap](), true, under, over).Interface())
	})

	t.Run("an entry's struct merges field by field", func(t *testing.T) {
		type chain struct {
			RPC    string
			Count  int
			Inner  map[string]int
			Nested struct{ D config.Duration }
		}

		under := reflect.ValueOf(map[string]chain{"a": {
			RPC: "under", Count: 1, Inner: map[string]int{"x": 1},
			Nested: struct{ D config.Duration }{D: d1},
		}})
		over := reflect.ValueOf(map[string]chain{"a": {
			Count: 0, Inner: map[string]int{"x": 0, "y": 2},
			Nested: struct{ D config.Duration }{},
		}})
		assert.Equal(t, map[string]chain{"a": {
			RPC: "under", Count: 1, Inner: map[string]int{"x": 1, "y": 2},
			Nested: struct{ D config.Duration }{D: d1},
		}}, MergeMaps(reflect.TypeFor[map[string]chain](), true, under, over).Interface())
	})

	t.Run("a map of maps merges entry by entry", func(t *testing.T) {
		under := reflect.ValueOf(map[string]map[string]int{"a": {"x": 1}})
		over := reflect.ValueOf(map[string]map[string]int{"a": {"x": 0, "y": 2}})
		assert.Equal(t, map[string]map[string]int{"a": {"x": 1, "y": 2}},
			MergeMaps(reflect.TypeFor[map[string]map[string]int](), true, under, over).Interface())
	})
}

func TestOverlayZeroIsUnset(t *testing.T) {
	field := reflect.StructField{Name: "Count", Type: reflect.TypeFor[int]()}
	var keys KeyNode
	require.NoError(t, keys.Add([]string{"Count"}, reflect.TypeFor[int](), field, stubMarkup{}))

	set := func(count int) reflect.Value {
		v := reflect.New(keys.FileValuesType(stubMarkup{})).Elem()
		if count >= 0 {
			c := count
			v.Field(0).Set(reflect.ValueOf(&c))
		}

		return v
	}

	dst := set(5)
	keys.Overlay(dst, set(0), stubMarkup{}, true)
	assert.Equal(t, 5, *dst.Field(0).Interface().(*int))

	dst = set(5)
	keys.Overlay(dst, set(0), stubMarkup{}, false)
	assert.Equal(t, 0, *dst.Field(0).Interface().(*int))

	dst = set(0)
	keys.Overlay(dst, set(7), stubMarkup{}, true)
	assert.Equal(t, 7, *dst.Field(0).Interface().(*int))

	empty := set(-1)
	keys.Overlay(empty, set(0), stubMarkup{}, true)
	assert.Nil(t, empty.Field(0).Interface())

	empty = set(-1)
	keys.Overlay(empty, set(0), stubMarkup{}, false)
	assert.NotNil(t, empty.Field(0).Interface())
}

func TestOverlayZeroIsUnsetMergesMaps(t *testing.T) {
	field := reflect.StructField{Name: "M", Type: reflect.TypeFor[map[string]config.Duration]()}
	var keys KeyNode
	require.NoError(t, keys.Add([]string{"M"}, field.Type, field, stubMarkup{}))

	set := func(d config.Duration, ok bool) reflect.Value {
		v := reflect.New(keys.FileValuesType(stubMarkup{})).Elem()
		if ok {
			m := map[string]config.Duration{"a": d}
			v.Field(0).Set(reflect.ValueOf(&m))
		}

		return v
	}

	d5, _ := config.NewDuration(5 * time.Second)
	dst := set(d5, true)
	keys.Overlay(dst, set(config.Duration{}, true), stubMarkup{}, true)
	assert.Equal(t, d5, dst.Field(0).Elem().MapIndex(reflect.ValueOf("a")).Interface())
}

func TestOverlayZeroIsUnsetReachesThroughSections(t *testing.T) {
	leaf := reflect.StructField{Name: "Count", Type: reflect.TypeFor[int]()}
	var keys KeyNode
	require.NoError(t, keys.Add([]string{"Section", "Count"}, leaf.Type, leaf, stubMarkup{}))

	build := func(count int) reflect.Value {
		v := reflect.New(keys.FileValuesType(stubMarkup{})).Elem()
		if count >= 0 {
			section := reflect.New(v.Field(0).Type().Elem()).Elem()
			c := count
			section.Field(0).Set(reflect.ValueOf(&c))
			v.Field(0).Set(section.Addr())
		}

		return v
	}

	dst := build(5)
	keys.Overlay(dst, build(0), stubMarkup{}, true)
	assert.Equal(t, 5, *dst.Field(0).Elem().Field(0).Interface().(*int))

	dst = build(5)
	keys.Overlay(dst, build(0), stubMarkup{}, false)
	assert.Equal(t, 0, *dst.Field(0).Elem().Field(0).Interface().(*int))

	// A section the lower layers don't hold yet is still not copied wholesale, or its zero would win.
	dst = build(-1)
	keys.Overlay(dst, build(0), stubMarkup{}, true)
	assert.True(t, dst.Field(0).IsNil() || dst.Field(0).Elem().Field(0).IsNil())

	dst = build(-1)
	keys.Overlay(dst, build(0), stubMarkup{}, false)
	assert.NotNil(t, dst.Field(0).Elem().Field(0).Interface())
}

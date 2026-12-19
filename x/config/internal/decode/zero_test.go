package decode

import (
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
	assert.True(t, UnsetSlot(reflect.TypeFor[time.Duration](), reflect.ValueOf("0s")))
	assert.False(t, UnsetSlot(reflect.TypeFor[time.Duration](), reflect.ValueOf("5s")))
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
	assert.True(t, UnsetDocumentValue(port, int64(0)))
	assert.False(t, UnsetDocumentValue(port, int64(1)))
	assert.True(t, UnsetDocumentValue(port, uint64(0)))
	assert.True(t, UnsetDocumentValue(port, float64(0)))
	assert.False(t, UnsetDocumentValue(reflect.TypeFor[bool](), false))
	assert.False(t, UnsetDocumentValue(reflect.PointerTo(port), int64(0)))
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

	t.Run("a field of a struct, unless a pointer", func(t *testing.T) {
		type holds struct {
			D      config.Duration
			Stable *config.Duration
		}

		widened, err := FileValueType(reflect.TypeFor[holds](), stubMarkup{}, true)
		require.NoError(t, err)
		assert.Equal(t, "struct { D string; Stable *config.Duration }", widened.String())
	})

	t.Run("a map's values", func(t *testing.T) {
		widened, err := FileValueType(reflect.TypeFor[map[uint32]config.Duration](), stubMarkup{}, true)
		require.NoError(t, err)
		assert.Equal(t, reflect.TypeFor[map[string]string](), widened)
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

	t.Run("a list's empty text errors, as a flag's element does", func(t *testing.T) {
		slot := reflect.ValueOf([]string{"1s", ""})
		_, _, err := FromFile(reflect.TypeFor[[]config.Duration](), slot, true)
		assert.ErrorContains(t, err, `element 1: time: invalid duration ""`)

		_, _, err = FromFile(reflect.TypeFor[[]config.Duration](), reflect.ValueOf([]string{"junk"}), true)
		assert.ErrorContains(t, err, `time: invalid duration "junk"`)

		d, _ := config.NewDuration(time.Second)
		val, _, err := FromFile(reflect.TypeFor[[]config.Duration](), reflect.ValueOf([]string{"0s", "1s"}), true)
		require.NoError(t, err)
		assert.Equal(t, []config.Duration{{}, d}, val.Interface())

		val, _, err = FromFile(reflect.TypeFor[[]string](), reflect.ValueOf([]string{""}), true)
		require.NoError(t, err)
		assert.Equal(t, []string{""}, val.Interface())
	})

	t.Run("a map's zero values leave the key out", func(t *testing.T) {
		slot := reflect.ValueOf(map[string]string{"a": "1s", "b": "0s", "c": ""})
		val, _, err := FromFile(reflect.TypeFor[map[string]config.Duration](), slot, true)
		require.NoError(t, err)
		d, _ := config.NewDuration(time.Second)
		assert.Equal(t, map[string]config.Duration{"a": d}, val.Interface())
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
		assert.Equal(t, map[string]int{"b": 2},
			MergeMaps(reflect.TypeFor[map[string]int](), true, over).Interface())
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
}

package markup_test

import (
	"errors"
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/smartcontractkit/chainlink-common/x/config/markup"
	"github.com/smartcontractkit/chainlink-common/x/config/markup/markuptests"
	"github.com/smartcontractkit/chainlink-common/x/config/markup/tomlmarkup"
	"github.com/smartcontractkit/chainlink-common/x/config/markup/yamlmarkup"
)

func newMulti(t *testing.T, langs ...markup.Markup) markup.Markup {
	t.Helper()
	m, err := markup.NewMulti(langs...)
	require.NoError(t, err)
	return m
}

func TestMultiMarkup(t *testing.T) {
	markuptests.Run(t, newMulti(t, tomlmarkup.New(), yamlmarkup.New()))
}

func TestNewMulti(t *testing.T) {
	_, err := markup.NewMulti()
	require.EqualError(t, err, "a multi markup needs at least one markup language")

	_, err = markup.NewMulti(tomlmarkup.New(), nil)
	require.EqualError(t, err, "a multi markup needs at least one markup language")
}

func TestMultiExtensions(t *testing.T) {
	assert.Equal(t, []string{"toml", "yaml", "yml", "json"},
		newMulti(t, tomlmarkup.New(), yamlmarkup.New()).Extensions())
	assert.Equal(t, []string{"yaml", "yml", "json", "toml"},
		newMulti(t, yamlmarkup.New(), tomlmarkup.New()).Extensions())
	assert.Equal(t, []string{"toml"}, newMulti(t, tomlmarkup.New(), tomlmarkup.New()).Extensions())
}

func TestMultiMarshal(t *testing.T) {
	data, err := newMulti(t, tomlmarkup.New(), yamlmarkup.New()).Marshal(struct{ Port int }{Port: 1})
	require.NoError(t, err)
	assert.Equal(t, "Port = 1\n", string(data))
}

func TestMultiUnmarshal(t *testing.T) {
	var c struct{ Port int }
	require.NoError(t, newMulti(t, tomlmarkup.New(), yamlmarkup.New()).Unmarshal("", []byte("Port: 1\n"), &c))
	assert.Equal(t, 1, c.Port)

	c.Port = 0
	require.NoError(t, newMulti(t, yamlmarkup.New(), tomlmarkup.New()).Unmarshal("", []byte("Port = 1\n"), &c))
	assert.Equal(t, 1, c.Port)
}

func TestMultiUnmarshalExtension(t *testing.T) {
	multi := newMulti(t, tomlmarkup.New(), yamlmarkup.New())

	var c struct{ Port int }
	require.NoError(t, multi.Unmarshal("toml", []byte("Port = 1\n"), &c))
	assert.Equal(t, 1, c.Port)
	require.Error(t, multi.Unmarshal("toml", []byte("Port: 1\n"), &c))

	require.NoError(t, multi.Unmarshal("json", []byte(`{"Port": 2}`), &c))
	assert.Equal(t, 2, c.Port)

	err := multi.Unmarshal("", []byte("bad"), &c)
	require.ErrorContains(t, err, "toml:")
	require.ErrorContains(t, err, "yaml:")
}

func TestMultiKey(t *testing.T) {
	multi := newMulti(t, tomlmarkup.New(), yamlmarkup.New())

	field := func(v any, name string) reflect.StructField {
		f, ok := reflect.TypeOf(v).FieldByName(name)
		require.True(t, ok)
		return f
	}

	t.Run("names agree after normalizing", func(t *testing.T) {
		type config struct {
			ListenPort int `toml:"listen_port" json:"listen-port"`
		}

		key, read, err := multi.Key(field(config{}, "ListenPort"))
		require.NoError(t, err)
		assert.True(t, read)
		assert.Equal(t, "listen_port", key)
	})

	t.Run("different env var names", func(t *testing.T) {
		type config struct {
			Port int `toml:"listen_port" json:"port"`
		}

		_, _, err := multi.Key(field(config{}, "Port"))
		require.EqualError(t, err, "Port: toml and yaml name it differently as an env var")
	})

	t.Run("different flag names", func(t *testing.T) {
		type config struct {
			Port int `toml:"a.b" json:"a-b"`
		}

		_, _, err := multi.Key(field(config{}, "Port"))
		require.EqualError(t, err, "Port: toml and yaml name it differently as a flag")
	})

	t.Run("read differs", func(t *testing.T) {
		type config struct {
			Port int `toml:"-" json:"port"`
		}

		_, _, err := multi.Key(field(config{}, "Port"))
		require.EqualError(t, err, "Port: toml and yaml disagree on whether the field can be set")
	})

	t.Run("leaf differs", func(t *testing.T) {
		type config struct {
			Port readsJSON
		}

		f := field(config{}, "Port")
		_, _, err := multi.Key(f)
		require.EqualError(t, err, "Port: toml and yaml disagree on whether the field is read whole")
		assert.False(t, multi.IsLeaf(f.Type))
	})

	t.Run("leaf agrees", func(t *testing.T) {
		type config struct {
			Port readsText
		}

		assert.True(t, multi.IsLeaf(field(config{}, "Port").Type))
	})
}

func TestMultiRenameTag(t *testing.T) {
	type config struct {
		Value int `toml:"listen_port" json:"listen-port,string"`
	}

	f, ok := reflect.TypeFor[config]().FieldByName("Value")
	require.True(t, ok)
	assert.Equal(t, reflect.StructTag(`toml:"listen_port" json:"listen-port,string"`),
		newMulti(t, tomlmarkup.New(), yamlmarkup.New()).RenameTag(f))
}

func TestMultiDecodeIdiomaticKeys(t *testing.T) {
	type config struct {
		ListenPort int `toml:"listen_port" json:"listen-port"`
	}

	multi := newMulti(t, tomlmarkup.New(), yamlmarkup.New())

	var c config
	require.NoError(t, markup.Decode(multi, "yaml", []byte("listen-port: 1\n"), &c))
	assert.Equal(t, 1, c.ListenPort)

	require.NoError(t, markup.Decode(multi, "toml", []byte("listen_port = 2\n"), &c))
	assert.Equal(t, 2, c.ListenPort)
}

func TestMultiUnmarshalIsolatesFailedAttempts(t *testing.T) {
	got := struct{ Value string }{Value: "default"}
	require.NoError(t, newMulti(t, partialMarkup{}, goodMarkup{}).Unmarshal("", nil, &got))
	assert.Equal(t, "default", got.Value)
}

type readsJSON struct{}

func (readsJSON) UnmarshalJSON([]byte) error { return nil }

type partialMarkup struct{ markup.Markup }

func (partialMarkup) Extensions() []string { return []string{"partial"} }

func (partialMarkup) Unmarshal(_ string, _ []byte, v any) error {
	v.(*struct{ Value string }).Value = "leaked"
	return errors.New("partial")
}

type goodMarkup struct{ markup.Markup }

func (goodMarkup) Extensions() []string { return []string{"good"} }

func (goodMarkup) Unmarshal(string, []byte, any) error { return nil }

type readsText struct{}

func (readsText) UnmarshalText([]byte) error { return nil }

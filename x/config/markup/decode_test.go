package markup_test

import (
	"encoding/hex"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/smartcontractkit/chainlink-common/pkg/config"

	"github.com/smartcontractkit/chainlink-common/x/config/markup"
	"github.com/smartcontractkit/chainlink-common/x/config/markup/tomlmarkup"
	"github.com/smartcontractkit/chainlink-common/x/config/markup/yamlmarkup"
)

type decodeConfig struct {
	LogLevel string `validate:"required"`
	Port     uint16 `toml:"listen-port" json:"listen-port"`
	Chains   map[uint32]string
	Optional *struct{ Name string }
}

type requiredConfig struct {
	Set  string
	Port uint16 `toml:"listen-port" json:"listen-port" validate:"required"`
}

type validatedSection struct{ OK bool }

func (v validatedSection) ValidateConfig() error {
	if !v.OK {
		return errors.New("section is not ok")
	}

	return nil
}

type validatedChains map[uint32]validatedSection

func (validatedChains) ValidateConfig() error { return errors.New("chains are not ok") }

type validatedConfig struct {
	Section validatedSection `toml:"my-section"`
	Chains  validatedChains
}

type validatedRoot struct{ Name string }

func (validatedRoot) ValidateConfig() error { return errors.New("root is not ok") }

type validatedTagged struct {
	Port uint16 `toml:"listen-port" validate:"gt=100"`
}

func (validatedTagged) ValidateConfig() error { return errors.New("should not be called") }

type hexKey uint32

func (h hexKey) MarshalText() ([]byte, error) { return []byte(strconv.FormatUint(uint64(h), 16)), nil }

func TestDecode(t *testing.T) {
	for _, tc := range []struct {
		name string
		lang markup.Markup
		doc  string
	}{
		{"toml", tomlmarkup.New(), "LogLevel = \"info\"\n[Chains]\n16 = \"a\"\n"},
		{"yaml", yamlmarkup.New(), "LogLevel: info\nChains:\n  16: a\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &decodeConfig{LogLevel: "debug", Port: 9, Chains: map[uint32]string{2: "b"}}
			require.NoError(t, markup.Decode(tc.lang, "", []byte(tc.doc), c))
			assert.Equal(t, "info", c.LogLevel)
			assert.Equal(t, uint16(9), c.Port)
			assert.Equal(t, map[uint32]string{2: "b", 16: "a"}, c.Chains)
			assert.Nil(t, c.Optional)
		})
	}
}

func TestDecodeErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		lang markup.Markup
		doc  string
	}{
		{"toml", tomlmarkup.New(), "Typo = 1\n"},
		{"yaml", yamlmarkup.New(), "Typo: 1\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := markup.Decode(tc.lang, "", []byte(tc.doc), &decodeConfig{})
			require.ErrorContains(t, err, "Typo")
		})
	}

	err := markup.Decode(tomlmarkup.New(), "", []byte("[Chains]\n16 = \"a\"\n0x10 = \"b\"\n"), &decodeConfig{LogLevel: "info"})
	require.EqualError(t, err, `Chains: keys "0x10" and "16" are both 16`)

	t.Run("required", func(t *testing.T) {
		for _, tc := range []struct {
			lang markup.Markup
			doc  string
		}{
			{tomlmarkup.New(), "Set = \"x\"\n"},
			{yamlmarkup.New(), "Set: x\n"},
		} {
			var c requiredConfig

			err := markup.Decode(tc.lang, "", []byte(tc.doc), &c)
			require.EqualError(t, err, "listen-port failed on the 'required' tag")
		}
	})

	t.Run("target", func(t *testing.T) {
		lang := tomlmarkup.New()
		require.EqualError(t, markup.Decode(lang, "", nil, decodeConfig{}), "target must be a non-nil pointer to struct")
		assert.ErrorIs(t, markup.Decode(nil, "", nil, &decodeConfig{}), markup.Err)
	})

	t.Run("named byte slices", func(t *testing.T) {
		err := markup.Decode(tomlmarkup.New(), "", []byte("Addr = '0xabcd'\n"), &rawBytesConfig{})
		require.ErrorContains(t, err, "rawAddress")

		var c rawBytesConfig
		require.NoError(t, markup.Decode(yamlmarkup.New(), "yaml", []byte("Addr: [171, 205]\n"), &c))
		assert.Equal(t, rawAddress{0xab, 0xcd}, c.Addr)

		var h textBytesConfig
		require.NoError(t, markup.Decode(tomlmarkup.New(), "", []byte("Addr = 'abcd'\n"), &h))
		assert.Equal(t, textAddress{0xab, 0xcd}, h.Addr)
	})

	t.Run("validated", func(t *testing.T) {
		var c validatedConfig
		err := markup.Decode(tomlmarkup.New(), "", []byte("[my-section]\nOK = true\n[Chains]\n16 = {}\n"), &c)
		require.EqualError(t, err, "Chains: chains are not ok\nChains.16: section is not ok")

		err = markup.Decode(tomlmarkup.New(), "", nil, &validatedRoot{})
		require.EqualError(t, err, "root is not ok")

		// The tags are checked first, so a value failing one is never read by ValidateConfig.
		err = markup.Decode(tomlmarkup.New(), "", []byte("listen-port = 1\n"), &validatedTagged{})
		require.EqualError(t, err, "listen-port failed on the 'gt=100' tag")

		t.Run("an anonymous field once, through its parent", func(t *testing.T) {
			type embedsValidated struct {
				validatedSection
			}

			var c embedsValidated
			require.NoError(t, markup.Decode(tomlmarkup.New(), "", []byte("OK = true\n"), &c))

			err := markup.Decode(tomlmarkup.New(), "", []byte("OK = false\n"), &c)
			require.EqualError(t, err, "section is not ok")
		})

		t.Run("a map key by its own text", func(t *testing.T) {
			type holdsHexKeys struct {
				Chains map[hexKey]validatedSection
			}

			var c holdsHexKeys
			err := markup.Decode(tomlmarkup.New(), "", []byte("[Chains]\n16 = {OK = false}\n"), &c)
			require.EqualError(t, err, "Chains.10: section is not ok")
		})
	})
}

type rawAddress []byte

type rawBytesConfig struct {
	Addr rawAddress
}

type textAddress []byte

func (a *textAddress) UnmarshalText(text []byte) error {
	d, err := hex.DecodeString(string(text))
	*a = d
	return err
}

type textBytesConfig struct {
	Addr textAddress
}

func TestDecodeZeroIsUnset(t *testing.T) {
	for _, tc := range []struct {
		name string
		lang markup.Markup
		doc  string
	}{
		{"toml", tomlmarkup.New(), "LogLevel = 'debug'\nlisten-port = 0\n"},
		{"yaml", yamlmarkup.New(), "LogLevel: debug\nlisten-port: 0\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &decodeConfig{LogLevel: "info", Port: 9}
			require.NoError(t, markup.Decode(tc.lang, "", []byte(tc.doc), c, markup.ZeroIsUnset()))
			assert.Equal(t, "debug", c.LogLevel)
			assert.Equal(t, uint16(9), c.Port)
		})
	}

	t.Run("a zero that decodes to zero counts too", func(t *testing.T) {
		d, err := config.NewDuration(time.Second)
		require.NoError(t, err)

		c := timedConfig{D: d}
		require.NoError(t, markup.Decode(tomlmarkup.New(), "", []byte("D = '0s'\n"), &c, markup.ZeroIsUnset()))
		assert.Equal(t, d, c.D)
	})

	t.Run("an empty string is unset before UnmarshalText", func(t *testing.T) {
		d, err := config.NewDuration(time.Second)
		require.NoError(t, err)

		c := timedConfig{D: d}
		require.NoError(t, markup.Decode(tomlmarkup.New(), "", []byte("D = ''\n"), &c, markup.ZeroIsUnset()))
		assert.Equal(t, d, c.D)

		err = markup.Decode(tomlmarkup.New(), "", []byte("D = 'junk'\n"), &timedConfig{}, markup.ZeroIsUnset())
		require.ErrorContains(t, err, `time: invalid duration "junk"`)
	})

	t.Run("a map's zero value leaves the key to what is beneath", func(t *testing.T) {
		for _, tc := range []struct {
			lang markup.Markup
			doc  string
		}{
			{tomlmarkup.New(), "[Chains]\n16 = ''\n"},
			{yamlmarkup.New(), "Chains:\n  16: ''\n"},
		} {
			var c decodeConfig
			c.LogLevel = "info"
			c.Chains = map[uint32]string{16: "x", 2: "y"}
			require.NoError(t, markup.Decode(tc.lang, "", []byte(tc.doc), &c, markup.ZeroIsUnset()))
			assert.Equal(t, map[uint32]string{16: "x", 2: "y"}, c.Chains)
		}
	})

	t.Run("what is never unset", func(t *testing.T) {
		var c struct {
			Flag    bool
			Pointer *uint16 `toml:"listen-port" json:"listen-port"`
		}
		c.Flag = true
		require.NoError(t, markup.Decode(tomlmarkup.New(), "", []byte("Flag = false\nlisten-port = 0\n"), &c,
			markup.ZeroIsUnset()))
		assert.False(t, c.Flag)
		require.NotNil(t, c.Pointer)
		assert.EqualValues(t, 0, *c.Pointer)
	})

	t.Run("without the option a zero wins", func(t *testing.T) {
		c := &decodeConfig{LogLevel: "info", Port: 9}
		require.NoError(t, markup.Decode(tomlmarkup.New(), "", []byte("listen-port = 0\n"), c))
		assert.EqualValues(t, 0, c.Port)
	})
}

type timedConfig struct {
	D config.Duration
}

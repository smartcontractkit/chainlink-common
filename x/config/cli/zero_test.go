package cli

import (
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/smartcontractkit/chainlink-common/pkg/config"
)

// textInt unmarshals text, and its UnmarshalText fails on empty, so an unset empty text can't be confused with one
// that parsed.
type textInt int

func (t *textInt) UnmarshalText(b []byte) error {
	if string(b) == "" {
		return errors.New("empty")
	}

	n, err := strconv.Atoi(string(b))
	*t = textInt(n)
	return err
}

type zeroConfig struct {
	Count    int
	Duration config.Duration
	Flagged  bool
	Pointer  *int
}

var fiveSeconds = *config.MustNewDuration(5 * time.Second)

func zeroOpts() Options {
	opts := testOptions
	opts.ZeroIsUnset = true
	return opts
}

func TestZeroIsUnsetFallsThrough(t *testing.T) {
	opts := zeroOpts()
	opts.BaseConfig = []byte("Count = 5\nDuration = '5s'\n")
	base := zeroConfig{Duration: fiveSeconds}

	t.Run("file to base config", func(t *testing.T) {
		path := writeConfig(t, "Count = 0\nDuration = ''\n")
		c := base
		sources := executeSources(t, &c, opts, "--config", path)
		assert.Equal(t, 5, c.Count)
		assert.Equal(t, fiveSeconds, c.Duration)
		ignored := " (file " + path + " set zero, ignored)"
		assert.Equal(t, Source{SourceBaseConfig, "Options.BaseConfig" + ignored}, sources["count"])
		assert.Equal(t, Source{SourceBaseConfig, "Options.BaseConfig" + ignored}, sources["duration"])
	})

	t.Run("base config to the struct", func(t *testing.T) {
		base := zeroOpts()
		base.BaseConfig = []byte("Count = 0\nDuration = '0s'\n")
		c := zeroConfig{Count: 7, Duration: fiveSeconds}
		sources := executeSources(t, &c, base)
		assert.Equal(t, 7, c.Count)
		assert.Equal(t, fiveSeconds, c.Duration)
		assert.Equal(t, Source{SourceDefault, "Options.BaseConfig set zero, ignored"}, sources["count"])
		assert.Equal(t, Source{SourceDefault, "Options.BaseConfig set zero, ignored"}, sources["duration"])
	})

	t.Run("flag to file", func(t *testing.T) {
		path := writeConfig(t, "Count = 5\n")
		c := zeroConfig{Duration: fiveSeconds}
		sources := executeSources(t, &c, opts, "--config", path, "--count", "0", "--duration", "")
		assert.Equal(t, 5, c.Count)
		assert.Equal(t, fiveSeconds, c.Duration)
		assert.Equal(t, Source{SourceFile, path + " (flag --count set zero, ignored)"}, sources["count"])
		assert.Equal(t, Source{SourceBaseConfig, "Options.BaseConfig (flag --duration set zero, ignored)"}, sources["duration"])
	})

	t.Run("env to file", func(t *testing.T) {
		t.Setenv("TEST_COUNT", "0")
		path := writeConfig(t, "Count = 5\n")
		c := zeroConfig{}
		sources := executeSources(t, &c, opts, "--config", path)
		assert.Equal(t, 5, c.Count)
		assert.Equal(t, Source{SourceFile, path + " (env TEST_COUNT set zero, ignored)"}, sources["count"])
	})

	t.Run("every source to the struct", func(t *testing.T) {
		t.Setenv("TEST_COUNT", "0")
		path := writeConfig(t, "Count = 0\nDuration = ''\n")
		c := zeroConfig{Count: 7, Duration: fiveSeconds}
		sources := executeSources(t, &c, zeroOpts(), "--config", path, "--count", "0")
		assert.Equal(t, 7, c.Count)
		assert.Equal(t, fiveSeconds, c.Duration)
		assert.Equal(t, Source{SourceDefault,
			"flag --count set zero, ignored; env TEST_COUNT set zero, ignored; file " + path + " set zero, ignored",
		}, sources["count"])
		assert.Equal(t, Source{SourceDefault, "file " + path + " set zero, ignored"}, sources["duration"])
	})
}

func TestZeroIsUnsetKeepsWhatIsNeverUnset(t *testing.T) {
	path := writeConfig(t, "Flagged = false\nPointer = 0\n")
	c := zeroConfig{Flagged: true}
	executeSources(t, &c, zeroOpts(), "--config", path)
	require.NotNil(t, c.Pointer)
	assert.Equal(t, 0, *c.Pointer)
	assert.False(t, c.Flagged)
}

func TestZeroIsUnsetFallsThroughToProfile(t *testing.T) {
	type profiled struct {
		Selector uint32
		Profiled int
	}

	root := newRoot(t)
	b := newBinder(t, zeroOpts())
	c := profiled{}
	require.NoError(t, b.Register(root, &c, Profile(
		func(c *profiled) *uint32 { return &c.Selector },
		map[uint32]func(*profiled){1: func(c *profiled) { c.Profiled = 137 }})))

	path := writeConfig(t, "Profiled = 0\n")
	root.SetArgs([]string{"--selector", "1", "--config", path})
	require.NoError(t, root.Execute())
	assert.Equal(t, 137, c.Profiled)
	assert.Equal(t, Source{SourceProfile, "1 (file " + path + " set zero, ignored)"}, b.Sources(root)["profiled"])
}

func TestZeroIsUnsetFallsThroughInMapEntries(t *testing.T) {
	type chain struct {
		RPC   string
		Count int
	}
	type maps struct {
		Selector uint32
		Chains   map[string]chain
		Labels   map[string]int
	}

	t.Setenv("TEST_CHAINS_mainnet_COUNT", "0")
	run := func(args ...string) (maps, *Binder, *cobra.Command) {
		root := newRoot(t)
		b := newBinder(t, zeroOpts())
		c := maps{Selector: 1}
		require.NoError(t, b.Register(root, &c, Profile(
			func(c *maps) *uint32 { return &c.Selector },
			map[uint32]func(*maps){1: func(c *maps) {
				c.Chains = map[string]chain{"mainnet": {RPC: "profile", Count: 25}}
				c.Labels = map[string]int{"a": 7}
			}})))
		root.SetArgs(append([]string{"--selector", "1"}, args...))
		require.NoError(t, root.Execute())
		return c, b, root
	}

	path := writeConfig(t, "[Chains.mainnet]\nCount = 0\n[Labels]\na = 0\n")
	c, b, root := run("--config", path, "--labels", "a=0")
	assert.Equal(t, "profile", c.Chains["mainnet"].RPC)
	assert.Equal(t, 25, c.Chains["mainnet"].Count)
	assert.Equal(t, 7, c.Labels["a"])
	assert.Equal(t, Source{SourceProfile, "1 (env TEST_CHAINS_mainnet_COUNT set zero, ignored; file " + path +
		" set zero, ignored)"}, b.Sources(root)["chains.mainnet.count"])
	assert.Equal(t, Source{SourceProfile, `1 (flag --labels (key "a") set zero, ignored; file ` + path +
		" set zero, ignored)"}, b.Sources(root)["labels.a"])

	c, b, root = run("--chains.mainnet.count", "0")
	assert.Equal(t, 25, c.Chains["mainnet"].Count)
	assert.Equal(t, Source{SourceProfile, "1 (flag --chains.mainnet.count set zero, ignored; " +
		"env TEST_CHAINS_mainnet_COUNT set zero, ignored)"}, b.Sources(root)["chains.mainnet.count"])
}

func TestZeroIsUnsetMapValueEmptyText(t *testing.T) {
	type durs struct {
		Durs map[string]config.Duration
	}

	t.Run("flag", func(t *testing.T) {
		root := newRoot(t)
		b := newBinder(t, zeroOpts())
		c := durs{Durs: map[string]config.Duration{"a": fiveSeconds}}
		require.NoError(t, b.Register(root, &c))
		root.SetArgs([]string{"--durs", "a="})
		require.NoError(t, root.Execute())
		assert.Equal(t, fiveSeconds, c.Durs["a"])
		assert.Equal(t, Source{SourceDefault, `flag --durs (key "a") set zero, ignored`}, b.Sources(root)["durs.a"])
	})

	t.Run("env", func(t *testing.T) {
		t.Setenv("TEST_DURS", "a=")
		root := newRoot(t)
		b := newBinder(t, zeroOpts())
		c := durs{Durs: map[string]config.Duration{"a": fiveSeconds}}
		require.NoError(t, b.Register(root, &c))
		require.NoError(t, root.Execute())
		assert.Equal(t, fiveSeconds, c.Durs["a"])
		assert.Equal(t, Source{SourceDefault, `env TEST_DURS (key "a") set zero, ignored`}, b.Sources(root)["durs.a"])
	})

	t.Run("without ZeroIsUnset, an error", func(t *testing.T) {
		root := newRoot(t)
		b := newBinder(t, testOptions)
		c := durs{}
		require.NoError(t, b.Register(root, &c))
		root.SetArgs([]string{"--durs", "a="})
		require.ErrorContains(t, root.Execute(), `invalid duration ""`)
	})
}

func TestZeroIsUnsetListEmptyTextErrors(t *testing.T) {
	type durations struct {
		Durations []config.Duration
	}

	path := writeConfig(t, "Durations = ['', '1s']\n")
	err := run(t, &durations{}, zeroOpts(), "--config", path)
	// The markup rejects the empty text, as it does without the option.
	require.ErrorContains(t, err, `time: invalid duration ""`)
}

func TestZeroIsUnsetFileSectionFallsThrough(t *testing.T) {
	type section struct {
		Count int
	}
	type sectioned struct {
		Section section
	}

	path := writeConfig(t, "[Section]\nCount = 0\n")
	c := sectioned{Section: section{Count: 7}}
	sources := executeSources(t, &c, zeroOpts(), "--config", path)
	assert.Equal(t, 7, c.Section.Count)
	assert.Equal(t, Source{SourceDefault, "file " + path + " set zero, ignored"}, sources["section.count"])
}

func TestZeroIsUnsetPointerEntryFlagEmptyTextErrors(t *testing.T) {
	type entry struct {
		Dur *config.Duration
	}
	type chains struct {
		Chains map[string]entry
	}

	root := newRoot(t)
	b := newBinder(t, zeroOpts())
	c := chains{}
	require.NoError(t, b.Register(root, &c))
	root.SetArgs([]string{"--chains.mainnet.dur", ""})
	// A pointer's presence is never unset, so the empty text stays the parse error it is without the option.
	require.ErrorContains(t, root.Execute(), `time: invalid duration ""`)
}

func TestZeroIsUnsetNativeDurationNumber(t *testing.T) {
	type native struct {
		D time.Duration
	}

	path := writeConfig(t, "D = 5000000000\n")
	c := native{}
	executeSources(t, &c, zeroOpts(), "--config", path)
	assert.Equal(t, 5*time.Second, c.D)

	path = writeConfig(t, "D = 0\n")
	c = native{D: 5 * time.Second}
	executeSources(t, &c, zeroOpts(), "--config", path)
	assert.Equal(t, 5*time.Second, c.D)
}

func TestZeroIsUnsetNamedTextUnmarshalerEmptyText(t *testing.T) {
	type cfg struct {
		N textInt
	}

	path := writeConfig(t, "N = ''\n")
	c := cfg{N: 3}
	executeSources(t, &c, zeroOpts(), "--config", path)
	assert.Equal(t, textInt(3), c.N)
}

func TestZeroIsUnsetKeepsDefaultMapZeros(t *testing.T) {
	type m struct {
		M map[string]int
	}

	path := writeConfig(t, "[M]\nb = 2\n")
	c := m{M: map[string]int{"a": 0}}
	sources := executeSources(t, &c, zeroOpts(), "--config", path)
	assert.Equal(t, map[string]int{"a": 0, "b": 2}, c.M)
	assert.Equal(t, Source{SourceFile, path}, sources["m.b"])
}

func TestZeroIsUnsetNextPrefixWins(t *testing.T) {
	opts := zeroOpts()
	opts.Prefixes = []string{"FIRST", "SECOND"}

	t.Run("a field", func(t *testing.T) {
		t.Setenv("FIRST_COUNT", "0")
		t.Setenv("SECOND_COUNT", "7")
		c := zeroConfig{}
		sources := executeSources(t, &c, opts)
		assert.Equal(t, 7, c.Count)
		assert.Equal(t, Source{SourceEnv, "SECOND_COUNT (env FIRST_COUNT set zero, ignored)"}, sources["count"])
	})

	t.Run("an entry", func(t *testing.T) {
		t.Setenv("FIRST_LABELS_a", "0")
		t.Setenv("SECOND_LABELS_a", "7")
		type maps struct {
			Labels map[string]int
		}

		c := maps{}
		sources := executeSources(t, &c, opts)
		assert.Equal(t, 7, c.Labels["a"])
		assert.Equal(t, Source{SourceEnv, "SECOND_LABELS_a (env FIRST_LABELS_a set zero, ignored)"}, sources["labels.a"])
	})
}

func TestZeroIsUnsetPointerMapFieldKeepsZeros(t *testing.T) {
	type entry struct {
		Count int
	}
	type chains struct {
		Chains *map[string]entry
	}

	path := writeConfig(t, "[Chains.mainnet]\nCount = 0\n")
	c := chains{}
	sources := executeSources(t, &c, zeroOpts(), "--config", path)
	require.NotNil(t, c.Chains)
	assert.Equal(t, 0, (*c.Chains)["mainnet"].Count)
	assert.Equal(t, Source{SourceFile, path}, sources["chains.mainnet.count"])
}

func TestZeroIsUnsetPointerEntriesReplaceWhole(t *testing.T) {
	type chain struct {
		RPC string
		WS  string
	}
	type chains struct {
		Chains map[string]*chain
	}

	first := writeConfig(t, "[Chains.mainnet]\nRPC = 'rpc'\nWS = 'ws'\n")
	second := writeConfig(t, "[Chains.mainnet]\nRPC = 'over'\n")
	c := chains{}
	sources := executeSources(t, &c, zeroOpts(), "--config", first, "--config", second)
	assert.Equal(t, "over", c.Chains["mainnet"].RPC)
	assert.Empty(t, c.Chains["mainnet"].WS)
	assert.NotContains(t, sources, "chains.mainnet.ws")
}

func TestZeroIsUnsetPointerScalarEntriesKept(t *testing.T) {
	type pointers struct {
		M map[string]*int
	}

	path := writeConfig(t, "[M]\na = 0\n")
	c := pointers{}
	sources := executeSources(t, &c, zeroOpts(), "--config", path)
	require.NotNil(t, c.M["a"])
	assert.Equal(t, 0, *c.M["a"])
	assert.Equal(t, Source{SourceFile, path}, sources["m.a"])
}

func TestZeroIsUnsetStillReportsBadText(t *testing.T) {
	path := writeConfig(t, "Duration = 'junk'\n")
	err := run(t, &zeroConfig{}, zeroOpts(), "--config", path)
	require.ErrorContains(t, err, `time: invalid duration "junk"`)
}

func TestWithoutZeroIsUnsetAZeroWins(t *testing.T) {
	path := writeConfig(t, "Count = 0\nDuration = '0s'\n")
	c := zeroConfig{Count: 7, Duration: fiveSeconds}
	sources := executeSources(t, &c, testOptions, "--config", path)
	assert.Equal(t, 0, c.Count)
	assert.Equal(t, config.Duration{}, c.Duration)
	assert.Equal(t, Source{SourceFile, path}, sources["count"])
}

func TestSourcesBeforeDecode(t *testing.T) {
	root := newRoot(t)
	b := newBinder(t, testOptions)
	assert.Nil(t, b.Sources(root))
}

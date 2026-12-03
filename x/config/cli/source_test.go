package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/smartcontractkit/chainlink-common/x/config/markup/yamlmarkup"
)

type sourcedConfig struct {
	Value string
	Other string
}

type sourcedChain struct {
	RPC    string
	WS     string
	Labels map[string]string
}

type sourcedMaps struct {
	Chains map[string]sourcedChain
	Map    map[string]string
}

func executeSources[T any](t *testing.T, target *T, opts Options, args ...string) map[string]Source {
	t.Helper()

	root := newRoot(t)
	b, err := New(opts)
	require.NoError(t, err)
	require.NoError(t, b.Register(root, target))
	root.SetArgs(args)
	require.NoError(t, root.Execute())
	return b.Sources(root)
}

func TestSourcesReportsEachKind(t *testing.T) {
	t.Run("flag", func(t *testing.T) {
		sources := executeSources(t, &sourcedConfig{}, testOptions, "--value", "flag")
		require.Equal(t, map[string]Source{"value": {FlagSource, "--value"}}, sources)
	})

	t.Run("env", func(t *testing.T) {
		t.Setenv("TEST_VALUE", "env")
		sources := executeSources(t, &sourcedConfig{}, testOptions)
		require.Equal(t, map[string]Source{"value": {EnvSource, "TEST_VALUE"}}, sources)
	})

	t.Run("file", func(t *testing.T) {
		path := writeConfig(t, "Value = 'file'\n")
		sources := executeSources(t, &sourcedConfig{}, testOptions, "--config", path)
		require.Equal(t, map[string]Source{"value": {FileSource, path}}, sources)
	})

	t.Run("base config", func(t *testing.T) {
		opts := testOptions
		opts.BaseConfig = []byte("Value = 'base'\n")
		sources := executeSources(t, &sourcedConfig{}, opts)
		require.Equal(t, map[string]Source{"value": {BaseConfigSource, "Options.BaseConfig"}}, sources)
	})

	t.Run("profile", func(t *testing.T) {
		type profiledConfig struct {
			Selector uint32
			Profiled string
			Kept     string
		}

		b := newBinder(t, testOptions)
		root := newRoot(t)
		c := profiledConfig{}
		require.NoError(t, b.Register(root, &c, Profile(
			func(c *profiledConfig) *uint32 { return &c.Selector },
			map[uint32]func(*profiledConfig){137: func(c *profiledConfig) { c.Profiled = "profile" }})))
		root.SetArgs([]string{"--selector", "137"})
		require.NoError(t, root.Execute())
		require.Equal(t, map[string]Source{
			"selector": {FlagSource, "--selector"},
			"profiled": {ProfileSource, "137"},
		}, b.Sources(root))

		root.SetArgs([]string{"--selector", "137", "--profiled", "flag"})
		require.NoError(t, root.Execute())
		require.Equal(t, Source{FlagSource, "--profiled"}, b.Sources(root)["profiled"])
	})
}

func TestSourcesReportsOnlyTheWinner(t *testing.T) {
	opts := testOptions
	opts.BaseConfig = []byte("Value = 'base'\nOther = 'base'\n")
	path := writeConfig(t, "Value = 'file'\n")
	t.Setenv("TEST_VALUE", "env")

	sources := executeSources(t, &sourcedConfig{}, opts, "--config", path, "--value", "flag")
	require.Equal(t, map[string]Source{
		"value": {FlagSource, "--value"},
		"other": {BaseConfigSource, "Options.BaseConfig"},
	}, sources)

	sources = executeSources(t, &sourcedConfig{}, opts, "--config", path)
	require.Equal(t, Source{EnvSource, "TEST_VALUE"}, sources["value"])

	t.Setenv("TEST_VALUE", "")
	sources = executeSources(t, &sourcedConfig{}, opts, "--config", path)
	require.Equal(t, Source{FileSource, path}, sources["value"])
}

func TestSourcesExpandsMapEntries(t *testing.T) {
	path := writeConfig(t, "[Chains.mainnet]\nWS = 'file'\n[Map]\na = 'file'\nb = 'file'\n")
	t.Setenv("TEST_CHAINS_mainnet_RPC", "env")

	sources := executeSources(t, &sourcedMaps{}, testOptions, "--config", path)
	require.Equal(t, map[string]Source{
		"chains.mainnet.rpc": {EnvSource, "TEST_CHAINS_mainnet_RPC"},
		"chains.mainnet.ws":  {FileSource, path},
		"map.a":              {FileSource, path},
		"map.b":              {FileSource, path},
	}, sources)

	sources = executeSources(t, &sourcedMaps{}, testOptions,
		"--config", path, "--chains.mainnet.rpc", "flag", "--map.c", "flag", "--map", "d=flag")
	require.Equal(t, map[string]Source{
		"chains.mainnet.rpc": {FlagSource, "--chains.mainnet.rpc"},
		"chains.mainnet.ws":  {FileSource, path},
		"map.a":              {FileSource, path},
		"map.b":              {FileSource, path},
		"map.c":              {FlagSource, "--map.c"},
		"map.d":              {FlagSource, "--map"},
	}, sources)

	sources = executeSources(t, &sourcedMaps{}, testOptions, "--chains.a.labels.x", "1")
	require.Equal(t, Source{FlagSource, "--chains.a.labels.x"}, sources["chains.a.labels.x"])
}

func TestSourcesInYAMLFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte("Value: file\n"), 0o600))

	opts := Options{Markup: yamlmarkup.New()}
	sources := executeSources(t, &sourcedConfig{}, opts, "--config", path)
	require.Equal(t, map[string]Source{"value": {FileSource, path}}, sources)
}

func TestSourcesUseNamespaceKeys(t *testing.T) {
	type namespacedConfig struct{ Value string }

	root := newRoot(t)
	c := namespacedConfig{}
	b := newBinder(t, testOptions)
	require.NoError(t, b.RegisterInNamespace(root, "EVM", &c))

	path := writeConfig(t, "[EVM]\nValue = 'file'\n")
	root.SetArgs([]string{"--config", path})
	require.NoError(t, root.Execute())
	require.Equal(t, map[string]Source{"evm.value": {FileSource, path}}, b.Sources(root))

	root.SetArgs([]string{"--config", path, "--evm.value", "flag"})
	require.NoError(t, root.Execute())
	require.Equal(t, Source{FlagSource, "--evm.value"}, b.Sources(root)["evm.value"])
}

func TestSourcesReplacesAWholeMapEntry(t *testing.T) {
	first := writeConfig(t, "[Chains.a]\nRPC = 'one'\nWS = 'one'\n[Map]\na = 'one'\n")
	second := writeConfig(t, "[Chains.a]\nRPC = 'two'\n[Map]\na = 'two'\n")

	sources := executeSources(t, &sourcedMaps{}, testOptions, "--config", first, "--config", second)
	require.Equal(t, map[string]Source{
		"chains.a.rpc": {FileSource, second},
		"map.a":        {FileSource, second},
	}, sources)
}

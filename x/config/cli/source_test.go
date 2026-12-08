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
		require.Equal(t, map[string]Source{"value": {SourceFlag, "--value"}}, sources)
	})

	t.Run("env", func(t *testing.T) {
		t.Setenv("TEST_VALUE", "env")
		sources := executeSources(t, &sourcedConfig{}, testOptions)
		require.Equal(t, map[string]Source{"value": {SourceEnv, "TEST_VALUE"}}, sources)
	})

	t.Run("file", func(t *testing.T) {
		path := writeConfig(t, "Value = 'file'\n")
		sources := executeSources(t, &sourcedConfig{}, testOptions, "--config", path)
		require.Equal(t, map[string]Source{"value": {SourceFile, path}}, sources)
	})

	t.Run("base config", func(t *testing.T) {
		opts := testOptions
		opts.BaseConfig = []byte("Value = 'base'\n")
		sources := executeSources(t, &sourcedConfig{}, opts)
		require.Equal(t, map[string]Source{"value": {SourceBaseConfig, "Options.BaseConfig"}}, sources)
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
			"selector": {SourceFlag, "--selector"},
			"profiled": {SourceProfile, "137"},
		}, b.Sources(root))

		root.SetArgs([]string{"--selector", "137", "--profiled", "flag"})
		require.NoError(t, root.Execute())
		require.Equal(t, Source{SourceFlag, "--profiled"}, b.Sources(root)["profiled"])
	})
}

func TestSourcesReportsOnlyTheWinner(t *testing.T) {
	opts := testOptions
	opts.BaseConfig = []byte("Value = 'base'\nOther = 'base'\n")
	path := writeConfig(t, "Value = 'file'\n")
	t.Setenv("TEST_VALUE", "env")

	sources := executeSources(t, &sourcedConfig{}, opts, "--config", path, "--value", "flag")
	require.Equal(t, map[string]Source{
		"value": {SourceFlag, "--value"},
		"other": {SourceBaseConfig, "Options.BaseConfig"},
	}, sources)

	sources = executeSources(t, &sourcedConfig{}, opts, "--config", path)
	require.Equal(t, Source{SourceEnv, "TEST_VALUE"}, sources["value"])

	t.Setenv("TEST_VALUE", "")
	sources = executeSources(t, &sourcedConfig{}, opts, "--config", path)
	require.Equal(t, Source{SourceFile, path}, sources["value"])
}

func TestSourcesExpandsMapEntries(t *testing.T) {
	path := writeConfig(t, "[Chains.mainnet]\nWS = 'file'\n[Map]\na = 'file'\nb = 'file'\n")
	t.Setenv("TEST_CHAINS_mainnet_RPC", "env")

	sources := executeSources(t, &sourcedMaps{}, testOptions, "--config", path)
	require.Equal(t, map[string]Source{
		"chains.mainnet.rpc": {SourceEnv, "TEST_CHAINS_mainnet_RPC"},
		"chains.mainnet.ws":  {SourceFile, path},
		"map.a":              {SourceFile, path},
		"map.b":              {SourceFile, path},
	}, sources)

	sources = executeSources(t, &sourcedMaps{}, testOptions,
		"--config", path, "--chains.mainnet.rpc", "flag", "--map.c", "flag", "--map", "d=flag")
	require.Equal(t, map[string]Source{
		"chains.mainnet.rpc": {SourceFlag, "--chains.mainnet.rpc"},
		"chains.mainnet.ws":  {SourceFile, path},
		"map.a":              {SourceFile, path},
		"map.b":              {SourceFile, path},
		"map.c":              {SourceFlag, "--map.c"},
		"map.d":              {SourceFlag, "--map"},
	}, sources)

	sources = executeSources(t, &sourcedMaps{}, testOptions, "--chains.a.labels.x", "1")
	require.Equal(t, Source{SourceFlag, "--chains.a.labels.x"}, sources["chains.a.labels.x"])
}

func TestSourcesInYAMLFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte("Value: file\n"), 0o600))

	opts := Options{Markup: yamlmarkup.New()}
	sources := executeSources(t, &sourcedConfig{}, opts, "--config", path)
	require.Equal(t, map[string]Source{"value": {SourceFile, path}}, sources)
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
	require.Equal(t, map[string]Source{"evm.value": {SourceFile, path}}, b.Sources(root))

	root.SetArgs([]string{"--config", path, "--evm.value", "flag"})
	require.NoError(t, root.Execute())
	require.Equal(t, Source{SourceFlag, "--evm.value"}, b.Sources(root)["evm.value"])
}

func TestSourcesIgnoresNull(t *testing.T) {
	opts := Options{Markup: yamlmarkup.New(), BaseConfig: []byte("Value: base\n")}
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte("Value: null\n"), 0o600))

	sources := executeSources(t, &sourcedConfig{}, opts, "--config", path)
	require.Equal(t, map[string]Source{"value": {SourceBaseConfig, "Options.BaseConfig"}}, sources)
}

func TestSourcesNullReplacesAWholeMapEntry(t *testing.T) {
	opts := Options{Markup: yamlmarkup.New()}
	first := filepath.Join(t.TempDir(), "first.yaml")
	second := filepath.Join(t.TempDir(), "second.yaml")
	require.NoError(t, os.WriteFile(first, []byte("Chains:\n  a:\n    RPC: one\n    WS: one\n"), 0o600))
	require.NoError(t, os.WriteFile(second, []byte("Chains:\n  a: null\n"), 0o600))

	sources := executeSources(t, &sourcedMaps{}, opts, "--config", first, "--config", second)
	require.Empty(t, sources)
}

func TestSourcesKeepTextOnlyKeysApart(t *testing.T) {
	type hasTextKeys struct {
		Keys map[caseless]string
	}

	path := writeConfig(t, "[Keys]\nA = 'a'\nB = 'b'\n")
	sources := executeSources(t, &hasTextKeys{}, testOptions, "--config", path)
	require.Equal(t, map[string]Source{
		"keys.a": {SourceFile, path},
		"keys.b": {SourceFile, path},
	}, sources)
}

func TestSourcesKeepDottedMapKeysApart(t *testing.T) {
	dotted := writeConfig(t, "[Chains.\"a.b\"]\nRPC = 'one'\n[Map]\n\"a.b\" = 'one'\n")
	plain := writeConfig(t, "[Chains.a]\nRPC = 'two'\n[Map]\na = 'two'\n")
	want := map[string]Source{
		"chains.a.b.rpc": {SourceFile, dotted},
		"chains.a.rpc":   {SourceFile, plain},
		"map.a.b":        {SourceFile, dotted},
		"map.a":          {SourceFile, plain},
	}

	require.Equal(t, want, executeSources(t, &sourcedMaps{}, testOptions, "--config", dotted, "--config", plain))
	require.Equal(t, want, executeSources(t, &sourcedMaps{}, testOptions, "--config", plain, "--config", dotted))
}

func TestProfileDoesNotClaimAReplacedMapEntry(t *testing.T) {
	type hasChains struct {
		Selector uint32
		Chains   map[string]sourcedChain
	}

	run := func(args ...string) map[string]Source {
		c := hasChains{Selector: 1}
		b := newBinder(t, testOptions)
		root := newRoot(t)
		require.NoError(t, b.Register(root, &c, Profile(
			func(c *hasChains) *uint32 { return &c.Selector },
			map[uint32]func(*hasChains){1: func(c *hasChains) {
				c.Chains = map[string]sourcedChain{"a": {RPC: "profile", WS: "profile"}}
			}})))
		root.SetArgs(args)
		require.NoError(t, root.Execute())
		return b.Sources(root)
	}

	path := writeConfig(t, "[Chains.a]\nRPC = 'file'\n")
	require.Equal(t, map[string]Source{"chains.a.rpc": {SourceFile, path}}, run("--config", path))
	require.Equal(t, map[string]Source{
		"chains.a.rpc": {SourceFlag, "--chains.a.rpc"},
		"chains.a.ws":  {SourceProfile, "1"},
	}, run("--chains.a.rpc", "flag"))
}

func TestSourcesReplacesAWholeMapEntry(t *testing.T) {
	first := writeConfig(t, "[Chains.a]\nRPC = 'one'\nWS = 'one'\n[Map]\na = 'one'\n")
	second := writeConfig(t, "[Chains.a]\nRPC = 'two'\n[Map]\na = 'two'\n")

	sources := executeSources(t, &sourcedMaps{}, testOptions, "--config", first, "--config", second)
	require.Equal(t, map[string]Source{
		"chains.a.rpc": {SourceFile, second},
		"map.a":        {SourceFile, second},
	}, sources)
}

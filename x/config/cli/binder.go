package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/smartcontractkit/chainlink-common/x/config/internal/decode"
	"github.com/smartcontractkit/chainlink-common/x/config/markup"
)

const defaultConfigName = "config"
const ConfigFlagName = "config"

// Binder attaches config structs to the commands of one cobra command tree.
type Binder struct {
	opts Options

	entries map[*cobra.Command][]targetEntry

	// rootHooks keeps each root's own PersistentPreRunE, which preRun replaces and then runs.
	rootHooks map[*cobra.Command]func(*cobra.Command, []string) error

	// entryTemplates are the --help flags for values inside map entries, such as chains.<key>.rpc; entryFlags those
	// pflag parsed, such as chains.mainnet.rpc.
	entryTemplates  map[*pflag.Flag]*entryLeaf
	entryFlags      map[*pflag.Flag]entryFlag
	addingEntryFlag bool
	normalizing     map[*cobra.Command]bool
	sources         map[*cobra.Command]*sourceSet
}

// New requires opts.Markup.
//
// New sets cobra.EnableTraverseRunHooks, which must stay set: decoding runs in the root's PersistentPreRunE, which
// cobra otherwise skips for a subcommand with its own.
func New(opts Options) (*Binder, error) {
	if opts.Markup == nil {
		return nil, markup.Err
	}

	cobra.EnableTraverseRunHooks = true
	b := &Binder{
		opts:      opts,
		entries:   map[*cobra.Command][]targetEntry{},
		rootHooks: map[*cobra.Command]func(*cobra.Command, []string) error{},

		entryTemplates: map[*pflag.Flag]*entryLeaf{},
		entryFlags:     map[*pflag.Flag]entryFlag{},
		normalizing:    map[*cobra.Command]bool{},
		sources:        map[*cobra.Command]*sourceSet{},
	}
	cobra.OnInitialize(b.wire)
	return b, nil
}

// Register attaches target to cmd. Before cmd or a subcommand runs, target is filled from flags, env vars, config
// files, and any [Profile], then its `validate` tags are checked, then ValidateConfig is called on every value in
// target that implements pkg/config.Validated.
//
// Scalars, durations, []byte, [encoding.TextUnmarshaler] types, and lists and maps of those get a persistent flag and
// env vars; other fields are config file only. A list of pointers or interfaces, a map of them, and a map whose keys
// have no text form get no flag for the whole value; a map of pointers can still be set an entry at a time, below.
//
// A map's entries are also set like a struct's fields, with the key in the name: --chains.mainnet.rpc and
// APP_CHAINS_mainnet_RPC for Chains map[string]Chain where Chain has an RPC field. --help shows these as
// --chains.<key>.rpc. A key is taken as written, case and all, and may hold '.' or '_'. A name reads as the setting it
// fills with the shortest keys, so a field's env var sets the field; one that reads two ways with keys as short is an
// error. Register sets cmd's global normalization func to add these flags as they are parsed, wrapping any set before;
// one set after replaces it.
//
// A command runs with its ancestors' structs too, so they must not share a key, flag, or env var; siblings may. A clash
// fails every command in the tree when it is executed. Register may be called more than once for a command;
// [Binder.RegisterInNamespace] keeps its structs' keys apart.
//
// Register adds --config to cmd once. Files layer in order over [Options].BaseConfig, later keys winning per key.
//
//	app --config base.toml --config prod.toml
func (b *Binder) Register[T any](cmd *cobra.Command, target *T, opts ...RegisterOption[T]) error {
	return b.RegisterInNamespace(cmd, "", target, opts...)
}

// RegisterInNamespace is [Binder.Register] with every key of target under namespace, so structs registered on one
// command can share field names. With namespace "Database", URL is --database.url, APP_DATABASE_URL, and URL in a
// Database section of a config file. An empty namespace is the same as Register.
func (b *Binder) RegisterInNamespace[T any](
	cmd *cobra.Command, namespace string, target *T, opts ...RegisterOption[T],
) error {
	if len(b.entries[cmd]) == 0 {
		if cmd.Flags().Lookup(ConfigFlagName) != nil || cmd.PersistentFlags().Lookup(ConfigFlagName) != nil {
			return fmt.Errorf("flag --%s is already defined on %s", ConfigFlagName, cmd.Name())
		}

		// StringArray, not StringSlice, so a path may contain a comma.
		cmd.PersistentFlags().StringArray(ConfigFlagName, nil,
			"path to a config file; repeat to layer files, later ones winning")
	}

	if !b.normalizes(cmd) {
		cmd.SetGlobalNormalizationFunc(b.addsEntryFlags(cmd.GlobalNormalizationFunc()))
		b.normalizing[cmd] = true
	}

	entry := &typedEntry[T]{
		b:   b,
		cmd: cmd,
		dst: target,
		ns:  namespace,
	}
	if err := bindStruct(entry); err != nil {
		return err
	}

	// Options are checked before any take effect, so an errored option leaves none applied.
	installs := make([]func(), 0, len(opts))
	for _, o := range opts {
		if o.setup == nil {
			continue
		}

		install, err := o.setup(entry)
		if err != nil {
			return err
		}

		installs = append(installs, install)
	}

	for _, install := range installs {
		install()
	}

	b.entries[cmd] = append(b.entries[cmd], entry)
	return nil
}

// cobra passes a command's normalization func on to its subcommands.
func (b *Binder) normalizes(cmd *cobra.Command) bool {
	for c := cmd; c != nil; c = c.Parent() {
		if b.normalizing[c] {
			return true
		}
	}

	return false
}

// commandConfig merges the keys of every struct c runs with into one tree, so one strict decode of a config file can
// reject any key none of them holds. A root struct and a subcommand's
//
//	struct{ LogLevel string; Server struct{ Host string } }
//	struct{ Server struct{ Port int } }
//
// merge into this tree for the subcommand:
//
//	{children: {
//		"LogLevel": {leaf: string, index: 0},
//		"Server": {leaf: nil, index: 1, children: {
//			"Host": {leaf: string, index: 0},
//			"Port": {leaf: int, index: 1},
//		}},
//	}}
//
// whose FileValuesType, with the TOML markup for example, is:
//
//	struct {
//		F0 *string `toml:"LogLevel"`
//		F1 *struct {
//			F0 *string `toml:"Host"`
//			F1 *int    `toml:"Port"`
//		} `toml:"Server"`
//	}
func (b *Binder) commandConfig(c *cobra.Command) (commandConfig, error) {
	cc := commandConfig{keys: &decode.KeyNode{}}
	for ; c != nil; c = c.Parent() {
		cc.entries = append(slices.Clone(b.entries[c]), cc.entries...)
	}

	lang := b.opts.Markup
	// Env vars fold '.', '-' and '_' to '_', so distinct keys can still share a name.
	// Env var names are stricter than flag names, so if they don't collide, flags don't either.
	claimed := map[string]string{}
	for _, e := range cc.entries {
		for _, k := range e.keys() {
			if err := cc.keys.Add(k.fileKey, k.fileType, k.field, lang); err != nil {
				return commandConfig{}, fmt.Errorf("%s: %w", e.command().Name(), err)
			}

			if k.flag == nil {
				continue
			}

			for _, name := range e.envVars(k) {
				if other, dup := claimed[name]; dup {
					return commandConfig{}, fmt.Errorf("%s: %s and %s are both %s", e.command().Name(), other, k.key, name)
				}

				claimed[name] = k.key
			}
		}
	}

	if err := entryEnvVarsClash(cc.entries); err != nil {
		return commandConfig{}, err
	}

	cc.fieldEnvVars = claimed
	return cc, nil
}

// A map entry's env vars are found by matching names, so two maps' may not match one name. A name a field uses is the
// field's, so it may match one.
func entryEnvVarsClash(entries []targetEntry) error {
	type template struct {
		cmd, owner, key, name string
	}

	var templates []template
	for _, e := range entries {
		for _, k := range e.keys() {
			for _, leaf := range k.entries {
				for _, name := range e.envVars(leafKey{key: leaf.key}) {
					templates = append(templates, template{e.command().Name(), k.key, leaf.key, name})
				}
			}
		}
	}

	for _, t := range templates {
		for _, other := range templates {
			if name, ok := overlap(t.name, other.name, envKeyPlaceholder, "_"); ok && other.owner != t.owner {
				return fmt.Errorf("%s: %s and %s could both be %s", t.cmd, other.key, t.key, name)
			}
		}
	}

	return nil
}

// Namespaces lists, sorted and once each, the non-empty namespaces structs were registered under with
// [Binder.RegisterInNamespace]. Those from [Binder.Register] are not named and are left out.
func (b *Binder) Namespaces() []string {
	var names []string
	for _, entries := range b.entries {
		for _, e := range entries {
			if ns := e.namespace(); ns != "" {
				names = append(names, ns)
			}
		}
	}

	slices.Sort(names)
	return slices.Compact(names)
}

// Undocumented lists, sorted, the keys of flags without help text, usually because their struct's package has no
// generated DocComments. This can be used in a test, for example, as require.Empty(t, b.Undocumented()).
func (b *Binder) Undocumented() []string {
	var lists [][]string
	for _, entries := range b.entries {
		for _, e := range entries {
			lists = append(lists, e.undocumented())
		}
	}

	keys := slices.Concat(lists...)
	slices.Sort(keys)
	return keys
}

// wire runs from cobra.OnInitialize, at Execute, so a hook the program assigns after Register runs after the decode
// rather than replacing it. Execute runs it every time, so a root already wired is left alone.
func (b *Binder) wire() {
	for cmd := range b.entries {
		root := cmd.Root()
		if _, wired := b.rootHooks[root]; wired {
			continue
		}

		b.rootHooks[root] = root.PersistentPreRunE
		root.PersistentPreRunE = b.preRun
	}
}

func (b *Binder) preRun(c *cobra.Command, args []string) error {
	if err := b.decode(c); err != nil {
		return err
	}

	root := c.Root()
	if hook := b.rootHooks[root]; hook != nil {
		return hook(c, args)
	}

	// cobra skips PersistentPreRun when PersistentPreRunE is set,
	// but we set PersistentPreRunE for the user so run their original PersistentPreRun for them.
	if root.PersistentPreRun != nil {
		root.PersistentPreRun(c, args)
	}

	return nil
}

func (b *Binder) decode(c *cobra.Command) error {
	// Help and completion must work without valid config.
	if IsBuiltinCommand(c) {
		return nil
	}

	// A failed decode must not leave the previous execute's sources behind.
	b.sources[c] = newSourceSet()

	// The whole tree, not just c's path: Register can't see commands attached after it, and a clash should fail every
	// command, not only the ones it affects.
	for cmd := range b.entries {
		if cmd.Root() == c.Root() {
			if _, err := b.commandConfig(cmd); err != nil {
				return err
			}
		}
	}

	cc, err := b.commandConfig(c)
	if err != nil || len(cc.entries) == 0 {
		return err
	}

	cc.flags = c.Flags()
	if err = b.shadowedEntries(cc.flags); err != nil {
		return fmt.Errorf("%s: %w", c.Name(), err)
	}

	if cc.entryEnvVars, err = entryEnvVars(cc.entries, cc.fieldEnvVars); err != nil {
		return fmt.Errorf("%s: %w", c.Name(), err)
	}

	cc.sources = b.sources[c]
	if cc.fileValues, err = b.loadConfigFiles(c, cc); err != nil {
		return err
	}

	var errs []error
	for _, entry := range cc.entries {
		if err = entry.decode(cc); err != nil {
			errs = append(errs, err)
			continue
		}

		if err = entry.validate(); err != nil {
			errs = append(errs, fmt.Errorf("invalid configuration: %w", err))
		}
	}

	return errors.Join(errs...)
}

// IsBuiltinCommand reports whether cmd is or is under cobra's help or completion commands. A [Binder] skips decoding
// for them, so help works without valid config; custom PreRunE checks should too.
func IsBuiltinCommand(cmd *cobra.Command) bool {
	for c := cmd; c != nil; c = c.Parent() {
		switch c.Name() {
		case "help", "completion", cobra.ShellCompRequestCmd, cobra.ShellCompNoDescRequestCmd:
			return true
		}
	}

	return false
}

// The markup decodes strictly, so a key the command's structs don't hold is an error.
func (b *Binder) loadConfigFiles(cmd *cobra.Command, cc commandConfig) (reflect.Value, error) {
	lang := b.opts.Markup
	fileValuesType := cc.keys.FileValuesType(lang)
	merged := reflect.New(fileValuesType).Elem()
	layer := func(ext string, data []byte, errName, sourceName string, kind SourceKind) error {
		v := reflect.New(fileValuesType)
		if err := lang.Unmarshal(ext, data, v.Interface()); err != nil {
			return fmt.Errorf("invalid %s: %w", errName, err)
		}

		cc.keys.Overlay(merged, v.Elem(), lang, b.opts.ZeroIsUnset)
		var doc map[string]any
		if err := lang.Unmarshal(ext, data, &doc); err != nil {
			return fmt.Errorf("invalid %s: %w", errName, err)
		}

		s := &documentSources{lang: lang, source: Source{Kind: kind, Name: sourceName}, out: cc.sources, zeroIsUnset: b.opts.ZeroIsUnset}
		for _, e := range cc.entries {
			e.addDocumentSources(s, doc)
		}

		return nil
	}

	if len(b.opts.BaseConfig) > 0 {
		ext := strings.TrimPrefix(b.opts.BaseConfigExtension, ".")
		if err := layer(ext, b.opts.BaseConfig, "Options.BaseConfig", "Options.BaseConfig", SourceBaseConfig); err != nil {
			return reflect.Value{}, err
		}
	}

	// A subcommand's own --config shadows the one Register added, and holds no config files.
	paths, err := cmd.Flags().GetStringArray(ConfigFlagName)
	if err != nil {
		return reflect.Value{}, fmt.Errorf("--%s on %s is not the flag Register added: %w",
			ConfigFlagName, cmd.Name(), err)
	}

	for i := range paths {
		paths[i] = strings.TrimSpace(paths[i])
	}

	paths = slices.DeleteFunc(paths, func(p string) bool { return p == "" })
	named := len(paths) > 0
	if !named {
		if b.opts.DefaultConfigPath != "" {
			paths = []string{b.opts.DefaultConfigPath}
		} else {
			// Extensions are by priority, lowest first here so the highest layers last and wins.
			for _, ext := range slices.Backward(lang.Extensions()) {
				paths = append(paths, defaultConfigName+"."+ext)
			}
		}
	}

	for _, path := range paths {
		data, err := os.ReadFile(path) //nolint:gosec // G304: the path is the operator's own --config
		if err != nil {
			if !named && errors.Is(err, os.ErrNotExist) {
				continue
			}

			return reflect.Value{}, fmt.Errorf("failed to read config file %q: %w", path, err)
		}

		ext := strings.TrimPrefix(filepath.Ext(path), ".")
		if err = layer(ext, data, fmt.Sprintf("config file %q", path), path, SourceFile); err != nil {
			return reflect.Value{}, err
		}
	}

	return merged, nil
}

type commandConfig struct {
	entries    []targetEntry
	keys       *decode.KeyNode
	fileValues reflect.Value
	flags      *pflag.FlagSet
	// fieldEnvVars maps each field's env vars to its key.
	fieldEnvVars map[string]string
	entryEnvVars []entryEnvVar
	// sources records each value's winning source.
	sources *sourceSet
}

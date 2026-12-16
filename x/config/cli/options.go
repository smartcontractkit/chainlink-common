package cli

import "github.com/smartcontractkit/chainlink-common/x/config/markup"

// Options configures a [Binder]. Markup has no default, so a program only links the config languages it uses.
type Options struct {
	// Prefixes are tried in order: with "CRE" and "CL", chain.id reads CRE_CHAIN_ID, then CL_CHAIN_ID. The prefix ""
	// adds nothing, so chain.id reads CHAIN_ID. A nil or empty list is the same as {""}.
	Prefixes []string

	// Markup is required, usually x/config/markup/tomlmarkup. It decodes config files and decides config keys.
	Markup markup.Markup

	// BaseConfig is layered under every --config file, usually embedded, so defaults live in a file operators can read.
	BaseConfig []byte

	// BaseConfigExtension is BaseConfig's file extension without the dot, such as "toml". It is evidence of the format,
	// so a markup from NewMulti uses the one language instead of trying each. Empty will attempt all languages.
	BaseConfigExtension string

	// DefaultConfigPath is read, if it exists, when no --config is given.
	// Empty means config.<extension> for each of Markup's extensions, layered lowest priority first, so the first wins.
	DefaultConfigPath string

	// ZeroIsUnset treats a zero value from a flag, env var or config file as unset, so the value beneath it applies:
	// a lower source, then a [Profile], then the registered struct's own value. A text is unset when it is empty,
	// and any other scalar when it decodes to zero, such as 0 or "0s". A map's entry merges field by field, so an
	// entry's zeros leave the value beneath too. Bools, pointers, maps, slices and structs are never unset whole.
	// [Binder.Sources] names every ignored zero.
	ZeroIsUnset bool
}

// RegisterOption customizes one [Binder.Register] call, such as a [Profile].
type RegisterOption[T any] struct {
	setup func(*typedEntry[T]) (func(), error)
}

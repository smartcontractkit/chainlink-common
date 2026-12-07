package decode

import (
	"strings"
	"unicode"
)

// Kebab is name in kebab case, as the cli names a flag. Digits stay with the word before them, and a lone s after an
// acronym is its plural, so V2Bootstrappers is v2-bootstrappers and OnchainKeyBundleIDs is onchain-key-bundle-ids.
func Kebab(name string) string {
	r := []rune(name)
	var b strings.Builder
	for i, c := range r {
		if c == '_' || c == '-' {
			b.WriteByte('-')
			continue
		}

		if i > 0 && unicode.IsUpper(c) && startsWord(r, i) {
			b.WriteByte('-')
		}

		b.WriteRune(unicode.ToLower(c))
	}

	return b.String()
}

// startsWord reports whether the capital at r[i] begins a word: after a lowercase letter or a digit, or as the last
// capital of an acronym before a lowercase word, as the S in HTTPServer. A lone s after an acronym is its plural.
func startsWord(r []rune, i int) bool {
	prev := r[i-1]
	if unicode.IsLower(prev) || unicode.IsDigit(prev) {
		return true
	}

	if !unicode.IsUpper(prev) || i+1 >= len(r) || !unicode.IsLower(r[i+1]) {
		return false
	}

	plural := r[i+1] == 's' && (i+2 == len(r) || !unicode.IsLower(r[i+2]))
	return !plural
}

var envVarReplacer = strings.NewReplacer(".", "_", "-", "_")

// EnvName is the environment variable name for a config key, as the cli names its env vars.
func EnvName(key string) string {
	return strings.ToUpper(envVarReplacer.Replace(Kebab(key)))
}

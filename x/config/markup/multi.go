package markup

import (
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/smartcontractkit/chainlink-common/x/config/internal/decode"
)

// NewMulti returns the languages as one markup. A document whose extension is known is decoded by the language that
// claims it; one with no extension, or an unclaimed one, is decoded by the first language that can. It is encoded by the
// first language. So one program accepts a config file in any of its supported languages.
//
// The languages must agree on how a struct decodes. For every field they must read it or skip it together, agree on
// whether its type is read whole, and name it with the same flag and environment variable, so the order of the list
// changes only the format of the file. A config file uses the first language's key, which the others read too.
func NewMulti(langs ...Markup) (Markup, error) {
	if len(langs) == 0 {
		return nil, errNoMarkup
	}

	m := multi{langs: langs, byExt: map[string]Markup{}}
	for _, lang := range langs {
		if lang == nil {
			return nil, errNoMarkup
		}

		for _, ext := range lang.Extensions() {
			if _, ok := m.byExt[ext]; ok {
				continue
			}

			m.byExt[ext] = lang
			m.exts = append(m.exts, ext)
		}
	}

	return m, nil
}

// multi is a list of configuration languages read as one.
type multi struct {
	langs []Markup
	// exts is in first-language order, with each extension once.
	exts []string
	// byExt is each extension's first language.
	byExt map[string]Markup
}

// Extensions implements [Markup.Extensions], in priority order: the first language's first extension first. An
// extension two languages share appears once, at its first language.
func (m multi) Extensions() []string { return m.exts }

// Unmarshal implements [Markup.Unmarshal]. With a known extension it uses that language; otherwise it tries each in
// order and decodes with the first that succeeds. Each attempt starts from v as it was, so a language that fails
// partway leaves nothing for the next.
func (m multi) Unmarshal(ext string, data []byte, v any) error {
	if ext != "" {
		if lang, ok := m.byExt[ext]; ok {
			return lang.Unmarshal(ext, data, v)
		}
	}

	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		// Nothing to keep intact, so let each language report what is wrong with v.
		return m.tryAll(ext, data, v)
	}

	scratch := reflect.New(rv.Elem().Type())
	var errs []error
	for _, lang := range m.langs {
		scratch.Elem().Set(rv.Elem())
		if err := lang.Unmarshal(ext, data, scratch.Interface()); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name(lang), err))
			continue
		}

		rv.Elem().Set(scratch.Elem())
		return nil
	}

	return errors.Join(errs...)
}

func (m multi) tryAll(ext string, data []byte, v any) error {
	var errs []error
	for _, lang := range m.langs {
		if err := lang.Unmarshal(ext, data, v); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name(lang), err))
			continue
		}

		return nil
	}

	return errors.Join(errs...)
}

// Marshal implements [Markup.Marshal], as the first language writes it.
func (m multi) Marshal(v any) ([]byte, error) { return m.langs[0].Marshal(v) }

// Key implements [Markup.Key], as the first language names the field. It errors if a language reads the field
// differently or names it with a different flag or environment variable.
func (m multi) Key(f reflect.StructField) (string, bool, error) {
	first := m.langs[0]
	key, read, err := first.Key(f)
	if err != nil {
		return "", false, err
	}

	firstName, leaf := name(first), first.IsLeaf(f.Type)
	for _, lang := range m.langs[1:] {
		other, otherRead, err := lang.Key(f)
		if err != nil {
			return "", false, err
		}

		if otherRead != read {
			return "", false, fmt.Errorf("%s: %s and %s disagree on whether the field can be set",
				f.Name, firstName, name(lang))
		}

		if decode.EnvName(other) != decode.EnvName(key) {
			return "", false, fmt.Errorf("%s: %s and %s name it differently as an env var", f.Name, firstName, name(lang))
		}

		if decode.Kebab(other) != decode.Kebab(key) {
			return "", false, fmt.Errorf("%s: %s and %s name it differently as a flag", f.Name, firstName, name(lang))
		}

		if lang.IsLeaf(f.Type) != leaf {
			return "", false, fmt.Errorf("%s: %s and %s disagree on whether the field is read whole",
				f.Name, firstName, name(lang))
		}
	}

	return key, read, nil
}

// RenameTag implements [Markup.RenameTag], combining every language's tag so each reads the field by its own key.
func (m multi) RenameTag(f reflect.StructField) reflect.StructTag {
	tags := make([]string, 0, len(m.langs))
	for _, lang := range m.langs {
		if t := lang.RenameTag(f); t != "" {
			tags = append(tags, string(t))
		}
	}

	return reflect.StructTag(strings.Join(tags, " "))
}

// MatchesKey implements [Markup.MatchesKey]. Keys match if any language matches them, since any language's file could
// set both fields.
func (m multi) MatchesKey(key, name string) bool {
	for _, lang := range m.langs {
		if lang.MatchesKey(key, name) {
			return true
		}
	}

	return false
}

// IsLeaf implements [Markup.IsLeaf], true only if every language reads t whole.
func (m multi) IsLeaf(t reflect.Type) bool {
	for _, lang := range m.langs {
		if !lang.IsLeaf(t) {
			return false
		}
	}

	return true
}

// name is lang as an error names it.
func name(lang Markup) string {
	exts := lang.Extensions()
	if len(exts) == 0 {
		return "markup"
	}

	return exts[0]
}

var errNoMarkup = errors.New("a multi markup needs at least one markup language")

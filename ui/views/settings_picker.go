/*
Copyright 2026 The Clustarr Authors.

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU General Public License for more details.

You should have received a copy of the GNU General Public License
along with this program.  If not, see <https://www.gnu.org/licenses/>.
*/

package views

import (
	"context"
	"io"
	"net/url"
	"strings"

	"github.com/a-h/templ"

	"github.com/mediactl/clustarr/ui/forms"
)

// PickerOver is how many choices a settings pop-up holds before it is a
// pop-up row opening a Picker sheet instead (style guide §4.5.4 Picker;
// R1-settings-2, 2026-12-08): the Indexer's Definition had about 750
// options in a menu with no search, rendered into the form at every open.
const PickerOver = 30

// SettingsPicker is a settings field's Picker sheet: the field's form name
// and label, the value the form holds, and the choices the form builds for
// it.
type SettingsPicker struct {
	Name, Label, Current string
	Choices              []PickerChoice
}

// PickerChoice is one row of a Picker sheet: the value it posts, its name,
// a hint beside it (a definition's language and privacy), and the
// condition it is offered under.
type PickerChoice struct {
	Value, Name, Hint string
	When              *forms.When
}

// searchText is what a row is found by: its name and hint, lower-cased
// once on the server so the filter reads one attribute per row.
func (c PickerChoice) searchText() string {
	return strings.ToLower(c.Name + " " + c.Hint)
}

// searchPlaceholder is the picker's search capsule's words: "Search
// Definitions".
func (p SettingsPicker) searchPlaceholder() string {
	words := strings.Fields(p.Label)
	if len(words) == 0 {
		return "Search"
	}
	return "Search " + titleWord(words[len(words)-1]) + "s"
}

// title is the sheet's title: the field's label in title case ("Cardigann
// Definition").
func (p SettingsPicker) title() string {
	words := strings.Fields(p.Label)
	for i, w := range words {
		words[i] = titleWord(w)
	}
	return strings.Join(words, " ")
}

func titleWord(w string) string {
	if w == "" {
		return w
	}
	return strings.ToUpper(w[:1]) + w[1:]
}

// formKindKey carries a settings form's kind slug down to its controls,
// which render without it (FormControls also answers the Definition
// section on its own).
type formKindKey struct{}

// formKindScope renders c with the form's kind slug in its context, so a
// pop-up row can name its choices' route.
func formKindScope(slug string, c templ.Component) templ.Component {
	return templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
		return c.Render(context.WithValue(ctx, formKindKey{}, slug), w)
	})
}

// ChoicesPath is the route a settings field's Picker sheet is answered at.
func ChoicesPath(kind, name string) string {
	return "/settings/choices/" + kind + "/" + url.PathEscape(name)
}

// choicesURL is the field's choices route in the form being rendered, ""
// outside one.
func choicesURL(ctx context.Context, name string) string {
	slug, _ := ctx.Value(formKindKey{}).(string)
	if slug == "" {
		return ""
	}
	return ChoicesPath(slug, name)
}

// asPicker reports whether a choice renders as a pop-up row opening a
// Picker sheet: more than PickerOver options, inside a form that knows its
// kind.
func asPicker(ctx context.Context, c forms.Control) bool {
	n := 0
	for _, o := range c.Options {
		if o.Value != "" { // the unset choice is not one of them
			n++
		}
	}
	return n > PickerOver && choicesURL(ctx, c.Name) != ""
}

// optionLabel is the label of the option holding value, "" for none.
func optionLabel(options []forms.Option, value string) string {
	if value == "" {
		return ""
	}
	for _, o := range options {
		if o.Value == value {
			return o.Label
		}
	}
	return value
}

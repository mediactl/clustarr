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

// Package forms gives each Settings kind its form: an overlay ([Kind])
// that arranges the fields ui/schema finds in the kind's CRD into titled
// groups, hides workload plumbing, names the credentials behind each
// secretRef and the live objects a reference field chooses from; and
// [Build], which turns the overlay, the schema and an object's spec into
// the render tree ([Form]) ui/views draws (settings CRUD design,
// 2026-09-24). A field the overlay does not place still renders, under
// Other, so nothing the CRD accepts is unreachable.
package forms

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/mediactl/clustarr/ui/actions"
	"github.com/mediactl/clustarr/ui/schema"
)

// Kind is one settings kind's form definition over its [actions.ConfigKind].
type Kind struct {
	actions.ConfigKind
	// Title heads the kind's section ("Download clients"); Singular names
	// one ("download client").
	Title    string
	Singular string
	// Groups are the form's sections, in order; a path names a scalar, a
	// whole object (its children in schema order), an array or a map.
	Groups []Group
	// Hidden paths (and everything under them) never render.
	Hidden []string
	// Labels overrides the label derived from a field's name. A label is a
	// name, optionally followed by a unit in brackets: (%), (bytes),
	// (bytes/s), (cron); a default is a placeholder, an explanation help.
	Labels map[string]string
	// Placeholders gives a field's placeholder where its CRD states no
	// default (the engine's own, written for a person: "8Gi").
	Placeholders map[string]string
	// MapLabels names a map field's two columns (key, then value) where
	// "Key" and "Value" say too little: a download client's category
	// folders are "Kind" and "Folder".
	MapLabels map[string][2]string
	// EnumLabels gives the words a person reads for an enumerated field's
	// values (path, then value): Build shows them in the pop-up, the form
	// still submits the value. A value it does not name is made into words
	// by [HumanizeValue].
	EnumLabels map[string]map[string]string
	// FieldHelp is a field's help, written for a person (path): where it is
	// missing the first sentence of the CRD's description stands in, only
	// when that is plain language (see [plainHelp]); else the field shows
	// none.
	FieldHelp map[string]string
	// Secrets names the credentials behind each secretRef.
	Secrets []Secret
	// Refs names the live objects a string field chooses from.
	Refs map[string]Ref
	// Multiline are the text paths whose words run to a paragraph: drawn as
	// a text area, not a line.
	Multiline []string
	// ReadOnlyOnEdit are the immutable paths, editable only on a new form.
	ReadOnlyOnEdit []string
	// Only shows a field (its path and everything under it) only while its
	// condition holds: a field another field's choice makes meaningless (a
	// movie root's series type) is not drawn for that choice. An entry on
	// an object holds for every field under it, beside their own.
	Only map[string]*When
	// OptionsWhen offers one option of a field's choice only while its
	// condition holds: path, then the option's value.
	OptionsWhen map[string]map[string]*When
	// RefOptions offers a reference field's live object only while the
	// condition its class gives holds (a root folder is offered the quality
	// profiles of its own media kind): path, then a function of
	// Option.Class; nil offers it always.
	RefOptions map[string]func(class string) *When
	// Checks are the paths of arrays of an enumerated string drawn as one
	// checkbox per value, where the order of the values means nothing.
	Checks []string
	// External are paths the page draws itself (the Indexer's settings, in
	// the section its definition fills): placed, never emitted here.
	External []string
	// Ensure completes a decoded spec with what a form cannot express
	// (an empty object a CRD rule requires). Optional.
	Ensure func(spec map[string]any)
	// Choice is a selector the schema lacks (ImportList's provider is which
	// sub-object exists): rendered ahead of the groups, and applied to a
	// decoded spec before Ensure. Optional.
	Choice *Choice
	// Help is shown under the form's heading.
	Help string
}

// Group is one section of the form.
type Group struct {
	Title string
	Help  string
	Paths []string
	// When shows the section only while the field at When.Path has one
	// of When.Values ("" for unset).
	When *When
	// Advanced collapses the section by default.
	Advanced bool
	// Footer is the group's footnote, under its controls (style guide
	// §7.3): the sentence that states a rule, which the sheet's subtitle
	// would clamp.
	Footer string
}

// When is a condition on another field's value: it holds while the field at
// Path has one of Values ("" for unset), or with Not none of them. A field
// of several values (a checkbox group, a list) has each of them; a field
// that is itself hidden by a condition reads as unset. And is a further
// condition that must hold too.
type When struct {
	Path   string
	Values []string
	Not    bool
	And    *When
}

// Attr renders the condition as settings.js reads it: clauses joined by
// "&", each "path=v1|v2" or "path!=v1|v2".
func (w *When) Attr() string {
	if w == nil {
		return ""
	}
	op := "="
	if w.Not {
		op = "!="
	}
	out := w.Path + op + strings.Join(w.Values, "|")
	if w.And != nil {
		out += "&" + w.And.Attr()
	}
	return out
}

// Holds evaluates the condition against values, a reader of a field's
// current values; the server's twin of settings.js, used to shape a
// submission.
func (w *When) Holds(values func(path string) []string) bool {
	if w == nil {
		return true
	}
	cur := values(w.Path)
	if len(cur) == 0 {
		cur = []string{""}
	}
	hit := false
	for _, v := range cur {
		if slices.Contains(w.Values, v) {
			hit = true
			break
		}
	}
	if hit == w.Not {
		return false
	}
	return w.And.Holds(values)
}

// and joins two conditions; either may be nil.
func and(a, b *When) *When {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	out := *a
	out.And = and(a.And, b)
	return &out
}

// Secret describes the credentials behind a secretRef field: the Secret
// data keys the kind's consumer reads.
type Secret struct {
	// Path is the secretRef field's schema path ("secretRef",
	// "usenet.providers[].secretRef").
	Path string
	Keys []Key
	// Help replaces the Secret name input's help, for a kind whose entries
	// are not all listed here (an Indexer's are its definition's).
	Help string
}

// Key is one Secret data entry a form collects.
type Key struct {
	Key      string
	Label    string
	Help     string
	Required bool
	When     *When
}

// Ref names a source of choices: the slug of the kind whose objects fill
// a reference field's select.
type Ref string

const (
	RefQualityProfiles    Ref = "qualityprofiles"
	RefTranscodeProfiles  Ref = "transcodeprofiles"
	RefSubtitleProfiles   Ref = "subtitleprofiles"
	RefDelayProfiles      Ref = "delayprofiles"
	RefDownloadClients    Ref = "downloadclients"
	RefIndexerDefinitions Ref = "indexerdefinitions"
	RefIndexerProxies     Ref = "indexerproxies"
	RefRootFolders        Ref = "rootfolders"
)

// Choice is a selector the schema lacks: for a kind whose variant is
// which sub-object exists (an ImportList's provider), one control picks
// it. It renders as a required select named ControlName() in a section of
// its own ahead of the groups; sections and Secret keys depend on it
// through When{Path: ControlName()}; Current reads the variant off a
// stored spec (an edit, or a submission being re-rendered); Shape shapes a
// decoded spec to the chosen variant before the write, and leaves the
// spec alone for "".
type Choice struct {
	Name           string
	Label          string
	Help           string
	Options        []Option
	ReadOnlyOnEdit bool
	Current        func(spec map[string]any) string
	Shape          func(spec map[string]any, value string)
}

// ControlName is the form input a Choice posts as: "__choice.<Name>", a
// name no schema path can take, so Decode ignores it.
func (c Choice) ControlName() string { return "__choice." + c.Name }

// Choices are the options each Ref offers, listed by the page from live
// objects. A Ref with no entry renders as a text input.
type Choices map[Ref][]Option

// Option is one select choice.
type Option struct {
	Value string
	Label string
	// Class is what a live object is to a RefOptions rule: a quality
	// profile's media kind, a download client's protocol, a root folder's
	// kind.
	Class string
	// When offers the option only while it holds.
	When *When
}

// Mode is what the form is for.
type Mode string

const (
	ModeNew  Mode = "new"
	ModeEdit Mode = "edit"
)

// ControlType is how a control renders.
type ControlType string

const (
	ControlText     ControlType = "text"
	ControlTextarea ControlType = "textarea" // text that runs to a paragraph
	ControlNumber   ControlType = "number"
	ControlCheckbox ControlType = "checkbox"
	ControlSelect   ControlType = "select"
	ControlLines    ControlType = "lines"    // an array of scalars, one per line
	ControlMap      ControlType = "map"      // key/value pairs
	ControlRows     ControlType = "rows"     // an array of objects
	ControlPassword ControlType = "password" // a Secret entry, never read back
	ControlChecks   ControlType = "checks"   // an array of an enumerated string, a checkbox per value
	ControlHidden   ControlType = "hidden"   // a value the form carries and conditions read
	ControlNote     ControlType = "note"     // text only: Label and Help
)

// Form is the render tree of one kind's form.
type Form struct {
	Kind      Kind
	Mode      Mode
	Namespace string
	Name      string
	Sections  []Section
}

// Section is one rendered group.
type Section struct {
	Title    string
	Help     string
	When     *When
	Advanced bool
	Controls []Control
	// Footer is the section's footnote, as Group.Footer.
	Footer string
	// Namespace draws the namespace input in this section, on the add
	// form of a namespaced kind (More settings, not General).
	Namespace bool
	// Dynamic has the page fetch the section's content again when a field
	// changes.
	Dynamic *Dynamic
}

// Dynamic is a section whose content depends on another field's value in a
// way no condition expresses (an Indexer's settings are its definition's):
// while the field named Watch changes, the page GETs URL with the form's
// Include fields and swaps the answer in for the section's content.
type Dynamic struct {
	URL     string
	Watch   string
	Include []string
}

// Control is one rendered input.
type Control struct {
	Type        ControlType
	Name        string
	Label       string
	Help        string
	Value       string
	Checked     bool
	Required    bool
	ReadOnly    bool
	Placeholder string
	Options     []Option
	Min, Max    *float64
	Step        string
	Lines       []string
	Pairs       []Pair
	Rows        []Row
	// Template is a row's controls with "__i__" for the index, for the
	// Add button.
	Template []Control
	// Noun, on a ControlRows, is one of its rows in the singular, lower
	// case ("tier", "size limit"; "item" where the label is no plural):
	// a row's header reads "New tier" and its last row "Remove tier".
	Noun string
	// TitleField, on a ControlRows, is the last part of the name of the
	// row field whose value names a row ("name"), empty when none does:
	// the row's header reads it, live (R6-owner-tiers).
	TitleField string
	When       *When
	// Checked values of a ControlChecks.
	Values []string
	// Wide spans the control across the section's columns.
	Wide bool
	// Fill, on a ControlHidden, names an input the page fills with Value
	// when it is empty or still holds what an earlier fill put there.
	Fill string
	// KeyLabel and ValueLabel name a map's columns, each field's
	// placeholder and aria-label ("Key" and "Value" when blank).
	KeyLabel, ValueLabel string
	// Entry is how the keyboard and the check at submit treat what is
	// typed: see [Entry].
	Entry Entry
}

// Pair is one map entry.
type Pair struct {
	Key   string
	Value string
}

// Row is one element of an array of objects.
type Row struct {
	Index    int
	Controls []Control
}

// Kinds returns every kind's form definition, in the Settings page's order.
func Kinds() []Kind {
	out := make([]Kind, len(kinds))
	copy(out, kinds)
	return out
}

// Lookup finds a kind's form by its slug.
func Lookup(slug string) (Kind, bool) {
	for _, k := range kinds {
		if k.Slug == slug {
			return k, true
		}
	}
	return Kind{}, false
}

// MoreSettings titles the section of the fields no group places.
const MoreSettings = "More settings"

// NoneLabel is an optional choice's unset option, its first: the pop-up
// reads it while nothing is chosen (style guide §5.3, R3-settings-14).
const NoneLabel = "None"

// builder carries what every emit needs.
type builder struct {
	kind    Kind
	spec    map[string]any
	choices Choices
	mode    Mode
	placed  []string
	// optional is set while the emit is under an object the CRD does not
	// require (its block may be left out), and cleared under a row, which
	// exists only because the person added it: a field there is required
	// only where its block applies (R6-settings-1).
	optional bool
}

// Build renders kind's form for spec (nil for a new object).
func Build(kind Kind, root *schema.Field, spec map[string]any, choices Choices, mode Mode) *Form {
	b := &builder{kind: kind, spec: spec, choices: choices, mode: mode}
	b.placed = append(b.placed, kind.External...)
	f := &Form{Kind: kind, Mode: mode}
	if c := kind.Choice; c != nil {
		ctl := Control{Type: ControlSelect, Name: c.ControlName(), Label: c.Label, Help: c.Help, Required: true, Options: c.Options, ReadOnly: mode == ModeEdit && c.ReadOnlyOnEdit}
		if c.Current != nil {
			ctl.Value = c.Current(spec)
		}
		f.Sections = append(f.Sections, Section{Title: c.Label, Controls: []Control{ctl}})
	}
	for _, g := range kind.Groups {
		s := Section{Title: g.Title, Help: g.Help, When: g.When, Advanced: g.Advanced, Footer: g.Footer}
		for _, p := range g.Paths {
			field := root.Lookup(p)
			if field == nil {
				continue
			}
			b.placed = append(b.placed, p)
			b.optional = optionalAbove(root, p)
			s.Controls = append(s.Controls, b.emit(field, p)...)
			b.optional = false
		}
		if len(s.Controls) > 0 {
			f.Sections = append(f.Sections, s)
		}
	}
	other := Section{Title: MoreSettings, Help: "Settings most people leave as they are.", Namespace: mode == ModeNew && kind.Namespaced}
	other.Controls = b.rest(root)
	if len(other.Controls) > 0 || other.Namespace {
		f.Sections = append(f.Sections, other)
	}
	return f
}

// rest emits every field no group placed and no rule hides.
func (b *builder) rest(f *schema.Field) []Control {
	var out []Control
	for _, c := range f.Fields {
		if b.hidden(c.Path) || b.isPlaced(c.Path) {
			continue
		}
		if c.Type == schema.TypeObject && b.partlyPlaced(c.Path) {
			saved := b.optional
			b.optional = saved || !c.Required
			out = append(out, b.rest(c)...)
			b.optional = saved
			continue
		}
		out = append(out, b.emit(c, c.Path)...)
	}
	return out
}

func (b *builder) isPlaced(path string) bool {
	for _, p := range b.placed {
		if path == p || strings.HasPrefix(path, p+".") {
			return true
		}
	}
	return false
}

func (b *builder) partlyPlaced(path string) bool {
	for _, p := range b.placed {
		if strings.HasPrefix(p, path+".") {
			return true
		}
	}
	return false
}

func (b *builder) hidden(path string) bool {
	for _, h := range b.kind.Hidden {
		if path == h || strings.HasPrefix(path, h+".") {
			return true
		}
	}
	return false
}

// emit renders field f whose inputs are named from name (the schema path
// with indices filled in; f.Path keeps the "[]" form for the overlay's
// lookups).
func (b *builder) emit(f *schema.Field, name string) []Control {
	if b.hidden(f.Path) || b.external(f.Path) {
		return nil
	}
	out := b.emitField(f, name)
	if w, ok := b.kind.Only[f.Path]; ok {
		for i := range out {
			out[i].When = and(w, out[i].When)
		}
	}
	return out
}

func (b *builder) external(path string) bool {
	for _, e := range b.kind.External {
		if path == e || strings.HasPrefix(path, e+".") {
			return true
		}
	}
	return false
}

func (b *builder) emitField(f *schema.Field, name string) []Control {
	switch f.Type {
	case schema.TypeObject:
		if s := b.secretFor(f.Path); s != nil {
			return b.secret(f, name, s)
		}
		saved := b.optional
		b.optional = saved || !f.Required
		var out []Control
		for _, c := range f.Fields {
			out = append(out, b.emit(c, name+"."+c.Name)...)
		}
		b.optional = saved
		return out
	case schema.TypeArray:
		if f.Items.Type == schema.TypeObject {
			return []Control{b.rows(f, name)}
		}
		if len(f.Items.Enum) > 0 && slices.Contains(b.kind.Checks, f.Path) {
			c := b.control(f, name, ControlChecks)
			for _, e := range f.Items.Enum {
				c.Options = append(c.Options, Option{Value: e, Label: b.enumLabel(f.Path, e), When: b.kind.OptionsWhen[f.Path][e]})
			}
			for _, v := range asSlice(b.value(name)) {
				c.Values = append(c.Values, format(v))
			}
			return []Control{c}
		}
		c := b.control(f, name, ControlLines)
		for _, v := range asSlice(b.value(name)) {
			c.Lines = append(c.Lines, format(v))
		}
		return []Control{c}
	case schema.TypeMap:
		c := b.control(f, name, ControlMap)
		c.KeyLabel, c.ValueLabel = "Key", "Value"
		if l, ok := b.kind.MapLabels[f.Path]; ok {
			c.KeyLabel, c.ValueLabel = l[0], l[1]
		}
		if m, ok := b.value(name).(map[string]any); ok {
			keys := make([]string, 0, len(m))
			for k := range m {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				c.Pairs = append(c.Pairs, Pair{Key: k, Value: format(m[k])})
			}
		}
		return []Control{c}
	case schema.TypeBoolean:
		c := b.control(f, name, ControlCheckbox)
		v := b.value(name)
		if v == nil {
			v = f.Default
		}
		c.Checked, _ = v.(bool)
		return []Control{c}
	case schema.TypeInteger, schema.TypeNumber:
		c := b.control(f, name, ControlNumber)
		c.Min, c.Max = f.Minimum, f.Maximum
		if f.Type == schema.TypeInteger {
			c.Step = "1"
		} else {
			c.Step = "any"
		}
		c.Value = format(b.value(name))
		return []Control{c}
	default:
		c := b.control(f, name, ControlText)
		if slices.Contains(b.kind.Multiline, f.Path) {
			c.Type = ControlTextarea
		}
		c.Value = format(b.value(name))
		if ref, ok := b.kind.Refs[f.Path]; ok {
			if opts := b.choices[ref]; len(opts) > 0 {
				c.Type = ControlSelect
				// One unset presentation (R3-settings-14): an optional
				// choice's first option is "None"; a required one has none
				// and reads "Choose…" until chosen.
				c.Options = nil
				if !c.Required {
					c.Options = []Option{{Value: "", Label: NoneLabel}}
				}
				rule := b.kind.RefOptions[f.Path]
				for _, o := range opts {
					if rule != nil {
						o.When = rule(o.Class)
					}
					c.Options = append(c.Options, o)
				}
			}
		} else if len(f.Enum) > 0 {
			c.Type = ControlSelect
			if !c.Required {
				c.Options = append(c.Options, Option{Value: "", Label: NoneLabel})
			}
			for _, e := range f.Enum {
				c.Options = append(c.Options, Option{Value: e, Label: b.enumLabel(f.Path, e), When: b.kind.OptionsWhen[f.Path][e]})
			}
		}
		return []Control{c}
	}
}

func (b *builder) control(f *schema.Field, name string, t ControlType) Control {
	c := Control{Type: t, Name: name, Label: b.label(f), Help: b.help(f), Required: b.required(f)}
	c.Entry = b.entry(f, t)
	if f.Default != nil && t != ControlCheckbox {
		c.Placeholder = format(f.Default)
	} else if p, ok := b.kind.Placeholders[f.Path]; ok && t != ControlCheckbox {
		c.Placeholder = p
	}
	if b.mode == ModeEdit {
		for _, p := range b.kind.ReadOnlyOnEdit {
			if f.Path == p {
				c.ReadOnly = true
			}
		}
	}
	return c
}

// required is whether a control is required (the required attribute, the
// red asterisk, aria-required): its field is required and its block applies,
// that is no object between it and the spec root (or its row) is optional.
// A field the kind draws only while a condition holds (Kind.Only) keeps its
// own: it is drawn, and so required, only while its block applies, and a
// hidden input is disabled (R6-settings-1, -2).
func (b *builder) required(f *schema.Field) bool {
	if !f.Required {
		return false
	}
	if !b.optional {
		return true
	}
	_, only := b.kind.Only[f.Path]
	return only
}

// optionalAbove is whether an object the CRD does not require lies between
// the spec root (or the nearest row) and the field at path.
func optionalAbove(root *schema.Field, path string) bool {
	segs := strings.Split(path, ".")
	optional := false
	cur := root
	for _, seg := range segs[:len(segs)-1] {
		if cur = cur.Lookup(seg); cur == nil {
			return false
		}
		switch {
		case cur.Type == schema.TypeArray:
			optional = false
			if cur = cur.Items; cur == nil {
				return false
			}
		case !cur.Required:
			optional = true
		}
	}
	return optional
}

func (b *builder) label(f *schema.Field) string {
	if l, ok := b.kind.Labels[f.Path]; ok {
		return l
	}
	return Humanize(f.Name)
}

func (b *builder) secretFor(path string) *Secret {
	for i := range b.kind.Secrets {
		if b.kind.Secrets[i].Path == path {
			return &b.kind.Secrets[i]
		}
	}
	return nil
}

// secret renders a secretRef: its name, then a password input per entry
// the consumer reads, named "__secret.<ref path>.<key>" so the handler can
// tell them from spec fields; a stored value is never read back.
func (b *builder) secret(f *schema.Field, name string, s *Secret) []Control {
	nameField := f.Lookup("name")
	// Never required: the handler names the Secret after the object when
	// the input is blank and any entry is given.
	c := Control{
		Type: ControlText, Name: name + ".name", Label: b.label(f),
		Help:  "The Secret the entries below are kept in; created or updated from them. Leave blank to name it after this object.",
		Entry: Entry{Technical: true},
	}
	if s.Help != "" {
		c.Help = s.Help
	}
	if nameField != nil {
		c.Value = format(b.value(name + ".name"))
	}
	out := []Control{c}
	for _, k := range s.Keys {
		out = append(out, Control{Type: ControlPassword, Name: "__secret." + name + "." + k.Key, Label: k.Label, Help: k.Help, Required: k.Required, When: k.When})
	}
	return out
}

// rows renders an array of objects: a row per element and a template. A
// row counts as the root: it exists only because the person added it.
func (b *builder) rows(f *schema.Field, name string) Control {
	c := b.control(f, name, ControlRows)
	optional := b.optional
	b.optional = false
	defer func() { b.optional = optional }()
	for i := range asSlice(b.value(name)) {
		row := Row{Index: i}
		for _, child := range f.Items.Fields {
			row.Controls = append(row.Controls, b.emit(child, fmt.Sprintf("%s.%d.%s", name, i, child.Name))...)
		}
		c.Rows = append(c.Rows, row)
	}
	saved := b.spec
	b.spec = nil
	for _, child := range f.Items.Fields {
		c.Template = append(c.Template, b.emit(child, name+".__i__."+child.Name)...)
	}
	b.spec = saved
	c.Noun = RowNoun(c.Label)
	c.TitleField = rowTitleField(name+".__i__.", c.Noun, c.Template)
	return c
}

// RowNoun is one row of a list labelled label, in the singular and lower
// case: "Tiers" is "tier", "Bitrate limits (bytes/s)" "bitrate limit",
// "Categories" "category"; a label that is no plural is "item".
func RowNoun(label string) string {
	if i := strings.Index(label, " ("); i > 0 {
		label = label[:i]
	}
	label = strings.TrimSpace(label)
	var noun string
	switch {
	case strings.HasSuffix(label, "ies") && len(label) > 3:
		noun = label[:len(label)-3] + "y"
	case strings.HasSuffix(label, "s") && !strings.HasSuffix(label, "ss") && len(label) > 1:
		noun = label[:len(label)-1]
	default:
		return "item"
	}
	words := strings.Fields(noun)
	for i, w := range words {
		if strings.ToUpper(w) != w { // an acronym keeps its capitals
			words[i] = strings.ToLower(w)
		}
	}
	return strings.Join(words, " ")
}

// rowTitleField is the row field that names a row: its "name", else the
// field named as the row is (a language's "language"), else its first
// required text or number; "" when none is.
func rowTitleField(prefix, noun string, template []Control) string {
	leaf := func(c Control) string {
		if !strings.HasPrefix(c.Name, prefix) {
			return ""
		}
		l := strings.TrimPrefix(c.Name, prefix)
		if strings.Contains(l, ".") {
			return "" // a nested object's field
		}
		return l
	}
	camel := strings.ReplaceAll(noun, " ", "")
	for _, want := range []string{"name", camel} {
		for _, c := range template {
			if l := leaf(c); l != "" && strings.EqualFold(l, want) && (c.Type == ControlText || c.Type == ControlNumber) {
				return l
			}
		}
	}
	for _, c := range template {
		if l := leaf(c); l != "" && c.Required && (c.Type == ControlText || c.Type == ControlNumber) {
			return l
		}
	}
	return ""
}

// value reads the spec at a dotted name, indexing arrays by number.
func (b *builder) value(name string) any {
	var cur any = b.spec
	if b.spec == nil {
		return nil
	}
	for _, seg := range strings.Split(name, ".") {
		switch v := cur.(type) {
		case map[string]any:
			cur = v[seg]
		case []any:
			i, err := strconv.Atoi(seg)
			if err != nil || i < 0 || i >= len(v) {
				return nil
			}
			cur = v[i]
		default:
			return nil
		}
		if cur == nil {
			return nil
		}
	}
	return cur
}

func asSlice(v any) []any {
	s, _ := v.([]any)
	return s
}

// format renders a spec value for an input.
func format(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case int:
		return strconv.Itoa(x)
	case int32:
		return strconv.FormatInt(int64(x), 10)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	default:
		return fmt.Sprint(x)
	}
}

func firstSentence(s string) string {
	s = strings.ReplaceAll(strings.TrimSpace(s), "\n", " ")
	for from := 0; ; {
		i := strings.Index(s[from:], ". ")
		if i < 0 {
			return s
		}
		i += from
		// "e.g. " and "i.e. " end no sentence.
		if strings.HasSuffix(s[:i], "e.g") || strings.HasSuffix(s[:i], "i.e") {
			from = i + 2
			continue
		}
		return s[:i+1]
	}
}

// acronyms are the field-name words rendered in capitals.
var acronyms = map[string]bool{
	"api": true, "url": true, "tls": true, "dht": true, "pex": true, "id": true, "uid": true, "rss": true, "crf": true,
	"hdr": true, "cq": true, "qsv": true, "nvenc": true, "hi": true, "ass": true, "pgs": true, "vip": true, "cc": true,
	"sdh": true, "ip": true, "ttl": true, "aq": true, "rc": true, "gpu": true, "cpu": true, "vmaf": true, "gss": true,
	"nzb": true, "nntp": true, "mb": true,
}

// Humanize turns a JSON field name into a label: camelCase split into
// words, a trailing Ref dropped, acronyms in capitals, the first word
// capitalised.
func Humanize(name string) string {
	name = strings.TrimSuffix(name, "Ref")
	var words []string
	var cur []rune
	runes := []rune(name)
	for i, r := range runes {
		if i > 0 {
			prev := runes[i-1]
			startsWord := unicode.IsUpper(r) && (unicode.IsLower(prev) || unicode.IsDigit(prev) ||
				(unicode.IsUpper(prev) && i+1 < len(runes) && unicode.IsLower(runes[i+1])))
			if startsWord {
				words = append(words, string(cur))
				cur = nil
			}
		}
		cur = append(cur, r)
	}
	if len(cur) > 0 {
		words = append(words, string(cur))
	}
	for i, w := range words {
		letters := strings.Map(func(r rune) rune {
			if unicode.IsDigit(r) {
				return -1
			}
			return r
		}, w)
		switch {
		case acronyms[strings.ToLower(letters)]:
			words[i] = strings.ToUpper(w)
		case strings.ToUpper(w) == w && len(letters) > 1:
			// an acronym the camel split found ("DHT", "URL")
		case i == 0:
			words[i] = strings.ToUpper(w[:1]) + strings.ToLower(w[1:])
		default:
			words[i] = strings.ToLower(w)
		}
	}
	return strings.Join(words, " ")
}

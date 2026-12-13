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

package ui

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/mediactl/clustarr/pkg/cardigann"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/actions"
	"github.com/mediactl/clustarr/ui/forms"
	"github.com/mediactl/clustarr/ui/schema"
	"github.com/mediactl/clustarr/ui/views"
)

// This file is the Settings page's add, edit and delete (settings CRUD
// design, docs/superpowers/specs/2026-09-24-settings-crud-design.md), over
// the data service (ADR-0028). A form is the kind's form as the service
// serves it (ui/schema over GetSettingsForm: the kind's settings, each
// paired with its message's field) arranged by its overlay (ui/forms); a
// submission is decoded by the same tree, completed by the overlay, its
// credentials written to Secrets, and sent as the kind's message -- the
// whole of it to create, the settings it changed by an update mask to
// edit (ui/actions). The service validates; a refusal re-renders the form
// with what was typed and the message.
//
// Routes use a verb-first shape (/settings/new/{kind},
// /settings/edit/{kind}/{namespace}/{name}, /settings/delete/...), with
// "-" for a cluster-scoped kind's namespace, so they never collide with
// the cards' quick forms at /settings/{kind}/{namespace}/{name}. A
// namespaced kind's namespace is the data service's: any other names
// nothing the ui can reach.

// clusterScopedNamespace is the namespace segment of a cluster-scoped kind.
const clusterScopedNamespace = "-"

// formTTL is how long a served form is kept before it is asked for again,
// so a manager that changes a kind's settings is followed within it.
const formTTL = 5 * time.Minute

// servedForm is a kind's form as the service served it, and when.
type servedForm struct {
	root *schema.Field
	at   time.Time
}

// errNoSettingsKind is a route naming no settings kind.
var errNoSettingsKind = errors.New("no such settings kind")

// formKind resolves a route's kind slug to its form definition and the
// tree of its served form.
func (s *Server) formKind(ctx context.Context, slug string) (forms.Kind, *schema.Field, error) {
	k, ok := forms.Lookup(slug)
	if !ok {
		return forms.Kind{}, nil, fmt.Errorf("%w: %q", errNoSettingsKind, slug)
	}
	if v, ok := s.settingsForms.Load(slug); ok {
		if f, _ := v.(servedForm); time.Since(f.at) < formTTL {
			return k, f.root, nil
		}
	}
	if s.opts.Data == nil {
		return k, nil, fmt.Errorf("the %s form: %w", k.Singular, actions.ErrNoWriter)
	}
	form, err := s.opts.Data.SettingsForms.GetSettingsForm(ctx, &pb.GetSettingsFormRequest{Kind: k.Message})
	if err != nil {
		return k, nil, fmt.Errorf("the %s form: %w", k.Singular, err)
	}
	root := schema.FromForm(form)
	s.settingsForms.Store(slug, servedForm{root: root, at: time.Now()})
	return k, root, nil
}

// routeForm is formKind for a handler: false, and the answer written --
// not found for no kind, the action error for no data service, the
// failure for a form not served -- when there is none.
func (s *Server) routeForm(w http.ResponseWriter, r *http.Request, slug string) (forms.Kind, *schema.Field, bool) {
	k, root, err := s.formKind(r.Context(), slug)
	switch {
	case errors.Is(err, errNoSettingsKind):
		notFound(w, r)
		return k, nil, false
	case errors.Is(err, actions.ErrNoWriter):
		s.finishActionWith(w, r, err, "")
		return k, nil, false
	case err != nil:
		serverError(w, r, "read the "+k.Singular+" form", err)
		return k, nil, false
	}
	return k, root, true
}

// formNamespace is the namespace a form of k shows: the data service's
// for a namespaced kind.
func (s *Server) formNamespace(k forms.Kind) string {
	if k.Namespaced {
		return s.opts.Namespace
	}
	return ""
}

func formAction(k forms.Kind, namespace, name string) (action, deleteAction string) {
	ns := namespace
	if !k.Namespaced || ns == "" {
		ns = clusterScopedNamespace
	}
	return fmt.Sprintf("/settings/edit/%s/%s/%s", k.Slug, ns, name), fmt.Sprintf("/settings/delete/%s/%s/%s", k.Slug, ns, name)
}

// getConfigSpec reads the kind's one named name as the spec the form and
// its diff work on: its message, by the form's tree.
func (s *Server) getConfigSpec(ctx context.Context, k forms.Kind, root *schema.Field, name string) (map[string]any, error) {
	m, err := s.opts.Actions.GetConfig(ctx, k.ConfigKind, name)
	if err != nil {
		return nil, err
	}
	return schema.ToSpec(root, m.ProtoReflect()), nil
}

// configMessage is spec as the kind's message, by the form's tree.
func (s *Server) configMessage(k forms.Kind, root *schema.Field, spec map[string]any) (proto.Message, error) {
	m := s.opts.Actions.NewConfig(k.ConfigKind)
	if m == nil {
		return nil, actions.ErrNoWriter
	}
	if err := schema.FromSpec(root, spec, m.ProtoReflect()); err != nil {
		return nil, fmt.Errorf("%w: %w", actions.ErrInvalid, err)
	}
	return m, nil
}

// choices lists the objects the kind's reference fields choose from.
func (s *Server) choices(ctx context.Context, k forms.Kind) forms.Choices {
	if s.opts.Data == nil || len(k.Refs) == 0 {
		return nil
	}
	out := forms.Choices{}
	for _, ref := range k.Refs {
		if _, done := out[ref]; done {
			continue
		}
		out[ref] = s.listChoices(ctx, ref)
	}
	return out
}

func (s *Server) listChoices(ctx context.Context, ref forms.Ref) []forms.Option {
	var opts []forms.Option
	name := func(id string) { opts = append(opts, forms.Option{Value: id, Label: id}) }
	// An option's Class is what a kind's RefOptions rule offers it by, in
	// the settings' own words: a profile's media kind, a client's protocol,
	// a root folder's kind.
	switch ref {
	case forms.RefQualityProfiles:
		for _, qp := range s.qualityProfiles(ctx) {
			opts = append(opts, forms.Option{Value: qp.GetId(), Label: qp.GetId(), Class: camel(qp.GetMediaKind())})
		}
	case forms.RefTranscodeProfiles:
		for _, tp := range s.listTranscodeProfiles(ctx) {
			name(tp.GetId())
		}
	case forms.RefSubtitleProfiles:
		for _, sp := range s.listSubtitleProfiles(ctx) {
			name(sp.GetId())
		}
	case forms.RefDownloadClients:
		for _, dc := range s.listDownloadClients(ctx) {
			protocol := camel(dc.GetProtocol())
			opts = append(opts, forms.Option{Value: dc.GetId(), Label: dc.GetId() + " (" + protocol + ")", Class: protocol})
		}
	case forms.RefRootFolders:
		for _, rf := range s.rootFoldersOf(ctx, pb.RootFolderKind_ROOT_FOLDER_KIND_UNSPECIFIED) {
			opts = append(opts, forms.Option{Value: rf.GetId(), Label: rf.GetId() + " (" + rf.GetPath() + ")", Class: camel(rf.GetKind())})
		}
	case forms.RefDelayProfiles:
		for _, dp := range s.listDelayProfiles(ctx) {
			name(dp.GetId())
		}
	case forms.RefIndexerProxies:
		for _, p := range s.listIndexerProxies(ctx) {
			name(p.GetId())
		}
	case forms.RefIndexerDefinitions:
		opts = definitionOptions(s.listIndexerDefinitions(ctx))
	}
	sortChoices(opts)
	return opts
}

// sortChoices orders choices by their labels, as a menu lists them.
func sortChoices(opts []forms.Option) {
	sort.Slice(opts, func(i, j int) bool { return strings.ToLower(opts[i].Label) < strings.ToLower(opts[j].Label) })
}

// definitionOptions offer each definition by its own id under its name
// alone: the Picker sheet says its language and privacy beside it
// (definitionHints), and the pop-up row shows this label.
func definitionOptions(defs []*pb.IndexerDefinition) []forms.Option {
	opts := make([]forms.Option, 0, len(defs))
	for _, d := range defs {
		st := d.GetState()
		opts = append(opts, forms.Option{Value: cmp.Or(st.GetId(), d.GetId()), Label: cmp.Or(st.GetName(), d.GetId())})
	}
	return opts
}

// formSubmission is what a posted form decoded to, kept for a re-render.
type formSubmission struct {
	namespace, name string
	spec            map[string]any
}

// formPage builds the form's view: the render tree for the kind over
// sub's values, where it posts, and after a rejected submission what went
// wrong.
func (s *Server) formPage(r *http.Request, k forms.Kind, root *schema.Field, mode forms.Mode, sub formSubmission, err error) (views.FormPage, int) {
	form := forms.Build(k, root, sub.spec, s.choices(r.Context(), k), mode)
	s.decorateForm(r.Context(), k, form, sub.spec)
	page := views.FormPage{
		Form:      form,
		Namespace: sub.namespace,
		Name:      sub.name,
		ReturnTo:  returnPath(r),
	}
	if mode == forms.ModeNew {
		page.Action = "/settings/new/" + k.Slug
	} else {
		page.Action, page.DeleteAction = formAction(k, sub.namespace, sub.name)
		page.ReadOnly = builtIn(sub.spec)
	}
	status := http.StatusOK
	if err != nil {
		page.ErrorCode, status = actionErrorCode(err)
		page.Error = strings.TrimPrefix(err.Error(), "actions: ")
		logging.FromContext(r.Context()).Error("settings form rejected", "kind", k.Kind, "err", err, "code", page.ErrorCode)
	}
	return page, status
}

// builtIn reports whether a stored spec is a built-in one (a quality
// profile the chart ships): its CEL rule refuses every change, so its sheet
// is read-only (R3-settings-5).
func builtIn(spec map[string]any) bool {
	b, _ := spec["builtIn"].(bool)
	return b
}

// renderForm answers a settings form (owner, 2026-11-17: adding or
// modifying configuration happens within a modal). To htmx it is the
// dialog for the modal region on a GET, and on a rejected save the form
// alone, 200, which replaces itself inside the open dialog with the
// person's values and the reason. A direct navigation to a form's URL is
// redirected to its host page -- the form's "return", else the Settings
// page -- with the dialog's address, where modal.js opens it. A plain form
// post (no script) that is rejected gets the form on a page, with the
// failure's status.
func (s *Server) renderForm(w http.ResponseWriter, r *http.Request, k forms.Kind, root *schema.Field, mode forms.Mode, sub formSubmission, err error) {
	if r.Method == http.MethodGet && !isHTMX(r) {
		host := returnPath(r)
		if host == "" {
			host = "/settings"
		}
		redirectToModal(w, r, host)
		return
	}
	page, status := s.formPage(r, k, root, mode, sub, err)
	switch {
	case r.Method == http.MethodGet:
		s.renderModal(w, r, views.SettingsDialog(page))
	case isHTMX(r):
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if renderErr := views.SettingsDialogForm(page).Render(r.Context(), w); renderErr != nil {
			logging.FromContext(r.Context()).Error("render settings form", "err", renderErr)
		}
	default:
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
		if renderErr := views.SettingsFormPage(page).Render(r.Context(), w); renderErr != nil {
			logging.FromContext(r.Context()).Error("render settings form", "err", renderErr)
		}
	}
}

// handleSettingsNew renders an empty form for the kind.
func (s *Server) handleSettingsNew(w http.ResponseWriter, r *http.Request) {
	k, root, ok := s.routeForm(w, r, r.PathValue("kind"))
	if !ok {
		return
	}
	s.renderForm(w, r, k, root, forms.ModeNew, formSubmission{namespace: s.formNamespace(k)}, nil)
}

// editTarget is the name of the kind's one an edit, a definition or a
// delete route names, and false -- the answer written -- for one the ui
// cannot reach.
func (s *Server) editTarget(w http.ResponseWriter, r *http.Request, k forms.Kind, namespace string) (string, bool) {
	name, err := s.configName(k.ConfigKind, namespace, r.PathValue("name"))
	if err != nil {
		notFound(w, r)
		return "", false
	}
	return name, true
}

// handleSettingsEdit renders the form filled from the kind's one.
func (s *Server) handleSettingsEdit(w http.ResponseWriter, r *http.Request) {
	k, root, ok := s.routeForm(w, r, r.PathValue("kind"))
	if !ok {
		return
	}
	name, ok := s.editTarget(w, r, k, r.PathValue("namespace"))
	if !ok {
		return
	}
	spec, err := s.getConfigSpec(r.Context(), k, root, name)
	if err != nil {
		if errors.Is(err, actions.ErrNotFound) {
			notFound(w, r)
			return
		}
		serverError(w, r, "read the "+k.Singular, err)
		return
	}
	s.renderForm(w, r, k, root, forms.ModeEdit, formSubmission{namespace: s.formNamespace(k), name: name, spec: spec}, nil)
}

// decodeSubmission turns the posted form into the object's name and spec:
// the tree types it, the overlay completes it. A new one is the data
// service's namespace's; a form that names another is refused.
func (s *Server) decodeSubmission(r *http.Request, k forms.Kind, root *schema.Field, mode forms.Mode, name string) (formSubmission, error) {
	if err := r.ParseForm(); err != nil {
		return formSubmission{}, fmt.Errorf("%w: %w", actions.ErrInvalid, err)
	}
	sub := formSubmission{namespace: s.formNamespace(k), name: name}
	if mode == forms.ModeNew {
		sub.name = strings.TrimSpace(r.PostForm.Get("__name"))
		if ns := strings.TrimSpace(r.PostForm.Get("__namespace")); k.Namespaced && ns != "" && ns != sub.namespace {
			sub.spec = map[string]any{}
			return sub, fmt.Errorf("%w: settings are kept in namespace %s, not %s", actions.ErrInvalid, sub.namespace, ns)
		}
	}
	spec, err := schema.Decode(root, r.PostForm)
	if err != nil {
		sub.spec = map[string]any{}
		return sub, fmt.Errorf("%w: %w", actions.ErrInvalid, err)
	}
	if k.Choice != nil && k.Choice.Shape != nil {
		k.Choice.Shape(spec, r.PostForm.Get(k.Choice.ControlName()))
	}
	if k.Ensure != nil {
		k.Ensure(spec)
	}
	sub.spec = spec
	return sub, nil
}

// indexersSlug is the one kind whose form has a section the server fills
// from another object: an Indexer's settings are its definition's.
const indexersSlug = "indexers"

// definitionOf finds the Cardigann definition an Indexer spec names -- by
// spec.definition (a definition's id, or an id it replaces) or by
// spec.definitionRef (an IndexerDefinition's name) -- and parses its
// document, read whole from the data service. nil when none is named, none
// is found or the document does not load: the form then draws the settings
// as a free table.
func (s *Server) definitionOf(ctx context.Context, id, ref string) (*cardigann.Definition, forms.DefinitionInfo) {
	if s.opts.Data == nil || (id == "" && ref == "") {
		return nil, forms.DefinitionInfo{}
	}
	// A definition's own id wins over an id another one replaces.
	var found, replaced *pb.IndexerDefinition
	for _, d := range s.listIndexerDefinitions(ctx) {
		st := d.GetState()
		if id == "" {
			if d.GetId() == ref {
				found = d
				break
			}
			continue
		}
		if st.GetId() == id || (st.GetId() == "" && d.GetId() == id) {
			found = d
			break
		}
		if replaced == nil && slices.Contains(st.GetReplaces(), id) {
			replaced = d
		}
	}
	if found == nil {
		found = replaced
	}
	if found == nil {
		return nil, forms.DefinitionInfo{}
	}
	// A list may carry definitions without their documents; one is read
	// whole.
	whole, err := s.opts.Data.IndexerDefinitions.GetIndexerDefinition(ctx, &pb.GetIndexerDefinitionRequest{Id: found.GetId()})
	if err != nil {
		logging.FromContext(ctx).Error("read indexer definition", "definition", found.GetId(), "err", err)
		return nil, forms.DefinitionInfo{}
	}
	def, err := cardigann.Load([]byte(whole.GetYaml()))
	if err != nil {
		logging.FromContext(ctx).Warn("indexer definition does not load", "definition", found.GetId(), "err", err)
		return nil, forms.DefinitionInfo{}
	}
	info := forms.DefinitionInfo{Protocol: camel(found.GetState().GetProtocol()), Privacy: camel(found.GetState().GetType())}
	if info.Protocol == "" {
		info.Protocol = "torrent" // every Cardigann definition is a torrent site's
	}
	return def, info
}

// specSettings reads a spec map's settings as strings.
func specSettings(spec map[string]any) map[string]string {
	m, _ := spec["settings"].(map[string]any)
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = fmt.Sprint(v)
	}
	return out
}

func specString(spec map[string]any, key string) string {
	v, _ := spec[key].(string)
	return v
}

// decorateForm adds what the overlay cannot derive from the schema: the
// Indexer form's Definition section, after the sections that choose it.
func (s *Server) decorateForm(ctx context.Context, k forms.Kind, form *forms.Form, spec map[string]any) {
	if k.Slug != indexersSlug {
		return
	}
	id := specString(spec, "definition")
	def, info := s.definitionOf(ctx, id, specString(spec, "definitionRef"))
	section := forms.DefinitionSection(def, info, specSettings(spec))
	section.Controls = withMissingNote(section.Controls, id, def)
	at := 0
	for i, sec := range form.Sections {
		if sec.Title == "Indexer" || sec.Title == "Generic Newznab/Torznab" {
			at = i + 1
		}
	}
	form.Sections = slices.Insert(form.Sections, at, section)
}

// withMissingNote says so when a definition is named and none was found.
func withMissingNote(controls []forms.Control, id string, def *cardigann.Definition) []forms.Control {
	if id == "" || def != nil {
		return controls
	}
	return append(controls, forms.MissingDefinitionNote(id))
}

// handleSettingsDefinition answers the Indexer form's Definition section
// for the definition its select now names: the section's content alone,
// which the page swaps in (forms.Dynamic). An existing indexer's stored
// settings fill the fields the new definition also declares.
func (s *Server) handleSettingsDefinition(w http.ResponseWriter, r *http.Request) {
	k, root, ok := s.routeForm(w, r, indexersSlug)
	if !ok {
		return
	}
	q := r.URL.Query()
	settings := map[string]string{}
	if name, err := s.configName(k.ConfigKind, strings.TrimSpace(q.Get("__namespace")), strings.TrimSpace(q.Get("__name"))); err == nil {
		if spec, err := s.getConfigSpec(r.Context(), k, root, name); err == nil {
			settings = specSettings(spec)
		}
	}
	id := strings.TrimSpace(q.Get("definition"))
	def, info := s.definitionOf(r.Context(), id, "")
	controls := withMissingNote(forms.DefinitionControls(def, info, settings), id, def)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.FormControls(controls).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render definition section", "err", err)
	}
}

// handleSettingsChoices answers a long choice's Picker sheet (style guide
// §4.5.4 Picker; R1-settings-2, 2026-12-08): a settings select of more
// than views.PickerOver options is a pop-up row whose press loads this
// into the form sheet's #settings-picker. The choices are the ones the
// kind's form builds for the field; "current" is the value the form holds,
// checked.
func (s *Server) handleSettingsChoices(w http.ResponseWriter, r *http.Request) {
	k, root, ok := s.routeForm(w, r, r.PathValue("kind"))
	if !ok {
		return
	}
	ctx := r.Context()
	name := r.PathValue("field")
	// Only this field's live objects are listed (the form lists every
	// reference's), a definition list once for its options and its hints.
	var (
		choices forms.Choices
		hints   map[string]string
	)
	switch ref, isRef := k.Refs[name]; {
	case ref == forms.RefIndexerDefinitions:
		defs := s.listIndexerDefinitions(ctx)
		opts := definitionOptions(defs)
		sortChoices(opts)
		choices, hints = forms.Choices{ref: opts}, definitionHints(defs)
	case isRef:
		choices = forms.Choices{ref: s.listChoices(ctx, ref)}
	}
	form := forms.Build(k, root, nil, choices, forms.ModeNew)
	c, found := formControl(form, name)
	if !found || c.Type != forms.ControlSelect {
		notFound(w, r)
		return
	}
	p := views.SettingsPicker{Name: name, Label: c.Label, Current: r.URL.Query().Get("current")}
	for _, o := range c.Options {
		// One unset presentation (R3-settings-14): an optional field's
		// unset choice is its first row, "None"; a required field has no
		// such row and its pop-up row reads "Choose…" until chosen.
		if o.Value == "" && c.Required {
			continue
		}
		name := cmp.Or(o.Label, o.Value)
		if o.Value == "" {
			name = forms.NoneLabel
		}
		p.Choices = append(p.Choices, views.PickerChoice{Value: o.Value, Name: name, Hint: hints[o.Value], When: o.When})
	}
	s.renderModal(w, r, views.SettingsPickerSheet(p))
}

// formControl finds the form's top-level control named name.
func formControl(form *forms.Form, name string) (forms.Control, bool) {
	for _, sec := range form.Sections {
		for _, c := range sec.Controls {
			if c.Name == name {
				return c, true
			}
		}
	}
	return forms.Control{}, false
}

// definitionHints are what a Picker row says beside a definition's name:
// its language and privacy ("en-US · Public"), by the id it is offered by.
func definitionHints(defs []*pb.IndexerDefinition) map[string]string {
	out := make(map[string]string, len(defs))
	for _, d := range defs {
		st := d.GetState()
		var parts []string
		if l := st.GetLanguage(); l != "" {
			parts = append(parts, l)
		}
		if t := privacyWord(st.GetType()); t != "" {
			parts = append(parts, t)
		}
		out[cmp.Or(st.GetId(), d.GetId())] = strings.Join(parts, " · ")
	}
	return out
}

// privacyWord is a definition's privacy as the picker says it.
func privacyWord(t pb.DefinitionType) string {
	if t == pb.DefinitionType_DEFINITION_TYPE_SEMI_PRIVATE {
		return "Semi-Private"
	}
	return word(t)
}

// pruneDefaults drops from a decoded Indexer spec the settings that only
// restate its definition's defaults (forms.PruneDefinitionDefaults).
func (s *Server) pruneDefaults(ctx context.Context, k forms.Kind, spec map[string]any) {
	if k.Slug != indexersSlug {
		return
	}
	settings, _ := spec["settings"].(map[string]any)
	if len(settings) == 0 {
		return
	}
	def, _ := s.definitionOf(ctx, specString(spec, "definition"), specString(spec, "definitionRef"))
	forms.PruneDefinitionDefaults(def, settings)
	if len(settings) == 0 {
		delete(spec, "settings")
	}
}

// secretWrite is one Secret a form fills: its name and the entries typed
// into it.
type secretWrite struct {
	name string
	data map[string]string
}

// planSecrets collects every credential the form carried ("__secret.<ref
// path>.<key>", non-blank only) by the secretRef it belongs to, names each
// Secret -- the secretRef's own name, else one after the object -- and
// points the spec's secretRef at it. It writes nothing; writeSecrets does,
// once the object's write has been checked.
func planSecrets(k forms.Kind, values url.Values, spec map[string]any, name string) []secretWrite {
	groups := map[string]map[string]string{}
	for key, vs := range values {
		rest, ok := strings.CutPrefix(key, "__secret.")
		if !ok {
			continue
		}
		i := strings.LastIndex(rest, ".")
		if i <= 0 {
			continue
		}
		refName, entry := rest[:i], rest[i+1:]
		if !secretPathKnown(k, refName) {
			continue
		}
		v := ""
		for j := len(vs) - 1; j >= 0 && v == ""; j-- {
			v = strings.TrimSpace(vs[j])
		}
		if v == "" {
			continue
		}
		if groups[refName] == nil {
			groups[refName] = map[string]string{}
		}
		groups[refName][entry] = v
	}
	refs := make([]string, 0, len(groups))
	for refName := range groups {
		refs = append(refs, refName)
	}
	sort.Strings(refs)
	out := make([]secretWrite, 0, len(refs))
	for _, refName := range refs {
		secretName := strings.TrimSpace(values.Get(refName + ".name"))
		if secretName == "" {
			secretName = defaultSecretName(name, refName, values)
		}
		setPath(spec, refName+".name", secretName)
		out = append(out, secretWrite{name: secretName, data: groups[refName]})
	}
	return out
}

// writeSecrets stores each planned Secret, beside the settings. Nothing is
// read back, and a Secret the ui did not create is refused
// (actions.ErrSecretNotFromUI).
func (s *Server) writeSecrets(ctx context.Context, writes []secretWrite) error {
	for _, sw := range writes {
		if err := s.opts.Actions.WriteSecret(ctx, sw.name, sw.data); err != nil {
			return err
		}
	}
	return nil
}

// secretPathKnown reports whether refName (indices filled in) is one of
// the kind's declared secretRef paths.
func secretPathKnown(k forms.Kind, refName string) bool {
	var segs []string
	for _, seg := range strings.Split(refName, ".") {
		if _, err := strconv.Atoi(seg); err == nil && len(segs) > 0 {
			segs[len(segs)-1] += "[]"
			continue
		}
		segs = append(segs, seg)
	}
	path := strings.Join(segs, ".")
	for _, sec := range k.Secrets {
		if sec.Path == path {
			return true
		}
	}
	return false
}

// defaultSecretName names a Secret after the object and, for a secretRef
// inside a row, the row's own name (or its index).
func defaultSecretName(object, refName string, values url.Values) string {
	base := object
	segs := strings.Split(refName, ".")
	for i, seg := range segs {
		if _, err := strconv.Atoi(seg); err != nil {
			continue
		}
		rowName := strings.TrimSpace(values.Get(strings.Join(segs[:i+1], ".") + ".name"))
		if rowName == "" {
			rowName = seg
		}
		base += "-" + rowName
	}
	return sanitizeName(base) + "-credentials"
}

func sanitizeName(s string) string {
	s = strings.ToLower(s)
	s = strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '.' {
			return r
		}
		return '-'
	}, s)
	return strings.Trim(s, "-.")
}

// setPath writes value at a dotted path, creating objects and extending
// arrays as needed.
func setPath(spec map[string]any, path string, value any) {
	segs := strings.Split(path, ".")
	var cur any = spec
	for i, seg := range segs {
		last := i == len(segs)-1
		switch node := cur.(type) {
		case map[string]any:
			if last {
				node[seg] = value
				return
			}
			next, ok := node[seg]
			if !ok || next == nil {
				if _, err := strconv.Atoi(segs[i+1]); err == nil {
					next = []any{}
				} else {
					next = map[string]any{}
				}
				node[seg] = next
			}
			if arr, isArr := next.([]any); isArr {
				idx, _ := strconv.Atoi(segs[i+1])
				for len(arr) <= idx {
					arr = append(arr, map[string]any{})
				}
				node[seg] = arr
				next = arr
			}
			cur = next
		case []any:
			idx, err := strconv.Atoi(seg)
			if err != nil || idx >= len(node) {
				return
			}
			if last {
				node[idx] = value
				return
			}
			if node[idx] == nil {
				node[idx] = map[string]any{}
			}
			cur = node[idx]
		default:
			return
		}
	}
}

// getPath reads a dotted path, nil when absent.
func getPath(spec map[string]any, path string) any {
	var cur any = spec
	for _, seg := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur, ok = m[seg]
		if !ok {
			return nil
		}
	}
	return cur
}

// finishSettings ends a settings write. An error is said as every other
// action's is. A success from the dialog (htmx) closes it, toasts done and
// has the host page redraw itself in place (modalSaved, page-changed); a
// plain form post goes back to the Settings page (or the form's "return"
// path).
func (s *Server) finishSettings(w http.ResponseWriter, r *http.Request, err error, done string) {
	if err != nil {
		s.finishActionWith(w, r, err, "")
		return
	}
	if isHTMX(r) {
		modalSaved(w, "page-changed", "config-saved")
		if renderErr := views.ActionStatus(done).Render(r.Context(), w); renderErr != nil {
			logging.FromContext(r.Context()).Error("render action status", "err", renderErr)
		}
		return
	}
	returnTo := returnPath(r)
	if returnTo == "" {
		returnTo = "/settings"
	}
	http.Redirect(w, r, returnTo, http.StatusSeeOther)
}

// savedTitle is a settings write's toast: "Indexer nyaasi saved".
func savedTitle(k forms.Kind, name, verb string) string {
	singular := k.Singular
	if singular != "" {
		singular = strings.ToUpper(singular[:1]) + singular[1:]
	}
	return singular + " " + name + " " + verb
}

// returnPath is where a form goes when it is done: the "return" it
// carries (a query on GET, a field on POST), which the Import Lists page
// sets to itself so its lists are managed without a detour through
// /settings. Anything but an absolute local path is "" -- the caller's
// default -- so a form can never send the reader off the site.
func returnPath(r *http.Request) string {
	v := r.FormValue("return")
	if !strings.HasPrefix(v, "/") || strings.HasPrefix(v, "//") {
		return ""
	}
	return v
}

// handleSettingsCreate creates the kind's one from the form.
func (s *Server) handleSettingsCreate(w http.ResponseWriter, r *http.Request) {
	k, root, ok := s.routeForm(w, r, r.PathValue("kind"))
	if !ok {
		return
	}
	ctx := r.Context()
	sub, err := s.decodeSubmission(r, k, root, forms.ModeNew, "")
	if err != nil {
		s.renderForm(w, r, k, root, forms.ModeNew, sub, err)
		return
	}
	s.pruneDefaults(ctx, k, sub.spec)
	// Secrets are written before the object, so its controller's first
	// reconcile finds them (they read a Secret by name, with no watch), but
	// only once the service has checked the create: a create it refuses --
	// above all a name already taken -- must not first rewrite the
	// credentials the existing one uses. Only a create that loses a race
	// after its check can leave Secrets written, and only Secrets the ui
	// made.
	writes := planSecrets(k, r.PostForm, sub.spec, sub.name)
	m, err := s.configMessage(k, root, sub.spec)
	if err == nil && len(writes) > 0 {
		err = s.opts.Actions.CreateConfig(ctx, k.ConfigKind, sub.name, m, true)
	}
	if err == nil {
		err = s.writeSecrets(ctx, writes)
	}
	if err == nil {
		err = s.opts.Actions.CreateConfig(ctx, k.ConfigKind, sub.name, m, false)
	}
	if err != nil {
		s.renderForm(w, r, k, root, forms.ModeNew, sub, err)
		return
	}
	s.finishSettings(w, r, nil, savedTitle(k, sub.name, "created"))
}

// handleSettingsUpdate sends what the form changed: the stored settings
// to the decoded ones, hidden subtrees kept as they were, as the kind's
// message and the mask of the settings that differ.
func (s *Server) handleSettingsUpdate(w http.ResponseWriter, r *http.Request) {
	k, root, ok := s.routeForm(w, r, r.PathValue("kind"))
	if !ok {
		return
	}
	name, ok := s.editTarget(w, r, k, r.PathValue("namespace"))
	if !ok {
		return
	}
	ctx := r.Context()
	old, err := s.getConfigSpec(ctx, k, root, name)
	if err != nil {
		if errors.Is(err, actions.ErrNotFound) {
			notFound(w, r)
			return
		}
		serverError(w, r, "read the "+k.Singular, err)
		return
	}
	sub, err := s.decodeSubmission(r, k, root, forms.ModeEdit, name)
	if err != nil {
		s.renderForm(w, r, k, root, forms.ModeEdit, sub, err)
		return
	}
	for _, h := range k.Hidden {
		if v := getPath(old, h); v != nil {
			setPath(sub.spec, h, v)
		}
	}
	s.pruneDefaults(ctx, k, sub.spec)
	// As for a create: the service checks the update before any Secret is
	// written, so an edit it refuses changes no credential.
	writes := planSecrets(k, r.PostForm, sub.spec, name)
	mask := schema.Mask(root, schema.Diff(old, sub.spec))
	m, err := s.configMessage(k, root, sub.spec)
	if err == nil && len(writes) > 0 {
		err = s.opts.Actions.UpdateConfig(ctx, k.ConfigKind, name, m, mask, true)
	}
	if err == nil {
		err = s.writeSecrets(ctx, writes)
	}
	if err == nil {
		err = s.opts.Actions.UpdateConfig(ctx, k.ConfigKind, name, m, mask, false)
	}
	if err != nil {
		s.renderForm(w, r, k, root, forms.ModeEdit, sub, err)
		return
	}
	s.finishSettings(w, r, nil, savedTitle(k, name, "saved"))
}

// handleSettingsDelete deletes the kind's one.
func (s *Server) handleSettingsDelete(w http.ResponseWriter, r *http.Request) {
	k, ok := forms.Lookup(r.PathValue("kind"))
	if !ok {
		notFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	name, err := s.configName(k.ConfigKind, r.PathValue("namespace"), r.PathValue("name"))
	if err == nil {
		err = s.opts.Actions.DeleteConfig(r.Context(), k.ConfigKind, name)
	}
	s.finishSettings(w, r, err, savedTitle(k, r.PathValue("name"), "deleted"))
}

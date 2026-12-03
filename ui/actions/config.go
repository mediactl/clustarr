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

package actions

import (
	"context"
	"fmt"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// This file is the Settings page's configuration writes (settings CRUD
// design, docs/superpowers/specs/2026-09-24-settings-crud-design.md), asked
// of the data service (ADR-0028): the ui creates, edits and deletes the
// kinds the page shows (and Live TV's two, from the Live TV pages) by the
// kind's own messages, and stores the credentials they name in Secrets it
// never reads. The settings of a created or edited one are the message the
// form's spec carries (ui/schema), so this file names kinds, not fields.

// ErrSecretNotFromUI is returned by [Actions.WriteSecret] for an existing
// Secret the ui did not make: one kubectl, Helm or another app made, which
// the ui must not write into. It wraps [ErrInvalid], so a form shows it as
// a bad request.
var ErrSecretNotFromUI = fmt.Errorf("%w: the Secret was not created by the UI", ErrInvalid)

// ConfigKind is one kind the Settings page configures: the slug its routes
// use, its API coordinates and the resource RBAC names it by, whether it is
// namespaced, and the message the data service carries it in.
type ConfigKind struct {
	Slug       string
	Group      string
	Version    string
	Kind       string
	Resource   string
	Namespaced bool
	Message    string
}

// The kinds' API groups, as their CRDs name them.
const (
	groupCatalog   = "catalog.clustarr.io"
	groupIndex     = "index.clustarr.io"
	groupDownload  = "download.clustarr.io"
	groupSubtitle  = "subtitle.clustarr.io"
	groupTranscode = "transcode.clustarr.io"
	groupClustarr  = "clustarr.io"
	configVersion  = "v1alpha1"
)

var configKinds = []ConfigKind{
	{Slug: "rootfolders", Group: groupCatalog, Version: configVersion, Kind: "RootFolder", Resource: "rootfolders", Namespaced: true, Message: "RootFolder"},
	{Slug: "qualityprofiles", Group: groupCatalog, Version: configVersion, Kind: "QualityProfile", Resource: "qualityprofiles", Message: "QualityProfile"},
	{Slug: "metadataproviders", Group: groupCatalog, Version: configVersion, Kind: "MetadataProvider", Resource: "metadataproviders", Namespaced: true, Message: "MetadataProvider"},
	{Slug: "importlists", Group: groupCatalog, Version: configVersion, Kind: "ImportList", Resource: "importlists", Namespaced: true, Message: "ImportList"},
	{Slug: "indexers", Group: groupIndex, Version: configVersion, Kind: "Indexer", Resource: "indexers", Namespaced: true, Message: "Indexer"},
	{Slug: "indexerproxies", Group: groupIndex, Version: configVersion, Kind: "IndexerProxy", Resource: "indexerproxies", Namespaced: true, Message: "IndexerProxy"},
	{Slug: "downloadclients", Group: groupDownload, Version: configVersion, Kind: "DownloadClient", Resource: "downloadclients", Namespaced: true, Message: "DownloadClient"},
	{Slug: "subtitleproviders", Group: groupSubtitle, Version: configVersion, Kind: "SubtitleProvider", Resource: "subtitleproviders", Namespaced: true, Message: "SubtitleProvider"},
	{Slug: "subtitleprofiles", Group: groupSubtitle, Version: configVersion, Kind: "SubtitleProfile", Resource: "subtitleprofiles", Message: "SubtitleProfile"},
	{Slug: "transcodeprofiles", Group: groupTranscode, Version: configVersion, Kind: "TranscodeProfile", Resource: "transcodeprofiles", Message: "TranscodeProfile"},
	// Live TV's (the direct-tuners and ui design 2026-10-27 §5.2): the
	// M3U/EPG Manager and the Channels page open these forms.
	{Slug: "iptvproviders", Group: groupClustarr, Version: configVersion, Kind: "IPTVProvider", Resource: "iptvproviders", Namespaced: true, Message: "IptvProvider"},
	{Slug: "iptvchannels", Group: groupClustarr, Version: configVersion, Kind: "IPTVChannel", Resource: "iptvchannels", Namespaced: true, Message: "IptvChannel"},
}

// ConfigKinds returns the kinds the Settings page configures, in the order
// the page shows them.
func ConfigKinds() []ConfigKind {
	out := make([]ConfigKind, len(configKinds))
	copy(out, configKinds)
	return out
}

// ConfigKindBySlug finds a kind by its route slug.
func ConfigKindBySlug(slug string) (ConfigKind, bool) {
	for _, k := range configKinds {
		if k.Slug == slug {
			return k, true
		}
	}
	return ConfigKind{}, false
}

// configGrants is [Grants]'s share from this file: create, patch and delete
// on every settings kind, and create and patch on secrets.
func configGrants() []Grant {
	var out []Grant
	for _, k := range configKinds {
		for _, verb := range []string{"create", "patch", "delete"} {
			out = append(out, Grant{Group: k.Group, Resource: k.Resource, Verb: verb})
		}
	}
	return append(out,
		Grant{Group: "", Resource: "secrets", Verb: "create"},
		Grant{Group: "", Resource: "secrets", Verb: "patch"},
	)
}

// rpc is one of a kind's calls: a request of its own type, made empty, and
// the call that sends it.
type rpc struct {
	request func() protoreflect.Message
	call    func(context.Context, protoreflect.Message) (proto.Message, error)
}

func rpcOf[Req, Resp proto.Message](f func(context.Context, Req, ...grpc.CallOption) (Resp, error)) rpc {
	return rpc{
		request: func() protoreflect.Message {
			var r Req
			return r.ProtoReflect().Type().New()
		},
		call: func(ctx context.Context, req protoreflect.Message) (proto.Message, error) {
			r, _ := req.Interface().(Req)
			return f(ctx, r)
		},
	}
}

// configRPCs are a kind's four calls. Each kind's requests are alike: Get
// and Delete name it by id; Create and Update carry it as their field 1,
// with validate_only, and Update its update_mask.
type configRPCs struct{ get, create, update, del rpc }

// rpcsOf are the kind's calls on the data service, and false when the ui
// has none of its service.
func (d Data) rpcsOf(message string) (configRPCs, bool) {
	switch message {
	case "RootFolder":
		if c := d.RootFolders; c != nil {
			return configRPCs{rpcOf(c.GetRootFolder), rpcOf(c.CreateRootFolder), rpcOf(c.UpdateRootFolder), rpcOf(c.DeleteRootFolder)}, true
		}
	case "QualityProfile":
		if c := d.QualityProfiles; c != nil {
			return configRPCs{rpcOf(c.GetQualityProfile), rpcOf(c.CreateQualityProfile), rpcOf(c.UpdateQualityProfile), rpcOf(c.DeleteQualityProfile)}, true
		}
	case "MetadataProvider":
		if c := d.MetadataProviders; c != nil {
			return configRPCs{rpcOf(c.GetMetadataProvider), rpcOf(c.CreateMetadataProvider), rpcOf(c.UpdateMetadataProvider), rpcOf(c.DeleteMetadataProvider)}, true
		}
	case "ImportList":
		if c := d.ImportLists; c != nil {
			return configRPCs{rpcOf(c.GetImportList), rpcOf(c.CreateImportList), rpcOf(c.UpdateImportList), rpcOf(c.DeleteImportList)}, true
		}
	case "Indexer":
		if c := d.Indexers; c != nil {
			return configRPCs{rpcOf(c.GetIndexer), rpcOf(c.CreateIndexer), rpcOf(c.UpdateIndexer), rpcOf(c.DeleteIndexer)}, true
		}
	case "IndexerProxy":
		if c := d.IndexerProxies; c != nil {
			return configRPCs{rpcOf(c.GetIndexerProxy), rpcOf(c.CreateIndexerProxy), rpcOf(c.UpdateIndexerProxy), rpcOf(c.DeleteIndexerProxy)}, true
		}
	case "DownloadClient":
		if c := d.DownloadClients; c != nil {
			return configRPCs{rpcOf(c.GetDownloadClient), rpcOf(c.CreateDownloadClient), rpcOf(c.UpdateDownloadClient), rpcOf(c.DeleteDownloadClient)}, true
		}
	case "SubtitleProvider":
		if c := d.SubtitleProviders; c != nil {
			return configRPCs{rpcOf(c.GetSubtitleProvider), rpcOf(c.CreateSubtitleProvider), rpcOf(c.UpdateSubtitleProvider), rpcOf(c.DeleteSubtitleProvider)}, true
		}
	case "SubtitleProfile":
		if c := d.SubtitleProfiles; c != nil {
			return configRPCs{rpcOf(c.GetSubtitleProfile), rpcOf(c.CreateSubtitleProfile), rpcOf(c.UpdateSubtitleProfile), rpcOf(c.DeleteSubtitleProfile)}, true
		}
	case "TranscodeProfile":
		if c := d.TranscodeProfiles; c != nil {
			return configRPCs{rpcOf(c.GetTranscodeProfile), rpcOf(c.CreateTranscodeProfile), rpcOf(c.UpdateTranscodeProfile), rpcOf(c.DeleteTranscodeProfile)}, true
		}
	case "IptvProvider":
		if c := d.IptvProviders; c != nil {
			return configRPCs{rpcOf(c.GetIptvProvider), rpcOf(c.CreateIptvProvider), rpcOf(c.UpdateIptvProvider), rpcOf(c.DeleteIptvProvider)}, true
		}
	case "IptvChannel":
		if c := d.IptvChannels; c != nil {
			return configRPCs{rpcOf(c.GetIptvChannel), rpcOf(c.CreateIptvChannel), rpcOf(c.UpdateIptvChannel), rpcOf(c.DeleteIptvChannel)}, true
		}
	}
	return configRPCs{}, false
}

// configCall sends one of k's calls, req filled by fill, under a span named
// for action: ErrNoWriter when the ui has no service of the kind, the
// call's error as the actions' own.
func (a *Actions) configCall(
	ctx context.Context, action string, k ConfigKind, pick func(configRPCs) rpc, fill func(req protoreflect.Message) error,
) (proto.Message, error) {
	return ask(ctx, a, action, func(d Data) *configRPCs {
		if rpcs, ok := d.rpcsOf(k.Message); ok {
			return &rpcs
		}
		return nil
	}, func(ctx context.Context, rpcs *configRPCs) (proto.Message, error) {
		r := pick(*rpcs)
		req := r.request()
		if err := fill(req); err != nil {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
		return r.call(ctx, req)
	})
}

// setNamed sets the field of req named name.
func setNamed(req protoreflect.Message, name string, v protoreflect.Value) error {
	fd := req.Descriptor().Fields().ByName(protoreflect.Name(name))
	if fd == nil {
		return fmt.Errorf("%s has no field %s", req.Descriptor().FullName(), name)
	}
	req.Set(fd, v)
	return nil
}

// carry sets req's field 1 to m, which must be the kind's message, named
// name.
func carry(req protoreflect.Message, m proto.Message, name string) error {
	fd := req.Descriptor().Fields().ByNumber(1)
	if fd == nil || fd.Message() == nil || m == nil || fd.Message().FullName() != m.ProtoReflect().Descriptor().FullName() {
		return fmt.Errorf("%s does not carry %T", req.Descriptor().FullName(), m)
	}
	m = proto.Clone(m)
	if err := setNamed(m.ProtoReflect(), "id", protoreflect.ValueOfString(name)); err != nil {
		return err
	}
	req.Set(fd, protoreflect.ValueOfMessage(m.ProtoReflect()))
	return nil
}

// NewConfig is an empty message of the kind, for a form to fill; nil for a
// kind the ui has no service of.
func (a *Actions) NewConfig(k ConfigKind) proto.Message {
	var d Data
	if a != nil {
		d = a.data
	}
	rpcs, ok := d.rpcsOf(k.Message)
	if !ok {
		return nil
	}
	fd := rpcs.create.request().Descriptor().Fields().ByNumber(1)
	if fd == nil || fd.Message() == nil {
		return nil
	}
	return rpcs.create.request().NewField(fd).Message().Interface()
}

// GetConfig reads the kind's one named name: its settings as its message.
func (a *Actions) GetConfig(ctx context.Context, k ConfigKind, name string) (proto.Message, error) {
	return a.configCall(ctx, "GetConfig", k, func(r configRPCs) rpc { return r.get }, func(req protoreflect.Message) error {
		return setNamed(req, "id", protoreflect.ValueOfString(name))
	})
}

// CreateConfig creates the kind's one named name with the settings m
// carries (the kind's own message). With validateOnly the service checks
// the create as it would make it -- the name free, the settings valid --
// and stores nothing: a form runs that before it writes any Secret, so a
// create that would fail writes none.
func (a *Actions) CreateConfig(ctx context.Context, k ConfigKind, name string, m proto.Message, validateOnly bool) error {
	_, err := a.configCall(ctx, "CreateConfig", k, func(r configRPCs) rpc { return r.create }, func(req protoreflect.Message) error {
		if err := carry(req, m, name); err != nil {
			return err
		}
		return setNamed(req, "validate_only", protoreflect.ValueOfBool(validateOnly))
	})
	if err == nil && !validateOnly {
		logging.FromContext(ctx).Info("ui action: settings object created", "kind", k.Kind, "name", name)
	}
	return err
}

// UpdateConfig replaces the settings mask names (the message's field
// paths, a part of one by a dotted path) of the kind's one named name with
// m's, the rest kept; an empty mask sends nothing. With validateOnly the
// service checks the update and stores nothing, as for [CreateConfig].
func (a *Actions) UpdateConfig(ctx context.Context, k ConfigKind, name string, m proto.Message, mask []string, validateOnly bool) error {
	if len(mask) == 0 {
		return nil
	}
	_, err := a.configCall(ctx, "UpdateConfig", k, func(r configRPCs) rpc { return r.update }, func(req protoreflect.Message) error {
		if err := carry(req, m, name); err != nil {
			return err
		}
		paths := &fieldmaskpb.FieldMask{Paths: mask}
		if err := setNamed(req, "update_mask", protoreflect.ValueOfMessage(paths.ProtoReflect())); err != nil {
			return err
		}
		return setNamed(req, "validate_only", protoreflect.ValueOfBool(validateOnly))
	})
	if err == nil && !validateOnly {
		logging.FromContext(ctx).Info("ui action: settings object updated", "kind", k.Kind, "name", name)
	}
	return err
}

// SetConfigEnabled switches the kind's one named name on or off: its
// enabled setting alone. A kind with no such setting is refused.
func (a *Actions) SetConfigEnabled(ctx context.Context, k ConfigKind, name string, enabled bool) error {
	m := a.NewConfig(k)
	if m == nil {
		return ErrNoWriter
	}
	if err := setNamed(m.ProtoReflect(), "enabled", protoreflect.ValueOfBool(enabled)); err != nil {
		return fmt.Errorf("%w: a %s is not switched on or off", ErrInvalid, k.Kind)
	}
	return a.UpdateConfig(ctx, k, name, m, []string{"enabled"}, false)
}

// DeleteConfig deletes the kind's one named name. The controllers'
// finalizers, where a kind has any, do their work as for any delete.
func (a *Actions) DeleteConfig(ctx context.Context, k ConfigKind, name string) error {
	_, err := a.configCall(ctx, "DeleteConfig", k, func(r configRPCs) rpc { return r.del }, func(req protoreflect.Message) error {
		return setNamed(req, "id", protoreflect.ValueOfString(name))
	})
	if err == nil {
		logging.FromContext(ctx).Info("ui action: settings object deleted", "kind", k.Kind, "name", name)
	}
	return err
}

// WriteSecret stores the given entries in the Secret name, beside the
// settings: the service makes it, marked the ui's, or into one it made
// writes exactly those entries -- so an entry the form left blank, and so
// never passed here, keeps its stored value. Nothing reads a Secret back.
// One the ui did not make is refused, [ErrSecretNotFromUI]; one with no
// name or nothing to hold, [ErrInvalid].
func (a *Actions) WriteSecret(ctx context.Context, name string, data map[string]string) error {
	_, err := ask(ctx, a, "WriteSecret", func(d Data) pb.SecretServiceClient { return d.Secrets },
		func(ctx context.Context, c pb.SecretServiceClient) (*pb.WriteSecretResponse, error) {
			resp, err := c.WriteSecret(ctx, &pb.WriteSecretRequest{Name: name, Data: data})
			if status.Code(err) == codes.FailedPrecondition {
				// Not a status, so it is the actions' error as it stands.
				return nil, fmt.Errorf("%w: Secret %s is not the UI's own, so the UI will not write into it; "+
					"edit it with kubectl, or name a new Secret", ErrSecretNotFromUI, name)
			}
			return resp, err
		})
	if err != nil {
		return err
	}
	keys := make([]string, 0, len(data))
	for k := range data {
		keys = append(keys, k)
	}
	logging.FromContext(ctx).Info("ui action: secret written", "secret", name, "keys", keys)
	return nil
}

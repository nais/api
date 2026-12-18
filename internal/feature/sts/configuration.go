// Package sts manages per-environment Security Token Service settings.
package sts

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/nais/api/internal/environmentmapper"
	"github.com/nais/api/internal/feature"
	"github.com/nais/api/internal/graph/apierror"
	"gopkg.in/yaml.v3"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
)

const (
	Namespace     = "nais-system"
	ConfigMapName = "sts-overrides"
	overridesKey  = "config.yaml"
	managedLabel  = "nais.io/tenant-managed"
	// Revision returned to the editor when no ConfigMap exists yet.
	missingRevision = "not-created"
	maxIssuers      = 50
	maxURLLength    = 2048
)

var (
	configMaps            = schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}
	aliasPattern          = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)
	errStaleConfiguration = apierror.Errorf("STS configuration changed since you opened it. Reload before saving again.")
)

type StsConfiguration struct {
	Revision                    string
	ExternalSubjectTokenIssuers []*StsIssuer
}

type StsIssuer struct {
	Alias        string
	IssuerURL    string
	DiscoveryURL *string
}

type StsIssuerInput struct {
	Alias        string
	IssuerURL    string
	DiscoveryURL *string
}

type UpdateStsConfigurationInput struct {
	Environment                 string
	Revision                    string
	ExternalSubjectTokenIssuers []*StsIssuerInput
}

type UpdateStsConfigurationPayload struct {
	Configuration *StsConfiguration
}

// overrides mirrors the STS authserver's external issuer override file.
type overrides struct {
	AuthorizationServer struct {
		ExternalIssuers map[string]externalIssuer `yaml:"externalIssuers"`
	} `yaml:"authorizationServer"`
}

type externalIssuer struct {
	IssuerURL    string `yaml:"issuer"`
	DiscoveryURL string `yaml:"discoveryUrl,omitempty"`
}

type clientsKey struct{}

func WithClients(ctx context.Context, clients map[string]dynamic.Interface) context.Context {
	return context.WithValue(ctx, clientsKey{}, clients)
}

func environmentClient(ctx context.Context, environmentName string) (dynamic.Interface, error) {
	clients, _ := ctx.Value(clientsKey{}).(map[string]dynamic.Interface)
	client := clients[environmentmapper.ClusterName(environmentName)]
	if client == nil {
		return nil, apierror.Errorf("STS configuration is unavailable for environment %q.", environmentName)
	}
	return client, nil
}

func resource(ctx context.Context, environmentName string) (dynamic.ResourceInterface, error) {
	client, err := environmentClient(ctx, environmentName)
	if err != nil {
		return nil, err
	}
	return client.Resource(configMaps).Namespace(Namespace), nil
}

func Get(ctx context.Context, environmentName string) (*StsConfiguration, error) {
	config, err := resource(ctx, environmentName)
	if err != nil {
		return nil, err
	}
	obj, err := config.Get(ctx, ConfigMapName, metav1.GetOptions{})
	if k8serrors.IsNotFound(err) {
		return &StsConfiguration{
			Revision:                    missingRevision,
			ExternalSubjectTokenIssuers: []*StsIssuer{},
		}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read STS configuration: %w", err)
	}
	return fromConfigMap(obj)
}

// Update saves the issuer override and returns the fields changed by the save.
func Update(ctx context.Context, input UpdateStsConfigurationInput) (*StsConfiguration, []*feature.FeatureSettingsUpdatedField, error) {
	issuers, err := validateIssuers(input.ExternalSubjectTokenIssuers)
	if err != nil {
		return nil, nil, err
	}
	if input.Revision == "" {
		return nil, nil, apierror.Errorf("Load the STS configuration before saving changes.")
	}
	config, err := resource(ctx, input.Environment)
	if err != nil {
		return nil, nil, err
	}

	var document overrides
	document.AuthorizationServer.ExternalIssuers = issuers
	encoded, err := yaml.Marshal(document)
	if err != nil {
		return nil, nil, fmt.Errorf("encode STS overrides: %w", err)
	}

	data := map[string]any{overridesKey: string(encoded)}

	if input.Revision == missingRevision {
		// Only create when the editor opened an empty, unconfigured environment.
		obj, err := config.Create(ctx, &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "v1",
			"kind":       "ConfigMap",
			"metadata": map[string]any{
				"name":      ConfigMapName,
				"namespace": Namespace,
				"labels":    map[string]any{managedLabel: "true"},
			},
			"data": data,
		}}, metav1.CreateOptions{})
		if k8serrors.IsAlreadyExists(err) {
			return nil, nil, errStaleConfiguration
		}
		if err != nil {
			return nil, nil, fmt.Errorf("create STS configuration: %w", err)
		}
		configuration, err := fromConfigMap(obj)
		return configuration, updatedIssuerFields(nil, issuers), err
	}

	current, err := config.Get(ctx, ConfigMapName, metav1.GetOptions{})
	if k8serrors.IsNotFound(err) {
		return nil, nil, errStaleConfiguration
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read STS configuration before saving: %w", err)
	}
	if err := requireTenantManaged(current); err != nil {
		return nil, nil, err
	}
	if input.Revision != current.GetResourceVersion() {
		return nil, nil, errStaleConfiguration
	}
	// A missing override inherits STS defaults; an explicit empty map clears them.
	previous, err := readIssuers(current)
	if err == nil && previous != nil && maps.Equal(previous, issuers) {
		return newConfiguration(current.GetResourceVersion(), previous), nil, nil
	}

	// Preserve other data and metadata. The revision also protects against changes
	// to the label between checking it and writing the settings.
	patch, err := json.Marshal(map[string]any{
		"metadata": map[string]string{"resourceVersion": input.Revision},
		"data":     data,
	})
	if err != nil {
		return nil, nil, err
	}
	obj, err := config.Patch(ctx, ConfigMapName, types.MergePatchType, patch, metav1.PatchOptions{})
	switch {
	case k8serrors.IsConflict(err), k8serrors.IsNotFound(err):
		return nil, nil, errStaleConfiguration
	case err != nil:
		return nil, nil, fmt.Errorf("save STS configuration: %w", err)
	}
	configuration, err := fromConfigMap(obj)
	return configuration, updatedIssuerFields(previous, issuers), err
}

// updatedIssuerFields describes the URL changes in a successful write.
func updatedIssuerFields(previous, current map[string]externalIssuer) []*feature.FeatureSettingsUpdatedField {
	const fieldName = "externalSubjectTokenIssuers"
	var fields []*feature.FeatureSettingsUpdatedField
	addChange := func(name, oldURL, newURL string) {
		if oldURL == newURL {
			return
		}
		field := &feature.FeatureSettingsUpdatedField{Field: name}
		// Do not expose malformed values from overrides that were not saved through the API.
		if validIssuerURL(oldURL) {
			field.OldValue = &oldURL
		}
		if newURL != "" {
			field.NewValue = &newURL
		}
		fields = append(fields, field)
	}
	compare := func(alias string, oldIssuer, newIssuer externalIssuer) {
		if !aliasPattern.MatchString(alias) {
			return
		}
		name := fieldName + "." + alias
		addChange(name, oldIssuer.IssuerURL, newIssuer.IssuerURL)
		addChange(name+"[discoveryURL]", oldIssuer.DiscoveryURL, newIssuer.DiscoveryURL)
	}
	for alias, oldIssuer := range previous {
		compare(alias, oldIssuer, current[alias])
	}
	for alias, newIssuer := range current {
		if _, exists := previous[alias]; !exists {
			compare(alias, externalIssuer{}, newIssuer)
		}
	}
	if len(fields) == 0 {
		// A write can set an empty override or repair an invalid override without an alias diff.
		field := &feature.FeatureSettingsUpdatedField{Field: fieldName}
		if len(current) == 0 {
			field.NewValue = new("{}")
		}
		return []*feature.FeatureSettingsUpdatedField{field}
	}
	slices.SortFunc(fields, func(a, b *feature.FeatureSettingsUpdatedField) int { return strings.Compare(a.Field, b.Field) })
	return fields
}

func requireTenantManaged(obj *unstructured.Unstructured) error {
	if obj.GetLabels()[managedLabel] != "true" {
		return apierror.Errorf("The STS configuration is not marked as tenant-managed. Contact the Nais team.")
	}
	return nil
}

func fromConfigMap(obj *unstructured.Unstructured) (*StsConfiguration, error) {
	if err := requireTenantManaged(obj); err != nil {
		return nil, err
	}
	issuers, err := readIssuers(obj)
	if err != nil {
		return nil, err
	}
	return newConfiguration(obj.GetResourceVersion(), issuers), nil
}

func readIssuers(obj *unstructured.Unstructured) (map[string]externalIssuer, error) {
	encoded, _, err := unstructured.NestedString(obj.Object, "data", overridesKey)
	if err != nil {
		return nil, apierror.Errorf("The stored STS issuer configuration is invalid. Contact the Nais team.")
	}
	var document overrides
	decoder := yaml.NewDecoder(strings.NewReader(encoded))
	decoder.KnownFields(true)
	if err := decoder.Decode(&document); (err != nil && err != io.EOF) || decoder.Decode(new(any)) != io.EOF {
		return nil, apierror.Errorf("The stored STS issuer configuration is invalid. Contact the Nais team.")
	}
	return document.AuthorizationServer.ExternalIssuers, nil
}

func newConfiguration(revision string, byAlias map[string]externalIssuer) *StsConfiguration {
	aliases := make([]string, 0, len(byAlias))
	for alias := range byAlias {
		aliases = append(aliases, alias)
	}
	slices.Sort(aliases)
	configuration := &StsConfiguration{
		Revision:                    revision,
		ExternalSubjectTokenIssuers: make([]*StsIssuer, 0, len(aliases)),
	}
	for _, alias := range aliases {
		entry := byAlias[alias]
		issuer := &StsIssuer{Alias: alias, IssuerURL: entry.IssuerURL}
		if entry.DiscoveryURL != "" {
			issuer.DiscoveryURL = &entry.DiscoveryURL
		}
		configuration.ExternalSubjectTokenIssuers = append(configuration.ExternalSubjectTokenIssuers, issuer)
	}
	return configuration
}

func validateIssuers(issuers []*StsIssuerInput) (map[string]externalIssuer, error) {
	if len(issuers) > maxIssuers {
		return nil, apierror.Errorf("Configure at most %d external issuers.", maxIssuers)
	}
	byAlias := make(map[string]externalIssuer, len(issuers))
	for i, issuer := range issuers {
		if issuer == nil || !aliasPattern.MatchString(issuer.Alias) {
			return nil, apierror.Errorf("Issuer %d needs an alias of up to 63 letters, digits, dots, underscores or hyphens, starting with a letter or digit.", i+1)
		}
		if _, ok := byAlias[issuer.Alias]; ok {
			return nil, apierror.Errorf("Alias %q is used more than once.", issuer.Alias)
		}
		raw := issuer.IssuerURL
		if !validIssuerURL(raw) {
			return nil, apierror.Errorf("Issuer %q needs a valid HTTPS URL without credentials, a query, or a fragment (at most %d characters).", issuer.Alias, maxURLLength)
		}
		entry := externalIssuer{IssuerURL: raw}
		if issuer.DiscoveryURL != nil {
			if !validIssuerURL(*issuer.DiscoveryURL) {
				return nil, apierror.Errorf("Issuer %q needs a valid HTTPS discovery URL without credentials, a query, or a fragment (at most %d characters).", issuer.Alias, maxURLLength)
			}
			entry.DiscoveryURL = *issuer.DiscoveryURL
		}
		byAlias[issuer.Alias] = entry
	}
	return byAlias, nil
}

func validIssuerURL(raw string) bool {
	parsed, err := url.Parse(raw)
	return err == nil && len(raw) <= maxURLLength && strings.HasPrefix(raw, "https://") && parsed.Hostname() != "" && parsed.User == nil && !strings.ContainsAny(raw, "?# \t\r\n")
}

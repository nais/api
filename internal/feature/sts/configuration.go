// Package sts manages per-environment Security Token Service settings.
package sts

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/nais/api/internal/environmentmapper"
	"github.com/nais/api/internal/graph/apierror"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
)

const (
	Namespace     = "nais-system"
	ConfigMapName = "sts-feature-config"
	issuersKey    = "external-subject-token-issuers"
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
	Alias     string
	IssuerURL string
}

type StsIssuerInput struct {
	Alias     string
	IssuerURL string
}

type UpdateStsConfigurationInput struct {
	Environment                 string
	Revision                    string
	ExternalSubjectTokenIssuers []*StsIssuerInput
}

type UpdateStsConfigurationPayload struct {
	Configuration *StsConfiguration
}

type clientsKey struct{}

func WithClients(ctx context.Context, clients map[string]dynamic.Interface) context.Context {
	return context.WithValue(ctx, clientsKey{}, clients)
}

func resource(ctx context.Context, environmentName string) (dynamic.ResourceInterface, error) {
	clients, _ := ctx.Value(clientsKey{}).(map[string]dynamic.Interface)
	client := clients[environmentmapper.ClusterName(environmentName)]
	if client == nil {
		return nil, apierror.Errorf("STS configuration is unavailable for environment %q.", environmentName)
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

func Update(ctx context.Context, input UpdateStsConfigurationInput) (*StsConfiguration, error) {
	issuers, err := validateIssuers(input.ExternalSubjectTokenIssuers)
	if err != nil {
		return nil, err
	}
	if input.Revision == "" {
		return nil, apierror.Errorf("Load the STS configuration before saving changes.")
	}
	config, err := resource(ctx, input.Environment)
	if err != nil {
		return nil, err
	}

	encoded, err := json.Marshal(issuers)
	if err != nil {
		return nil, err
	}

	data := map[string]any{issuersKey: string(encoded)}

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
			return nil, errStaleConfiguration
		}
		if err != nil {
			return nil, fmt.Errorf("create STS configuration: %w", err)
		}
		return fromConfigMap(obj)
	}

	current, err := config.Get(ctx, ConfigMapName, metav1.GetOptions{})
	if k8serrors.IsNotFound(err) {
		return nil, errStaleConfiguration
	}
	if err != nil {
		return nil, fmt.Errorf("read STS configuration before saving: %w", err)
	}
	if err := requireTenantManaged(current); err != nil {
		return nil, err
	}
	if input.Revision != current.GetResourceVersion() {
		return nil, errStaleConfiguration
	}

	// Preserve other data and metadata. The revision also protects against changes
	// to the label between checking it and writing the settings.
	patch, err := json.Marshal(map[string]any{
		"metadata": map[string]string{"resourceVersion": input.Revision},
		"data":     data,
	})
	if err != nil {
		return nil, err
	}
	obj, err := config.Patch(ctx, ConfigMapName, types.MergePatchType, patch, metav1.PatchOptions{})
	switch {
	case k8serrors.IsConflict(err), k8serrors.IsNotFound(err):
		return nil, errStaleConfiguration
	case err != nil:
		return nil, fmt.Errorf("save STS configuration: %w", err)
	}
	return fromConfigMap(obj)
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
	encoded, found, err := unstructured.NestedString(obj.Object, "data", issuersKey)
	var byAlias map[string]string
	if err != nil || (found && (json.Unmarshal([]byte(encoded), &byAlias) != nil || byAlias == nil)) {
		return nil, apierror.Errorf("The stored STS issuer configuration is invalid. Contact the Nais team.")
	}
	aliases := make([]string, 0, len(byAlias))
	for alias := range byAlias {
		aliases = append(aliases, alias)
	}
	slices.Sort(aliases)
	configuration := &StsConfiguration{
		Revision:                    obj.GetResourceVersion(),
		ExternalSubjectTokenIssuers: make([]*StsIssuer, 0, len(aliases)),
	}
	for _, alias := range aliases {
		configuration.ExternalSubjectTokenIssuers = append(configuration.ExternalSubjectTokenIssuers, &StsIssuer{Alias: alias, IssuerURL: byAlias[alias]})
	}
	return configuration, nil
}

func validateIssuers(issuers []*StsIssuerInput) (map[string]string, error) {
	if len(issuers) > maxIssuers {
		return nil, apierror.Errorf("Configure at most %d external issuers.", maxIssuers)
	}
	byAlias := make(map[string]string, len(issuers))
	for i, issuer := range issuers {
		if issuer == nil || !aliasPattern.MatchString(issuer.Alias) {
			return nil, apierror.Errorf("Issuer %d needs an alias of up to 63 letters, digits, dots, underscores or hyphens, starting with a letter or digit.", i+1)
		}
		if _, ok := byAlias[issuer.Alias]; ok {
			return nil, apierror.Errorf("Alias %q is used more than once.", issuer.Alias)
		}
		raw := issuer.IssuerURL
		parsed, err := url.Parse(raw)
		if err != nil || len(raw) > maxURLLength || !strings.HasPrefix(raw, "https://") || parsed.Hostname() == "" || parsed.User != nil || strings.ContainsAny(raw, "?#") || strings.ContainsAny(raw, " \t\r\n") {
			return nil, apierror.Errorf("Issuer %q needs a valid HTTPS URL without credentials, a query, or a fragment (at most %d characters).", issuer.Alias, maxURLLength)
		}
		byAlias[issuer.Alias] = raw
	}
	return byAlias, nil
}

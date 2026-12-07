package tunnel

import (
	"context"
	"fmt"
	"net"

	"github.com/google/uuid"
	"github.com/nais/api/internal/auth/iam"
	"github.com/nais/api/internal/slug"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const (
	tunnelAPIVersion = "nais.io/v1alpha1"
	tunnelKind       = "Tunnel"
)

func Create(ctx context.Context, input CreateTunnelInput) (*CreateTunnelPayload, error) {
	tunnelName := fmt.Sprintf("tunnel-%s", uuid.NewString()[:8])
	req, err := iam.CreateResourceCheck(PermissionCreate, input.TeamSlug, input.EnvironmentName, TargetKindTunnel, tunnelName, nil)
	if err != nil {
		return nil, err
	}
	ctx, err = iam.Check(ctx, req)
	if err != nil {
		return nil, err
	}

	addrs, err := net.LookupHost(input.TargetHost)
	if err != nil || len(addrs) == 0 {
		return nil, fmt.Errorf("DNS resolve %q: %w", input.TargetHost, err)
	}
	resolvedIP := addrs[0]

	loaders := FromContext(ctx)
	if loaders == nil {
		return nil, fmt.Errorf("tunnel loaders not found in context")
	}

	client, err := loaders.tunnelWatcher.ImpersonatedClientWithNamespace(ctx, input.EnvironmentName, input.TeamSlug.String())
	if err != nil {
		return nil, err
	}

	res := &unstructured.Unstructured{}
	res.SetAPIVersion(tunnelAPIVersion)
	res.SetKind(tunnelKind)
	res.SetName(tunnelName)
	res.SetNamespace(input.TeamSlug.String())

	res.Object["spec"] = map[string]any{
		"teamSlug":        input.TeamSlug,
		"environment":     input.EnvironmentName,
		"clientPublicKey": input.ClientPublicKey,
		"target": map[string]any{
			"host":       input.TargetHost,
			"port":       int64(input.TargetPort),
			"resolvedIP": resolvedIP,
		},
	}

	ret, err := client.Create(ctx, res, metav1.CreateOptions{})
	if err != nil {
		if k8serrors.IsAlreadyExists(err) {
			return nil, fmt.Errorf("tunnel %q already exists", tunnelName)
		}
		return nil, err
	}

	t, err := converter(ret)
	if err != nil {
		return nil, err
	}
	t.Environment = input.EnvironmentName

	if err := LogTunnelCreated(ctx, t); err != nil {
		return nil, err
	}

	tunnelOperationsTotal.Add(ctx, 1,
		metric.WithAttributes(
			attribute.String("operation", "create"),
			attribute.String("team", input.TeamSlug.String()),
			attribute.String("environment", input.EnvironmentName),
		),
	)

	return &CreateTunnelPayload{Tunnel: t}, nil
}

func Get(ctx context.Context, teamSlug, environment, name string) (*Tunnel, error) {
	loaders := FromContext(ctx)
	if loaders == nil {
		return nil, fmt.Errorf("tunnel loaders not in context")
	}
	for _, wrapped := range loaders.tunnelWatcher.All() {
		if wrapped.Obj.TeamSlug == teamSlug && wrapped.Obj.Environment == environment && wrapped.Obj.Name == name {
			return wrapped.Obj, nil
		}
	}
	return nil, ErrTunnelNotFound
}

func Delete(ctx context.Context, teamSlug slug.Slug, environmentName, tunnelName string) error {
	loaders := FromContext(ctx)
	if loaders == nil {
		return fmt.Errorf("tunnel loaders not found in context")
	}

	var found *Tunnel
	for _, w := range loaders.tunnelWatcher.All() {
		if w.Obj.TeamSlug == teamSlug.String() && w.Obj.Environment == environmentName && w.Obj.Name == tunnelName {
			found = w.Obj
			break
		}
	}
	if found == nil {
		return ErrTunnelNotFound
	}

	req, err := iam.ExistingResourceCheck(PermissionDelete, teamSlug, environmentName, TargetKindTunnel, found.Name, nil, "")
	if err != nil {
		return err
	}
	ctx, err = iam.Check(ctx, req)
	if err != nil {
		return err
	}

	if err := loaders.tunnelWatcher.Delete(ctx, environmentName, found.TeamSlug, found.Name); err != nil {
		return err
	}

	if err := LogTunnelDeleted(ctx, tunnelName, found.TeamSlug); err != nil {
		return err
	}

	tunnelOperationsTotal.Add(ctx, 1,
		metric.WithAttributes(
			attribute.String("operation", "delete"),
			attribute.String("team", found.TeamSlug),
			attribute.String("environment", environmentName),
		),
	)

	return nil
}

package sts

import (
	"context"
	"fmt"
	"slices"

	"github.com/nais/api/internal/kubernetes"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Restart requests a rollout of the STS authserver in the selected environment.
func Restart(ctx context.Context, environmentName string) error {
	client, err := environmentClient(ctx, environmentName)
	if err != nil {
		return err
	}
	deployments := client.Resource(kubernetes.Deployments).Namespace(Namespace)
	list, err := deployments.List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("list deployments for STS restart: %w", err)
	}
	// Helm release names are configurable. Identify the authserver by the
	// overrides mount defined by its chart rather than by deployment name.
	var name string
	for _, obj := range list.Items {
		deployment, err := kubernetes.ToConcrete[appsv1.Deployment](&obj)
		if err != nil {
			return fmt.Errorf("decode deployment %q: %w", obj.GetName(), err)
		}
		if !usesOverrides(deployment.Spec.Template.Spec) {
			continue
		}
		if name != "" {
			return fmt.Errorf("multiple STS deployments use %s", ConfigMapName)
		}
		name = deployment.Name
	}
	if name == "" {
		return fmt.Errorf("no STS deployment uses %s", ConfigMapName)
	}
	return kubernetes.RestartDeployment(ctx, deployments, name)
}

func usesOverrides(pod corev1.PodSpec) bool {
	const volumeName = "config-overrides"
	const mountPath = "/etc/sts-overrides"
	return slices.ContainsFunc(pod.Volumes, func(volume corev1.Volume) bool {
		return volume.Name == volumeName && volume.ConfigMap != nil && volume.ConfigMap.Name == ConfigMapName
	}) && slices.ContainsFunc(pod.Containers, func(container corev1.Container) bool {
		return slices.ContainsFunc(container.VolumeMounts, func(mount corev1.VolumeMount) bool {
			return mount.Name == volumeName && mount.MountPath == mountPath
		}) && slices.ContainsFunc(container.Env, func(env corev1.EnvVar) bool {
			return env.Name == "CONFIG_OVERRIDES_FILE" && env.Value == mountPath+"/"+overridesKey
		})
	})
}

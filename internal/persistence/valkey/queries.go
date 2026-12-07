package valkey

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nais/api/internal/activitylog"
	"github.com/nais/api/internal/auth/authz"
	"github.com/nais/api/internal/auth/iam"
	"github.com/nais/api/internal/graph/apierror"
	"github.com/nais/api/internal/graph/ident"
	"github.com/nais/api/internal/graph/model"
	"github.com/nais/api/internal/graph/pagination"
	"github.com/nais/api/internal/kubernetes"
	"github.com/nais/api/internal/kubernetes/watcher"
	"github.com/nais/api/internal/persistence/aivencredentials"
	"github.com/nais/api/internal/slug"
	"github.com/nais/api/internal/thirdparty/aiven"
	nais_io_v1 "github.com/nais/liberator/pkg/apis/nais.io/v1"
	"github.com/nais/pgrator/pkg/api"
	naiscrd "github.com/nais/pgrator/pkg/api/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

var (
	specTerminationProtection = []string{"spec", "terminationProtection"}
	specMaxMemoryPolicy       = []string{"spec", "userConfig", "valkey_maxmemory_policy"}
	specNotifyKeyspaceEvents  = []string{"spec", "userConfig", "valkey_notify_keyspace_events"}
	specNumberOfDatabases     = []string{"spec", "userConfig", "valkey_number_of_databases"}
	specValkeyPersistence     = []string{"spec", "userConfig", "valkey_persistence"}
)

func GetByIdent(ctx context.Context, id ident.Ident) (*Valkey, error) {
	teamSlug, environment, name, err := parseIdent(id)
	if err != nil {
		return nil, err
	}

	return Get(ctx, teamSlug, environment, name)
}

func Get(ctx context.Context, teamSlug slug.Slug, environment, name string) (*Valkey, error) {
	v, err := fromContext(ctx).naisWatcher.Get(environment, teamSlug.String(), name)
	if errors.Is(err, &watcher.ErrorNotFound{}) {
		v, err = fromContext(ctx).watcher.Get(environment, teamSlug.String(), fullyQualifiedName(teamSlug, name))
	}
	return v, err
}

func ListForTeam(ctx context.Context, teamSlug slug.Slug, page *pagination.Pagination, orderBy *ValkeyOrder, filter *ValkeyFilter) (*ValkeyConnection, error) {
	all := ListAllForTeam(ctx, teamSlug)

	if orderBy == nil {
		orderBy = &ValkeyOrder{
			Field:     "NAME",
			Direction: model.OrderDirectionAsc,
		}
	}

	return SortFilterValkey.PaginatedList(ctx, all, page, orderBy.Field, orderBy.Direction, filter), nil
}

func ListAllForTeam(ctx context.Context, teamSlug slug.Slug) []*Valkey {
	all := fromContext(ctx).watcher.GetByNamespace(teamSlug.String(), watcher.WithoutDeleted())
	allNais := fromContext(ctx).naisWatcher.GetByNamespace(teamSlug.String(), watcher.WithoutDeleted())
	all = append(all, allNais...)
	return watcher.Objects(all)
}

func ListAccess(ctx context.Context, valkey *Valkey, page *pagination.Pagination, orderBy *ValkeyAccessOrder) (*ValkeyAccessConnection, error) {
	k8sClient := fromContext(ctx).client

	applicationAccess, err := k8sClient.getAccessForApplications(ctx, valkey.EnvironmentName, valkey.FullyQualifiedName(), valkey.TeamSlug)
	if err != nil {
		return nil, err
	}

	jobAccess, err := k8sClient.getAccessForJobs(ctx, valkey.EnvironmentName, valkey.FullyQualifiedName(), valkey.TeamSlug)
	if err != nil {
		return nil, err
	}

	all := make([]*ValkeyAccess, 0)
	all = append(all, applicationAccess...)
	all = append(all, jobAccess...)

	if orderBy == nil {
		orderBy = &ValkeyAccessOrder{
			Field:     "ACCESS",
			Direction: model.OrderDirectionAsc,
		}
	}
	SortFilterValkeyAccess.Sort(ctx, all, orderBy.Field, orderBy.Direction)

	ret := pagination.Slice(all, page)
	return pagination.NewConnection(ret, page, len(all)), nil
}

// An unreachable Aiven degrades to the spec value rather than failing: the field is non-null the
// whole way up to the team query, so an error here would blank the entire response.
func GetValkeyVersion(ctx context.Context, v *Valkey) (*ValkeyVersion, error) {
	project, err := aiven.GetProject(ctx, v.EnvironmentName)
	if err != nil {
		return nil, err
	}

	major := v.MajorVersion
	var actual *string

	reported, err := fromContext(ctx).versionLoader.Load(ctx, aiven.DataLoaderKey{
		Project:     project.ID,
		ServiceName: v.FullyQualifiedName(),
	})
	if err != nil {
		// Aiven does not hold the instance until pgrator has reconciled it.
		if !aiven.IsNotFound(err) {
			fromContext(ctx).log.WithError(err).Warnf("fetching Valkey version for %q", v.FullyQualifiedName())
		}
	} else if reported != "" {
		actual = new(reported)
	}

	// The reconciler adopts a running version newer than the spec, so the spec value on its own is
	// not where the instance is heading.
	if resolved, err := major.toPgrator().Resolve(reported); err == nil {
		major = valkeyMajorVersionFromPgrator(resolved)
	} else {
		fromContext(ctx).log.WithError(err).Warnf("resolving Valkey version for %q", v.FullyQualifiedName())
	}

	major = cmp.Or(major, defaultValkeyMajorVersion)

	return &ValkeyVersion{
		DesiredMajor: major,
		Actual:       actual,
	}, nil
}

func ListForWorkload(ctx context.Context, teamSlug slug.Slug, environmentName string, references []nais_io_v1.Valkey, orderBy *ValkeyOrder) (*ValkeyConnection, error) {
	all := fromContext(ctx).watcher.GetByNamespace(
		teamSlug.String(),
		watcher.InCluster(environmentName),
		watcher.WithoutDeleted(),
	)
	allNais := fromContext(ctx).naisWatcher.GetByNamespace(
		teamSlug.String(),
		watcher.InCluster(environmentName),
		watcher.WithoutDeleted(),
	)
	all = append(all, allNais...)
	ret := make([]*Valkey, 0)

	for _, ref := range references {
		for _, d := range watcher.Objects(all) {
			if d.FullyQualifiedName() == instanceNamer(teamSlug, ref.Instance) || d.FullyQualifiedName() == ref.Instance {
				ret = append(ret, d)
			}
		}
	}

	orderValkey(ctx, ret, orderBy)
	conn := pagination.NewConnectionWithoutPagination(ret)
	return pagination.NewFacetableConnection(conn, ret, (*ValkeyFilter)(nil)), nil
}

func orderValkey(ctx context.Context, instances []*Valkey, orderBy *ValkeyOrder) {
	if orderBy == nil {
		orderBy = &ValkeyOrder{
			Field:     "NAME",
			Direction: model.OrderDirectionAsc,
		}
	}

	SortFilterValkey.Sort(ctx, instances, orderBy.Field, orderBy.Direction)
}

func Create(ctx context.Context, input CreateValkeyInput) (*CreateValkeyPayload, error) {
	if err := input.Validate(ctx); err != nil {
		return nil, err
	}
	req, err := iam.CreateResourceCheck(PermissionCreate, input.TeamSlug, input.EnvironmentName, TargetKindValkey, input.Name, nil)
	if err != nil {
		return nil, err
	}
	ctx, err = iam.Check(ctx, req)
	if err != nil {
		return nil, err
	}

	client, err := newK8sClient(ctx, input.EnvironmentName, input.TeamSlug)
	if err != nil {
		return nil, err
	}

	// Ensure there's no existing Aiven Valkey with the same name
	// This can be removed when we manage all valkeys through Console
	_, err = fromContext(ctx).watcher.Get(input.EnvironmentName, input.TeamSlug.String(), instanceNamer(input.TeamSlug, input.Name))
	if err == nil {
		return nil, apierror.Errorf("Valkey with the name %q already exists, but are not yet managed through Console.", input.Name)
	} else if !errors.Is(err, &watcher.ErrorNotFound{}) {
		return nil, err
	}

	res := &naiscrd.Valkey{
		TypeMeta: metav1.TypeMeta{
			Kind:       "Valkey",
			APIVersion: "nais.io/v1",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      input.Name,
			Namespace: input.TeamSlug.String(),
		},
		Spec: naiscrd.ValkeySpec{
			Tier:    toMapperatorTier(input.Tier),
			Memory:  toMapperatorMemory(input.Memory),
			Version: input.Version.toPgrator(),
		},
	}
	res.SetAnnotations(kubernetes.WithCommonAnnotations(nil, authz.ActorFromContext(ctx).User.Identity()))
	kubernetes.SetManagedByConsoleLabel(res)

	if input.MaxMemoryPolicy != nil {
		res.Spec.MaxMemoryPolicy = naiscrd.ValkeyMaxMemoryPolicy(input.MaxMemoryPolicy.ToAivenString())
	}
	if input.NotifyKeyspaceEvents != nil {
		res.Spec.NotifyKeyspaceEvents = *input.NotifyKeyspaceEvents
	}
	if input.Databases != nil {
		res.Spec.Databases = input.Databases
	}

	if input.PersistenceDisabled != nil {
		res.Spec.Persistence = &naiscrd.ValkeyPersistence{
			Disabled: *input.PersistenceDisabled,
		}
	}

	obj, err := kubernetes.ToUnstructured(res)
	if err != nil {
		return nil, err
	}

	// TODO: fix
	if input.Databases != nil {
		// Must be stored and read as float64 for the integration tests to work.
		err := unstructured.SetNestedField(obj.Object, float64(*input.Databases), "spec", "databases")
		if err != nil {
			return nil, err
		}
	}

	if _, err = client.Create(ctx, obj, metav1.CreateOptions{}); err != nil {
		if k8serrors.IsAlreadyExists(err) {
			return nil, apierror.ErrAlreadyExists
		}
		return nil, err
	}

	err = activitylog.Create(ctx, activitylog.CreateInput{
		Action:          activitylog.ActivityLogEntryActionCreated,
		Actor:           authz.ActorFromContext(ctx).User,
		ResourceType:    ActivityLogEntryResourceTypeValkey,
		ResourceName:    input.Name,
		EnvironmentName: new(input.EnvironmentName),
		TeamSlug:        new(input.TeamSlug),
	})
	if err != nil {
		return nil, err
	}

	valkey, err := toValkeyFromNais(res, input.EnvironmentName)
	if err != nil {
		return nil, err
	}

	return &CreateValkeyPayload{
		Valkey: valkey,
	}, nil
}

func Update(ctx context.Context, input UpdateValkeyInput) (*UpdateValkeyPayload, error) {
	if err := input.Validate(ctx); err != nil {
		return nil, err
	}

	client, err := newK8sClient(ctx, input.EnvironmentName, input.TeamSlug)
	if err != nil {
		return nil, err
	}

	valkey, err := iam.GetResourceForWrite(ctx, client, PermissionUpdate, input.TeamSlug, input.EnvironmentName, TargetKindValkey, input.Name, input.Labels)
	if err != nil {
		return nil, err
	}

	concreteValkey, err := kubernetes.ToConcrete[naiscrd.Valkey](valkey)
	if err != nil {
		return nil, err
	}

	changes := make([]*ValkeyUpdatedActivityLogEntryDataUpdatedField, 0)
	updateFuncs := []func(*naiscrd.Valkey, UpdateValkeyInput) ([]*ValkeyUpdatedActivityLogEntryDataUpdatedField, error){
		updateTier,
		updateMemory,
		func(v *naiscrd.Valkey, in UpdateValkeyInput) ([]*ValkeyUpdatedActivityLogEntryDataUpdatedField, error) {
			return updateVersion(ctx, v, in)
		},
		updateMaxMemoryPolicy,
		updateNotifyKeyspaceEvents,
		updateDatabases,
		updatePersistence,
		updateLabels,
	}

	for _, f := range updateFuncs {
		res, err := f(concreteValkey, input)
		if err != nil {
			return nil, err
		}
		changes = append(changes, res...)
	}

	if len(changes) == 0 {
		v, err := kubernetes.ToConcrete[naiscrd.Valkey](valkey)
		if err != nil {
			return nil, err
		}
		vk, err := toValkeyFromNais(v, input.EnvironmentName)
		if err != nil {
			return nil, err
		}

		return &UpdateValkeyPayload{
			Valkey: vk,
		}, nil
	}

	obj, err := kubernetes.ToUnstructured(concreteValkey)
	if err != nil {
		return nil, err
	}

	obj.SetAnnotations(kubernetes.WithCommonAnnotations(obj.GetAnnotations(), authz.ActorFromContext(ctx).User.Identity()))

	ret, err := client.Update(ctx, obj, metav1.UpdateOptions{})
	if err != nil {
		// The only record of a rejected update; the activity log is written on success alone.
		fromContext(ctx).log.WithError(err).Warnf("updating Valkey %s/%s to %+v", input.TeamSlug, input.Name, concreteValkey.Spec)
		return nil, err
	}

	err = activitylog.Create(ctx, activitylog.CreateInput{
		Action:          activitylog.ActivityLogEntryActionUpdated,
		Actor:           authz.ActorFromContext(ctx).User,
		ResourceType:    ActivityLogEntryResourceTypeValkey,
		ResourceName:    input.Name,
		EnvironmentName: new(input.EnvironmentName),
		TeamSlug:        new(input.TeamSlug),
		Data: ValkeyUpdatedActivityLogEntryData{
			UpdatedFields: changes,
		},
	})
	if err != nil {
		return nil, err
	}

	retValkey, err := kubernetes.ToConcrete[naiscrd.Valkey](ret)
	if err != nil {
		return nil, err
	}

	valkeyUpdated, err := toValkeyFromNais(retValkey, input.EnvironmentName)
	if err != nil {
		return nil, err
	}

	return &UpdateValkeyPayload{
		Valkey: valkeyUpdated,
	}, nil
}

func CreateValkeyCredentials(ctx context.Context, input CreateValkeyCredentialsInput) (*CreateValkeyCredentialsPayload, error) {
	// Strip "valkey-<team>-" prefix if the user provided the full Kubernetes resource name.
	// Aivenator expects the short instance name and prepends "valkey-<namespace>-" itself.
	instanceName := strings.TrimPrefix(input.InstanceName, NamePrefix(input.TeamSlug))
	reqCheck, err := AivenServiceCheck(ctx, PermissionCredentialsCreate, input.TeamSlug, input.EnvironmentName, input.InstanceName)
	if err != nil {
		return nil, err
	}
	if _, err := iam.Check(ctx, reqCheck); err != nil {
		return nil, err
	}
	suffix := valkeyEnvVarSuffix(instanceName)
	req := aivencredentials.CredentialRequest{
		TeamSlug:        input.TeamSlug,
		EnvironmentName: input.EnvironmentName,
		InstanceName:    instanceName,
		TTL:             input.TTL,
		Permission:      input.Permission.String(),
		MaxTTL:          aivencredentials.MaxTTLDefault,
		BuildSpec: func(namespace, secretName string, expiresAt time.Time) map[string]any {
			return map[string]any{
				"protected": true,
				"expiresAt": expiresAt.Format(time.RFC3339),
				"valkey": []any{
					map[string]any{
						"instance":   instanceName,
						"access":     input.Permission.AivenAccess(),
						"secretName": secretName,
					},
				},
			}
		},
		ExtractCreds: func(data map[string]string) any {
			port, _ := strconv.Atoi(data[fmt.Sprintf("VALKEY_PORT_%s", suffix)])
			return &ValkeyCredentials{
				Username: data[fmt.Sprintf("VALKEY_USERNAME_%s", suffix)],
				Password: data[fmt.Sprintf("VALKEY_PASSWORD_%s", suffix)],
				Host:     data[fmt.Sprintf("VALKEY_HOST_%s", suffix)],
				Port:     port,
				URI:      data[fmt.Sprintf("VALKEY_URI_%s", suffix)],
			}
		},
	}
	result, err := aivencredentials.CreateCredentials(ctx, ActivityLogEntryResourceTypeValkey, req)
	if err != nil {
		return nil, err
	}

	err = activitylog.Create(ctx, activitylog.CreateInput{
		Action:          activitylog.ActivityLogEntryActionCredentialsCreated,
		Actor:           authz.ActorFromContext(ctx).User,
		ResourceType:    ActivityLogEntryResourceTypeValkey,
		ResourceName:    req.InstanceName,
		EnvironmentName: &req.EnvironmentName,
		TeamSlug:        &req.TeamSlug,
		Data: ValkeyCredentialsCreatedActivityLogEntryData{
			Permission: req.Permission,
			TTL:        req.TTL,
		},
	})
	if err != nil {
		fromContext(ctx).log.WithError(err).Warn("failed to create activity log entry")
	}

	return &CreateValkeyCredentialsPayload{Credentials: result.(*ValkeyCredentials)}, nil
}

func AivenServiceCheck(ctx context.Context, perm iam.Permission, teamSlug slug.Slug, environment, name string) (iam.CheckRequest, error) {
	l := fromContext(ctx)
	return aivencredentials.ServiceAccessCheck(ctx, perm, TargetKindValkey, teamSlug, environment, name, NamePrefix(teamSlug), l.naisWatcher, l.watcher)
}

// valkeyEnvVarName matches the Aivenator's key naming convention for Valkey secrets.
// The Aivenator suffixes all Valkey secret keys with the uppercased instance name,
// where non-alphanumeric characters are replaced with underscores.
// For example, instance "my-cache" produces suffix "MY_CACHE", giving keys like "VALKEY_HOST_MY_CACHE".
var valkeyNamePattern = regexp.MustCompile("[^a-z0-9]")

func valkeyEnvVarSuffix(instanceName string) string {
	return strings.ToUpper(valkeyNamePattern.ReplaceAllString(instanceName, "_"))
}

func updateTier(valkey *naiscrd.Valkey, input UpdateValkeyInput) ([]*ValkeyUpdatedActivityLogEntryDataUpdatedField, error) {
	changes := make([]*ValkeyUpdatedActivityLogEntryDataUpdatedField, 0)

	origTier := fromMapperatorTier(valkey.Spec.Tier)
	if input.Tier != origTier {
		changes = append(changes, &ValkeyUpdatedActivityLogEntryDataUpdatedField{
			Field:    "tier",
			OldValue: new(origTier.String()),
			NewValue: new(input.Tier.String()),
		})
	}

	valkey.Spec.Tier = toMapperatorTier(input.Tier)

	return changes, nil
}

func updateMemory(valkey *naiscrd.Valkey, input UpdateValkeyInput) ([]*ValkeyUpdatedActivityLogEntryDataUpdatedField, error) {
	changes := make([]*ValkeyUpdatedActivityLogEntryDataUpdatedField, 0)

	origMemory := fromMapperatorMemory(valkey.Spec.Memory)
	if input.Memory != origMemory {
		changes = append(changes, &ValkeyUpdatedActivityLogEntryDataUpdatedField{
			Field:    "memory",
			OldValue: new(origMemory.String()),
			NewValue: new(input.Memory.String()),
		})
	}

	valkey.Spec.Memory = toMapperatorMemory(input.Memory)

	return changes, nil
}

// Whether the step is legal is pgrator's call, made by admission on the write.
func updateVersion(ctx context.Context, valkey *naiscrd.Valkey, input UpdateValkeyInput) ([]*ValkeyUpdatedActivityLogEntryDataUpdatedField, error) {
	reported, err := reportedValkeyVersion(ctx, valkey, input.EnvironmentName)
	if err != nil {
		return nil, err
	}

	origVersion := valkey.Spec.Version
	// Resolve errors when it cannot order the two, and the stored version stands.
	resolved, _ := origVersion.Resolve(reported)
	valkey.Spec.Version = cmp.Or(input.Version.toPgrator(), resolved, origVersion)
	if valkey.Spec.Version == origVersion {
		return nil, nil
	}

	var oldValue *string
	if origVersion != "" {
		oldValue = new(string(origVersion))
	}

	return []*ValkeyUpdatedActivityLogEntryDataUpdatedField{{
		Field:    "version",
		OldValue: oldValue,
		NewValue: new(string(valkey.Spec.Version)),
	}}, nil
}

func reportedValkeyVersion(ctx context.Context, valkey *naiscrd.Valkey, environmentName string) (string, error) {
	project, err := aiven.GetProject(ctx, environmentName)
	if err != nil {
		return "", err
	}

	reported, err := fromContext(ctx).versionLoader.Load(ctx, aiven.DataLoaderKey{
		Project:     project.ID,
		ServiceName: fullyQualifiedName(slug.Slug(valkey.Namespace), valkey.Name),
	})
	if err != nil && !aiven.IsNotFound(err) {
		return "", err
	}

	return reported, nil
}

func updateMaxMemoryPolicy(valkey *naiscrd.Valkey, input UpdateValkeyInput) ([]*ValkeyUpdatedActivityLogEntryDataUpdatedField, error) {
	if input.MaxMemoryPolicy == nil {
		return nil, nil
	}

	if string(valkey.Spec.MaxMemoryPolicy) == input.MaxMemoryPolicy.ToAivenString() {
		return nil, nil
	}

	var oldMMP *string
	if valkey.Spec.MaxMemoryPolicy != "" {
		old, err := ValkeyMaxMemoryPolicyFromAivenString(valkey.Spec.MaxMemoryPolicy)
		if err != nil {
			return nil, fmt.Errorf("parsing existing max memory policy: %w", err)
		}
		oldMMP = new(old.String())
	}

	changes := make([]*ValkeyUpdatedActivityLogEntryDataUpdatedField, 0)

	changes = append(changes, &ValkeyUpdatedActivityLogEntryDataUpdatedField{
		Field:    "maxMemoryPolicy",
		OldValue: oldMMP,
		NewValue: new(input.MaxMemoryPolicy.String()),
	})

	valkey.Spec.MaxMemoryPolicy = naiscrd.ValkeyMaxMemoryPolicy(input.MaxMemoryPolicy.ToAivenString())

	return changes, nil
}

func updateNotifyKeyspaceEvents(valkey *naiscrd.Valkey, input UpdateValkeyInput) ([]*ValkeyUpdatedActivityLogEntryDataUpdatedField, error) {
	if input.NotifyKeyspaceEvents == nil {
		return nil, nil
	}

	if valkey.Spec.NotifyKeyspaceEvents == *input.NotifyKeyspaceEvents {
		return nil, nil
	}

	changes := make([]*ValkeyUpdatedActivityLogEntryDataUpdatedField, 0)

	var oldValue *string
	if valkey.Spec.NotifyKeyspaceEvents != "" {
		oldValue = new(valkey.Spec.NotifyKeyspaceEvents)
	}
	changes = append(changes, &ValkeyUpdatedActivityLogEntryDataUpdatedField{
		Field:    "notifyKeyspaceEvents",
		OldValue: oldValue,
		NewValue: input.NotifyKeyspaceEvents,
	})

	valkey.Spec.NotifyKeyspaceEvents = *input.NotifyKeyspaceEvents
	return changes, nil
}

func updateDatabases(valkey *naiscrd.Valkey, input UpdateValkeyInput) ([]*ValkeyUpdatedActivityLogEntryDataUpdatedField, error) {
	changes := make([]*ValkeyUpdatedActivityLogEntryDataUpdatedField, 0)

	if input.Databases == nil {
		return changes, nil
	}

	oldValue := valkey.Spec.Databases
	if oldValue != nil && *oldValue == *input.Databases {
		return changes, nil
	}

	changes = append(changes, &ValkeyUpdatedActivityLogEntryDataUpdatedField{
		Field: "databases",
		OldValue: func() *string {
			if oldValue != nil {
				return new(strconv.FormatInt(int64(*oldValue), 10))
			}
			return nil
		}(),
		NewValue: new(strconv.Itoa(*input.Databases)),
	})

	valkey.Spec.Databases = input.Databases

	return changes, nil
}

func updateLabels(valkey *naiscrd.Valkey, input UpdateValkeyInput) ([]*ValkeyUpdatedActivityLogEntryDataUpdatedField, error) {
	if input.Labels == nil {
		return nil, nil
	}

	existing := valkey.GetLabels()
	oldValue := formatUserLabels(model.UserLabels(existing))

	merged := model.MergeUserLabels(existing, input.Labels)
	newValue := formatUserLabels(model.UserLabels(merged))

	if oldValue == newValue {
		return nil, nil
	}

	valkey.SetLabels(merged)

	return []*ValkeyUpdatedActivityLogEntryDataUpdatedField{
		{
			Field:    "labels",
			OldValue: &oldValue,
			NewValue: &newValue,
		},
	}, nil
}

func formatUserLabels(labels []*model.ResourceLabel) string {
	parts := make([]string, 0, len(labels))
	for _, l := range labels {
		parts = append(parts, l.Key+"="+l.Value)
	}
	return strings.Join(parts, ", ")
}

func updatePersistence(valkey *naiscrd.Valkey, input UpdateValkeyInput) ([]*ValkeyUpdatedActivityLogEntryDataUpdatedField, error) {
	if input.PersistenceDisabled == nil {
		return nil, nil
	}

	oldDisabled := false
	if valkey.Spec.Persistence != nil {
		oldDisabled = valkey.Spec.Persistence.Disabled
	}

	if oldDisabled == *input.PersistenceDisabled {
		return nil, nil
	}

	changes := []*ValkeyUpdatedActivityLogEntryDataUpdatedField{
		{
			Field:    "persistenceDisabled",
			OldValue: new(strconv.FormatBool(oldDisabled)),
			NewValue: new(strconv.FormatBool(*input.PersistenceDisabled)),
		},
	}

	valkey.Spec.Persistence = &naiscrd.ValkeyPersistence{
		Disabled: *input.PersistenceDisabled,
	}
	return changes, nil
}

func Delete(ctx context.Context, input DeleteValkeyInput) (*DeleteValkeyPayload, error) {
	if err := input.Validate(ctx); err != nil {
		return nil, err
	}

	client, err := newK8sClient(ctx, input.EnvironmentName, input.TeamSlug)
	if err != nil {
		return nil, err
	}

	valkey, err := iam.GetResourceForWrite(ctx, client, PermissionDelete, input.TeamSlug, input.EnvironmentName, TargetKindValkey, input.Name, nil)
	if err != nil {
		return nil, err
	}

	if !kubernetes.HasManagedByConsoleLabel(valkey) {
		return nil, apierror.Errorf("Valkey %s/%s is not managed by Console", input.TeamSlug, input.Name)
	}

	annotations := valkey.GetAnnotations()
	if annotations == nil {
		annotations = make(map[string]string)
	}
	if annotations[api.AllowDeletionAnnotation] != "true" {
		annotations[api.AllowDeletionAnnotation] = "true"
		valkey.SetAnnotations(annotations)

		valkey, err = client.Update(ctx, valkey, metav1.UpdateOptions{})
		if err != nil {
			return nil, fmt.Errorf("set allow deletion annotation: %w", err)
		}
	}

	rv := valkey.GetResourceVersion()
	if err := client.Delete(ctx, input.Name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{ResourceVersion: &rv}}); err != nil {
		return nil, err
	}

	if err = activitylog.Create(ctx, activitylog.CreateInput{
		Action:          activitylog.ActivityLogEntryActionDeleted,
		Actor:           authz.ActorFromContext(ctx).User,
		ResourceType:    ActivityLogEntryResourceTypeValkey,
		ResourceName:    input.Name,
		EnvironmentName: new(input.EnvironmentName),
		TeamSlug:        new(input.TeamSlug),
	}); err != nil {
		return nil, err
	}

	return &DeleteValkeyPayload{
		ValkeyDeleted: new(true),
	}, nil
}

func State(ctx context.Context, v *Valkey) (ValkeyState, error) {
	project, err := aiven.GetProject(ctx, v.EnvironmentName)
	if err != nil {
		return ValkeyStateUnknown, err
	}
	aivenProject := project.ID

	s, err := fromContext(ctx).aivenClient.ServiceGet(ctx, aivenProject, v.FullyQualifiedName())
	if err != nil {
		// The Valkey instance may not have been created in Aiven yet, or it has been deleted.
		// In both cases, we return "unknown" state rather than an error.
		if aiven.IsNotFound(err) {
			return ValkeyStateUnknown, nil
		}
		return ValkeyStateUnknown, err
	}

	switch s.State {
	case "RUNNING":
		return ValkeyStateRunning, nil
	case "REBALANCING":
		return ValkeyStateRebalancing, nil
	case "REBUILDING":
		return ValkeyStateRebuilding, nil
	case "POWEROFF":
		return ValkeyStatePoweroff, nil
	default:
		return ValkeyStateUnknown, nil
	}
}

func toMapperatorTier(tier ValkeyTier) naiscrd.ValkeyTier {
	switch tier {
	case ValkeyTierSingleNode:
		return naiscrd.ValkeyTierSingleNode
	case ValkeyTierHighAvailability:
		return naiscrd.ValkeyTierHighAvailability
	default:
		return ""
	}
}

func fromMapperatorTier(tier naiscrd.ValkeyTier) ValkeyTier {
	switch tier {
	case naiscrd.ValkeyTierSingleNode:
		return ValkeyTierSingleNode
	case naiscrd.ValkeyTierHighAvailability:
		return ValkeyTierHighAvailability
	default:
		return ""
	}
}

func toMapperatorMemory(memory ValkeyMemory) naiscrd.ValkeyMemory {
	switch memory {
	case ValkeyMemoryGB1:
		return naiscrd.ValkeyMemory1GB
	case ValkeyMemoryGB4:
		return naiscrd.ValkeyMemory4GB
	case ValkeyMemoryGB8:
		return naiscrd.ValkeyMemory8GB
	case ValkeyMemoryGB14:
		return naiscrd.ValkeyMemory14GB
	case ValkeyMemoryGB28:
		return naiscrd.ValkeyMemory28GB
	case ValkeyMemoryGB56:
		return naiscrd.ValkeyMemory56GB
	case ValkeyMemoryGB112:
		return naiscrd.ValkeyMemory112GB
	case ValkeyMemoryGB200:
		return naiscrd.ValkeyMemory200GB
	default:
		return ""
	}
}

func fromMapperatorMemory(memory naiscrd.ValkeyMemory) ValkeyMemory {
	switch memory {
	case naiscrd.ValkeyMemory1GB:
		return ValkeyMemoryGB1
	case naiscrd.ValkeyMemory4GB:
		return ValkeyMemoryGB4
	case naiscrd.ValkeyMemory8GB:
		return ValkeyMemoryGB8
	case naiscrd.ValkeyMemory14GB:
		return ValkeyMemoryGB14
	case naiscrd.ValkeyMemory28GB:
		return ValkeyMemoryGB28
	case naiscrd.ValkeyMemory56GB:
		return ValkeyMemoryGB56
	case naiscrd.ValkeyMemory112GB:
		return ValkeyMemoryGB112
	case naiscrd.ValkeyMemory200GB:
		return ValkeyMemoryGB200
	default:
		return ""
	}
}

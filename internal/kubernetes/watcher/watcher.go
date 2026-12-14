package watcher

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/nais/api/internal/environmentmapper"
	"github.com/sirupsen/logrus"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/tools/cache"
)

type WatchOption func(*watcherSettings)

func WithConverter(fn func(o *unstructured.Unstructured, environmentName string) (obj any, ok bool)) WatchOption {
	return func(m *watcherSettings) {
		m.converter = fn
	}
}

func WithTransformer(fn cache.TransformFunc) WatchOption {
	return func(m *watcherSettings) {
		m.transformer = fn
	}
}

func WithIndexers(indexers cache.Indexers) WatchOption {
	return func(m *watcherSettings) {
		m.indexers = indexers
	}
}

func WithGVR(gvr schema.GroupVersionResource) WatchOption {
	return func(m *watcherSettings) {
		m.gvr = &gvr
	}
}

func WithInformerFilter(labelSelector string) WatchOption {
	return func(m *watcherSettings) {
		m.filterLabelSelector = labelSelector
	}
}

type watcherSettings struct {
	converter           func(o *unstructured.Unstructured, environmentName string) (obj any, ok bool)
	transformer         cache.TransformFunc
	indexers            cache.Indexers
	gvr                 *schema.GroupVersionResource
	filterLabelSelector string
}

type WatcherHook[T Object] func(cluster string, obj T)

type Watcher[T Object] struct {
	watchers         []*clusterWatcher[T]
	environmentNames []string
	log              logrus.FieldLogger
	resourceCounter  metric.Int64UpDownCounter
	watchedType      string
	onAdd            WatcherHook[T]
	onUpdate         WatcherHook[T]
	onRemove         WatcherHook[T]
}

func newWatcher[T Object](mgr *Manager, obj T, settings *watcherSettings, log logrus.FieldLogger) *Watcher[T] {
	w := &Watcher[T]{
		log:             log,
		resourceCounter: mgr.resourceCounter,
	}
	for cluster, client := range mgr.managers {
		environmentName := environmentmapper.EnvironmentName(cluster)
		watcher, gvr := newClusterWatcher(client, environmentName, w, obj, settings, log.WithField("cluster", environmentName))
		if !watcher.isRegistered {
			continue
		}
		w.watchedType = gvr.String()

		w.watchers = append(w.watchers, watcher)
		w.environmentNames = append(w.environmentNames, environmentName)
		mgr.addCacheSync(environmentName, gvr.String(), watcher.informer.Informer().HasSynced)
	}
	return w
}

func (w *Watcher[T]) Start(ctx context.Context) {
	for _, watcher := range w.watchers {
		go watcher.Start(ctx)
	}
}

func (w *Watcher[T]) Enabled() bool {
	for _, watcher := range w.watchers {
		if watcher.isRegistered {
			return true
		}
	}

	return false
}

// EnvironmentNames returns the environments this watcher watches.
func (w *Watcher[T]) EnvironmentNames() []string {
	return slices.Clone(w.environmentNames)
}

func (w *Watcher[T]) HasSynced(environmentName string) bool {
	for _, watcher := range w.watchers {
		if watcher.cluster == environmentName {
			return watcher.informer.Informer().HasSynced()
		}
	}
	return false
}

func (w *Watcher[T]) WaitForCacheSync(ctx context.Context) bool {
	synced := make([]cache.InformerSynced, 0, len(w.watchers))
	for _, wat := range w.watchers {
		synced = append(synced, wat.informer.Informer().HasSynced)
	}
	return cache.WaitForCacheSync(ctx.Done(), synced...)
}

func (w *Watcher[T]) add(cluster string, obj T) {
	if w.onAdd != nil {
		w.onAdd(cluster, obj)
	}

	w.resourceCounter.Add(context.TODO(), 1, metric.WithAttributes(
		attribute.String("type", w.watchedType),
		attribute.String("action", "add"),
		attribute.String("cluster", cluster),
	))
	w.log.WithFields(logrus.Fields{
		"cluster":   cluster,
		"name":      obj.GetName(),
		"namespace": obj.GetNamespace(),
	}).Debug("Adding object")
}

func (w *Watcher[T]) remove(cluster string, obj T) {
	if w.onRemove != nil {
		w.onRemove(cluster, obj)
	}

	w.resourceCounter.Add(context.TODO(), 1, metric.WithAttributes(
		attribute.String("type", w.watchedType),
		attribute.String("action", "remove"),
		attribute.String("cluster", cluster),
	))
	w.log.WithFields(logrus.Fields{
		"cluster":   cluster,
		"name":      obj.GetName(),
		"namespace": obj.GetNamespace(),
		"gvr":       w.watchedType,
	}).Debug("Removing object")
}

func (w *Watcher[T]) update(cluster string, obj T) {
	if w.onUpdate != nil {
		w.onUpdate(cluster, obj)
	}
	w.resourceCounter.Add(context.TODO(), 1, metric.WithAttributes(
		attribute.String("type", w.watchedType),
		attribute.String("action", "update"),
		attribute.String("cluster", cluster),
	))
	w.log.WithFields(logrus.Fields{
		"cluster":   cluster,
		"name":      obj.GetName(),
		"namespace": obj.GetNamespace(),
		"gvr":       w.watchedType,
	}).Debug("Updating object")
}

func (w *Watcher[T]) All() []*EnvironmentWrapper[T] {
	ret := make([]*EnvironmentWrapper[T], 0)
	for _, wat := range w.watchers {
		objs, err := wat.informer.Lister().List(labels.Everything())
		if err != nil {
			w.log.WithError(err).Error("listing objects")
			continue
		}

		for _, obj := range objs {
			if o, ok := wat.convert(obj.(*unstructured.Unstructured)); ok {
				ret = append(ret, &EnvironmentWrapper[T]{
					Obj:     o,
					Cluster: wat.cluster,
				})
			}
		}

	}

	return ret
}

func (w *Watcher[T]) GetByIndex(indexName, value string) []*EnvironmentWrapper[T] {
	ret := make([]*EnvironmentWrapper[T], 0)
	for _, wat := range w.watchers {
		objs, err := wat.informer.Informer().GetIndexer().ByIndex(indexName, value)
		if err != nil {
			w.log.WithError(err).Error("looking up indexed objects")
			continue
		}
		for _, obj := range objs {
			if o, ok := wat.convert(obj.(*unstructured.Unstructured)); ok {
				ret = append(ret, &EnvironmentWrapper[T]{Obj: o, Cluster: wat.cluster})
			}
		}
	}
	slices.SortFunc(ret, func(i, j *EnvironmentWrapper[T]) int {
		return strings.Compare(i.GetName(), j.GetName())
	})
	return ret
}

func (w *Watcher[T]) Get(cluster, namespace, name string) (T, error) {
	var nilish T
	for _, wat := range w.watchers {
		if wat.cluster != cluster {
			continue
		}

		var obj runtime.Object
		var err error
		if namespace == "" {
			obj, err = wat.informer.Lister().Get(name)
		} else {
			obj, err = wat.informer.Lister().ByNamespace(namespace).Get(name)
		}
		if err != nil {
			if errors.IsNotFound(err) {
				return nilish, &ErrorNotFound{
					Cluster:   cluster,
					Namespace: namespace,
					Name:      name,
				}
			}
			return nilish, err
		}

		if o, ok := wat.convert(obj.(*unstructured.Unstructured)); ok {
			return o, nil
		}
	}
	// return w.datastore.Get(cluster, namespace, name)
	return nilish, &ErrorNotFound{
		Cluster:   cluster,
		Namespace: namespace,
		Name:      name,
	}
}

func (w *Watcher[T]) GetByCluster(cluster string, filter ...Filter) []*EnvironmentWrapper[T] {
	opts := &filterOptions{
		labels: labels.Everything(),
	}
	for _, f := range filter {
		f(opts)
	}

	// return w.datastore.GetByCluster(cluster, filter...)
	ret := make([]*EnvironmentWrapper[T], 0)
	for _, wat := range w.watchers {
		if wat.cluster != cluster {
			continue
		}

		objs, err := wat.informer.Lister().List(opts.labels)
		if err != nil {
			w.log.WithError(err).Error("listing objects")
			continue
		}

		for _, obj := range objs {
			uo := obj.(*unstructured.Unstructured)
			if o, ok := wat.convert(uo); ok {
				if opts.withoutDeleted && uo.GetDeletionTimestamp() != nil {
					continue
				}
				ret = append(ret, &EnvironmentWrapper[T]{
					Obj:     o,
					Cluster: wat.cluster,
				})
			}
		}
	}

	slices.SortFunc(ret, func(i, j *EnvironmentWrapper[T]) int {
		return strings.Compare(i.GetName(), j.GetName())
	})

	return ret
}

func (w *Watcher[T]) GetByNamespace(namespace string, filter ...Filter) []*EnvironmentWrapper[T] {
	return w.getByNamespace(namespace, nil, filter...)
}

func (w *Watcher[T]) GetByNamespaceWithFields(namespace string, fields ...[]string) []*EnvironmentWrapper[T] {
	return w.getByNamespace(namespace, fields)
}

func (w *Watcher[T]) getByNamespace(namespace string, fields [][]string, filter ...Filter) []*EnvironmentWrapper[T] {
	opts := &filterOptions{
		labels: labels.Everything(),
	}
	for _, f := range filter {
		f(opts)
	}

	// return w.datastore.GetByNamespace(namespace, filter...)
	ret := make([]*EnvironmentWrapper[T], 0)
	for _, wat := range w.watchers {
		if len(opts.clusters) > 0 && !slices.Contains(opts.clusters, wat.cluster) {
			continue
		}

		objs, err := wat.informer.Lister().ByNamespace(namespace).List(opts.labels)
		if err != nil {
			w.log.WithError(err).Error("listing objects")
			continue
		}

		for _, obj := range objs {
			uo := obj.(*unstructured.Unstructured)
			if len(fields) > 0 {
				projected, err := projectFields(uo, fields)
				if err != nil {
					w.log.WithError(err).WithField("name", uo.GetName()).Error("projecting object fields")
					continue
				}
				uo = projected
			}
			if o, ok := wat.convert(uo); ok {
				if opts.withoutDeleted && uo.GetDeletionTimestamp() != nil {
					continue
				}
				ret = append(ret, &EnvironmentWrapper[T]{
					Obj:     o,
					Cluster: wat.cluster,
				})
			}
		}
	}

	slices.SortFunc(ret, func(i, j *EnvironmentWrapper[T]) int {
		return strings.Compare(i.GetName(), j.GetName())
	})

	return ret
}

func projectFields(obj *unstructured.Unstructured, fields [][]string) (*unstructured.Unstructured, error) {
	projected := &unstructured.Unstructured{Object: map[string]any{}}
	projected.SetName(obj.GetName())
	projected.SetNamespace(obj.GetNamespace())
	for _, field := range fields {
		value, found, err := unstructured.NestedFieldNoCopy(obj.Object, field...)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", strings.Join(field, "."), err)
		}
		if !found {
			continue
		}
		if err := unstructured.SetNestedField(projected.Object, value, field...); err != nil {
			return nil, fmt.Errorf("copy %s: %w", strings.Join(field, "."), err)
		}
	}
	return projected, nil
}

// Delete will delete the resource using an imperonated client.
func (w *Watcher[T]) Delete(ctx context.Context, cluster, namespace string, name string) error {
	for _, watcher := range w.watchers {
		if watcher.cluster == cluster {
			return watcher.Delete(ctx, namespace, name)
		}
	}

	return &ErrorNotFound{
		Cluster:   cluster,
		Namespace: namespace,
		Name:      name,
	}
}

func (w *Watcher[T]) ImpersonatedClient(ctx context.Context, cluster string, opts ...ImpersonatedClientOption) (dynamic.NamespaceableResourceInterface, error) {
	for _, watcher := range w.watchers {
		if watcher.cluster == cluster {
			return watcher.ImpersonatedClient(ctx, opts...)
		}
	}

	return nil, w.unknownEnvironmentError(cluster)
}

func (w *Watcher[T]) ImpersonatedClientWithNamespace(ctx context.Context, cluster, namespace string, opts ...ImpersonatedClientOption) (dynamic.ResourceInterface, error) {
	c, err := w.ImpersonatedClient(ctx, cluster, opts...)
	if err != nil {
		return nil, err
	}

	return c.Namespace(namespace), nil
}

func (w *Watcher[T]) SystemAuthenticatedClient(ctx context.Context, cluster string, opts ...ImpersonatedClientOption) (dynamic.NamespaceableResourceInterface, error) {
	for _, watcher := range w.watchers {
		if watcher.cluster == cluster {
			return watcher.SystemAuthenticatedClient(ctx, opts...)
		}
	}

	return nil, w.unknownEnvironmentError(cluster)
}

func (w *Watcher[T]) unknownEnvironmentError(cluster string) error {
	return &ErrorUnknownEnvironment{Environment: cluster, Valid: w.environmentNames}
}

func (w *Watcher[T]) OnRemove(fn WatcherHook[T]) {
	w.onRemove = fn
}

func (w *Watcher[T]) OnUpdate(fn WatcherHook[T]) {
	w.onUpdate = fn
}

func (w *Watcher[T]) OnAdd(fn WatcherHook[T]) {
	w.onAdd = fn
}

func Objects[T Object](list []*EnvironmentWrapper[T]) []T {
	ret := make([]T, len(list))
	for i, obj := range list {
		ret[i] = obj.Obj
	}
	return ret
}

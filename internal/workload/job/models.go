package job

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/nais/api/internal/graph/ident"
	"github.com/nais/api/internal/graph/model"
	"github.com/nais/api/internal/graph/pagination"
	"github.com/nais/api/internal/slug"
	"github.com/nais/api/internal/workload"
	"github.com/nais/api/internal/workload/application"
	nais_io_v1 "github.com/nais/liberator/pkg/apis/nais.io/v1"
	"github.com/robfig/cron/v3"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

type JobConnection = pagination.FacetableConnection[*Job, *TeamJobsFilter]

type (
	JobEdge                  = pagination.Edge[*Job]
	JobRunConnection         = pagination.Connection[*JobRun]
	JobRunEdge               = pagination.Edge[*JobRun]
	JobRunInstanceConnection = pagination.Connection[*JobRunInstance]
	JobRunInstanceEdge       = pagination.Edge[*JobRunInstance]
)

type JobRunInstance struct {
	Name     string    `json:"name"`
	Restarts int       `json:"restarts"`
	Created  time.Time `json:"created"`

	EnvironmentName string    `json:"-"`
	TeamSlug        slug.Slug `json:"-"`
	ImageString     string    `json:"-"`
	// instance holds the container statuses used to compute the status of the instance.
	instance *application.ApplicationInstance
}

func (i JobRunInstance) Image() *workload.ContainerImage {
	return workload.ParseContainerImage(i.ImageString)
}

func (i JobRunInstance) Status() *JobRunInstanceStatus {
	s := i.instance.Status()
	state := JobRunInstanceStateUnknown
	message := s.Message
	switch s.State {
	case application.ApplicationInstanceStateRunning:
		// Jobs do not receive traffic, so readiness is not relevant.
		state = JobRunInstanceStateRunning
		message = "Running."
		if problem, ok := i.instance.ComponentProblem(); ok {
			message = "Running. " + problem
		}
	case application.ApplicationInstanceStatePending:
		state = JobRunInstanceStatePending
	case application.ApplicationInstanceStateStarting:
		state = JobRunInstanceStateStarting
	case application.ApplicationInstanceStateFailing:
		state = JobRunInstanceStateFailing
	case application.ApplicationInstanceStateTerminated:
		state = JobRunInstanceStateSucceeded
	}
	return &JobRunInstanceStatus{
		State:             state,
		Message:           message,
		LastExitReason:    s.LastExitReason,
		LastExitCode:      s.LastExitCode,
		LastExitTimestamp: s.LastExitTimestamp,
	}
}

type JobRunInstanceStatus struct {
	State             JobRunInstanceState `json:"state"`
	Message           string              `json:"message"`
	LastExitReason    *string             `json:"lastExitReason,omitempty"`
	LastExitCode      *int                `json:"lastExitCode,omitempty"`
	LastExitTimestamp *time.Time          `json:"lastExitTimestamp,omitempty"`
}

type JobRunInstanceState string

const (
	JobRunInstanceStateRunning   JobRunInstanceState = "RUNNING"
	JobRunInstanceStatePending   JobRunInstanceState = "PENDING"
	JobRunInstanceStateStarting  JobRunInstanceState = "STARTING"
	JobRunInstanceStateFailing   JobRunInstanceState = "FAILING"
	JobRunInstanceStateSucceeded JobRunInstanceState = "SUCCEEDED"
	JobRunInstanceStateUnknown   JobRunInstanceState = "UNKNOWN"
)

var AllJobRunInstanceState = []JobRunInstanceState{
	JobRunInstanceStateRunning,
	JobRunInstanceStatePending,
	JobRunInstanceStateStarting,
	JobRunInstanceStateFailing,
	JobRunInstanceStateSucceeded,
	JobRunInstanceStateUnknown,
}

func (e JobRunInstanceState) IsValid() bool {
	return slices.Contains(AllJobRunInstanceState, e)
}

func (e JobRunInstanceState) String() string {
	return string(e)
}

func (e *JobRunInstanceState) UnmarshalGQL(v any) error {
	str, ok := v.(string)
	if !ok {
		return fmt.Errorf("enums must be strings")
	}

	*e = JobRunInstanceState(str)
	if !e.IsValid() {
		return fmt.Errorf("%s is not a valid JobRunInstanceState", str)
	}
	return nil
}

func (e JobRunInstanceState) MarshalGQL(w io.Writer) {
	fmt.Fprint(w, strconv.Quote(e.String()))
}

func (JobRunInstance) IsNode() {}

type Job struct {
	workload.Base
	Labels []*model.ResourceLabel  `json:"labels"`
	Spec   *nais_io_v1.NaisjobSpec `json:"-"`
}

func (Job) IsNode()           {}
func (Job) IsSearchNode()     {}
func (Job) IsWorkload()       {}
func (Job) IsActivityLogger() {}

func (j *Job) GetLabels() []*model.ResourceLabel {
	return j.Labels
}

// GetSecrets returns a list of secret names used by the job
func (j *Job) GetSecrets() []string {
	ret := make([]string, 0)
	for _, v := range j.Spec.EnvFrom {
		if v.Secret != "" {
			ret = append(ret, v.Secret)
		}
	}
	for _, v := range j.Spec.FilesFrom {
		if v.Secret != "" {
			ret = append(ret, v.Secret)
		}
	}
	return ret
}

// GetConfigs returns a list of config names used by the job
func (j *Job) GetConfigs() []string {
	ret := make([]string, 0)
	for _, v := range j.Spec.EnvFrom {
		if v.ConfigMap != "" {
			ret = append(ret, v.ConfigMap)
		}
	}
	for _, v := range j.Spec.FilesFrom {
		if v.ConfigMap != "" {
			ret = append(ret, v.ConfigMap)
		}
	}
	return ret
}

type JobManifest struct {
	Content string `json:"content"`
}

func (JobManifest) IsWorkloadManifest() {}

type JobSchedule struct {
	Expression string     `json:"expression"`
	TimeZone   string     `json:"timeZone"`
	NextRun    *time.Time `json:"nextRun"`
}

type JobRun struct {
	Name            string         `json:"name"`
	StartTime       *time.Time     `json:"startTime"`
	Trigger         *JobRunTrigger `json:"-"`
	CreationTime    time.Time      `json:"-"`
	EnvironmentName string         `json:"-"`
	TeamSlug        slug.Slug      `json:"-"`
	Failed          bool           `json:"-"`
	Message         string         `json:"-"`

	spec *batchv1.Job
}

func (JobRun) IsNode() {}

func (j JobRun) ID() ident.Ident {
	return newJobRunIdent(j.TeamSlug, j.EnvironmentName, j.Name)
}

func (j *JobRun) RawLabels() map[string]string {
	if j == nil || j.spec == nil {
		return nil
	}
	return j.spec.GetLabels()
}

func (j JobRunInstance) ID() ident.Ident {
	return newJobRunInstanceIdent(j.TeamSlug, j.EnvironmentName, j.Name)
}

func (j *JobRun) Status() *JobRunStatus {
	if j.spec.Status.StartTime == nil {
		return &JobRunStatus{
			State:   JobRunStatePending,
			Message: "Pending",
		}
	}

	if ptr.Deref(j.spec.Status.Ready, 0) > 0 || ptr.Deref(j.spec.Status.Terminating, 0) > 0 {
		return &JobRunStatus{
			State:   JobRunStateRunning,
			Message: "Running",
		}
	}

	if j.spec.Status.CompletionTime == nil {
		for _, cs := range j.spec.Status.Conditions {
			if cs.Status == corev1.ConditionTrue && cs.Type == batchv1.JobFailed {
				return &JobRunStatus{
					State:   JobRunStateFailed,
					Message: cs.Message,
				}
			}
		}

		return &JobRunStatus{
			State:   JobRunStateRunning,
			Message: "Running",
		}
	}

	return &JobRunStatus{
		State:   JobRunStateSucceeded,
		Message: "Succeeded",
	}
}

func (j *JobRun) CompletionTime() *time.Time {
	switch j.Status().State {
	case JobRunStateSucceeded:
		return &j.spec.Status.CompletionTime.Time
	case JobRunStateFailed:
		for _, cs := range j.spec.Status.Conditions {
			if cs.Status == corev1.ConditionTrue && cs.Type == batchv1.JobFailed {
				return &cs.LastTransitionTime.Time
			}
		}

		return nil
	default:
		return nil
	}
}

func (j *JobRun) Image() *workload.ContainerImage {
	return workload.ParseContainerImage(j.spec.Spec.Template.Spec.Containers[0].Image)
}

// Duration returns the duration of the job run.
func (j *JobRun) Duration() time.Duration {
	if j.spec.Status.StartTime == nil {
		return 0
	}

	if j.spec.Status.CompletionTime != nil {
		return j.spec.Status.CompletionTime.Sub(j.spec.Status.StartTime.Time)
	}

	if failed := failedTime(j.spec); failed != nil {
		return failed.Sub(j.spec.Status.StartTime.Time)
	}

	return time.Since(j.spec.Status.StartTime.Time)
}

type JobRunState int

const (
	JobRunStateUnknown JobRunState = iota
	JobRunStatePending
	JobRunStateRunning
	JobRunStateSucceeded
	JobRunStateFailed
)

func (e JobRunState) IsValid() bool {
	switch e {
	case JobRunStateUnknown, JobRunStatePending, JobRunStateRunning, JobRunStateSucceeded, JobRunStateFailed:
		return true
	}
	return false
}

func (e JobRunState) String() string {
	switch e {
	case JobRunStatePending:
		return "PENDING"
	case JobRunStateRunning:
		return "RUNNING"
	case JobRunStateSucceeded:
		return "SUCCEEDED"
	case JobRunStateFailed:
		return "FAILED"
	default:
		return "UNKNOWN"
	}
}

func (e *JobRunState) UnmarshalGQL(v any) error {
	panic("not implemented")
}

func (e JobRunState) MarshalGQL(w io.Writer) {
	fmt.Fprint(w, strconv.Quote(e.String()))
}

func (j Job) ID() ident.Ident {
	return newIdent(j.TeamSlug, j.EnvironmentName, j.Name)
}

type JobOrder struct {
	Field     JobOrderField        `json:"field"`
	Direction model.OrderDirection `json:"direction"`
}

type JobOrderField string

func (e JobOrderField) IsValid() bool {
	return SortFilter.SupportsSort(e)
}

func (e JobOrderField) String() string {
	return string(e)
}

func (e *JobOrderField) UnmarshalGQL(v any) error {
	str, ok := v.(string)
	if !ok {
		return fmt.Errorf("enums must be strings")
	}

	*e = JobOrderField(str)
	if !e.IsValid() {
		return fmt.Errorf("%s is not a valid JobOrderField", str)
	}
	return nil
}

func (e JobOrderField) MarshalGQL(w io.Writer) {
	fmt.Fprint(w, strconv.Quote(e.String()))
}

type JobResources struct {
	Limits   *workload.WorkloadResourceQuantity `json:"limits"`
	Requests *workload.WorkloadResourceQuantity `json:"requests"`
}

func (JobResources) IsWorkloadResources() {}

func (j *Job) Resources() *JobResources {
	ret := &JobResources{
		Limits:   &workload.WorkloadResourceQuantity{},
		Requests: &workload.WorkloadResourceQuantity{},
	}

	resources := j.Spec.Resources
	if resources == nil {
		return ret
	}

	if resources.Limits != nil {
		if q, err := resource.ParseQuantity(resources.Limits.Cpu); err == nil {
			ret.Limits.CPU = new(q.AsApproximateFloat64())
		}

		if m, err := resource.ParseQuantity(resources.Limits.Memory); err == nil {
			ret.Limits.Memory = new(m.Value())
		}
	}

	if resources.Requests != nil {
		if q, err := resource.ParseQuantity(resources.Requests.Cpu); err == nil {
			ret.Requests.CPU = new(q.AsApproximateFloat64())
		}

		if m, err := resource.ParseQuantity(resources.Requests.Memory); err == nil {
			ret.Requests.Memory = new(m.Value())
		}
	}

	return ret
}

func (j *Job) Schedule() *JobSchedule {
	if j.Spec.Schedule == "" {
		return nil
	}

	tz := ptr.Deref(j.Spec.TimeZone, "UTC")
	loc, err := time.LoadLocation(tz)
	if err != nil {
		loc = time.UTC
		tz = "UTC"
	}

	result := &JobSchedule{
		Expression: j.Spec.Schedule,
		TimeZone:   tz,
	}

	parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
	sched, err := parser.Parse(j.Spec.Schedule)
	if err == nil {
		next := sched.Next(time.Now().In(loc))
		result.NextRun = &next
	}

	return result
}

func toGraphJob(job *nais_io_v1.Naisjob, environmentName string) *Job {
	getConditions := func(status nais_io_v1.Status) []metav1.Condition {
		if status.Conditions == nil {
			return nil
		}

		return *status.Conditions
	}

	var logging *nais_io_v1.Logging
	if job.Spec.Observability != nil && job.Spec.Observability.Logging != nil {
		logging = job.Spec.Observability.Logging
	}

	var deletedAt *time.Time
	if job.DeletionTimestamp != nil {
		deletedAt = new(job.DeletionTimestamp.Time)
	}

	imageString := job.GetEffectiveImage()
	if len(imageString) == 0 {
		imageString = job.GetImage()
	}

	return &Job{
		Base: workload.Base{
			Name:                job.Name,
			DeletionStartedAt:   deletedAt,
			EnvironmentName:     environmentName,
			TeamSlug:            slug.Slug(job.Namespace),
			ImageString:         imageString,
			Conditions:          getConditions(job.Status),
			AccessPolicy:        job.Spec.AccessPolicy,
			Annotations:         job.GetAnnotations(),
			RolloutCompleteTime: job.GetStatus().RolloutCompleteTime,
			Type:                workload.TypeJob,
			Logging:             logging,
		},
		Labels: model.UserLabels(job.GetLabels()),
		Spec:   &job.Spec,
	}
}

func ToGraphJobRun(job *batchv1.Job, environmentName string) *JobRun {
	var startTime *time.Time

	if job.Status.StartTime != nil {
		startTime = &job.Status.StartTime.Time
	}

	return &JobRun{
		Name:            job.Name,
		EnvironmentName: environmentName,
		TeamSlug:        slug.Slug(job.Namespace),
		StartTime:       startTime,
		CreationTime:    job.CreationTimestamp.Time,
		Trigger:         trigger(job),
		Failed:          failed(job),
		Message:         statusMessage(job),
		spec:            job,
	}
}

func failed(job *batchv1.Job) bool {
	for _, cond := range job.Status.Conditions {
		if cond.Status == corev1.ConditionTrue && cond.Type == batchv1.JobFailed {
			return true
		}
	}
	return false
}

func trigger(run *batchv1.Job) *JobRunTrigger {
	triggerType := JobRunTriggerTypeAutomatic
	actor := ""

	annotations := run.GetAnnotations()
	for k, v := range annotations {
		if k == "cronjob.kubernetes.io/instantiate" && v == "manual" {
			triggerType = JobRunTriggerTypeManual
			actor = annotations["nais.io/instantiated-by"]
		}
	}
	return &JobRunTrigger{
		Type:  triggerType,
		Actor: &actor,
	}
}

func toGraphJobRunInstance(run *corev1.Pod, environmentName string) *JobRunInstance {
	teamSlug := slug.Slug(run.Namespace)
	instance := application.ToApplicationInstance(run, teamSlug, environmentName, run.GetLabels()["app"])
	return &JobRunInstance{
		Name:            run.Name,
		Restarts:        instance.Restarts,
		Created:         instance.Created,
		EnvironmentName: environmentName,
		TeamSlug:        teamSlug,
		ImageString:     instance.ImageString,
		instance:        instance,
	}
}

type DeleteJobInput struct {
	Name            string    `json:"name"`
	TeamSlug        slug.Slug `json:"teamSlug"`
	EnvironmentName string    `json:"environmentName"`
}

type DeleteJobPayload struct {
	TeamSlug *slug.Slug `json:"-"`
	Success  bool       `json:"success"`
}

type DeleteJobRunInput struct {
	TeamSlug        slug.Slug `json:"teamSlug"`
	EnvironmentName string    `json:"environmentName"`
	RunName         string    `json:"runName"`
}

type DeleteJobRunPayload struct {
	JobName         string    `json:"-"`
	TeamSlug        slug.Slug `json:"-"`
	EnvironmentName string    `json:"-"`
	Success         bool      `json:"success"`
}

type TriggerJobInput struct {
	Name            string    `json:"name"`
	TeamSlug        slug.Slug `json:"teamSlug"`
	EnvironmentName string    `json:"environmentName"`
	RunName         string    `json:"runName"`
}

type TriggerJobPayload struct {
	JobName         string    `json:"jobName"`
	TeamSlug        slug.Slug `json:"teamSlug"`
	EnvironmentName string    `json:"environmentName"`
	JobRun          *JobRun   `json:"jobRun"`
}

type UpdateJobInput struct {
	Name                 string                                             `json:"name"`
	TeamSlug             slug.Slug                                          `json:"teamSlug"`
	EnvironmentName      string                                             `json:"environmentName"`
	EnvironmentVariables []*workload.UpdateWorkloadEnvironmentVariableInput `json:"environmentVariables,omitempty"`
}

type UpdateJobPayload struct {
	TeamSlug        slug.Slug `json:"-"`
	JobName         string    `json:"-"`
	EnvironmentName string    `json:"-"`
}

func statusMessage(job *batchv1.Job) string {
	if failedTime(job) != nil {
		return fmt.Sprintf("Run failed after %d attempts", job.Status.Failed)
	}
	target := completionTarget(job)
	if job.Status.Active > 0 {
		msg := ""
		if job.Status.Active == 1 {
			msg = "1 instance running"
		} else {
			msg = fmt.Sprintf("%d instances running", job.Status.Active)
		}
		return fmt.Sprintf("%s. %d/%d completed (%d failed %s)", msg, job.Status.Succeeded, target, job.Status.Failed, pluralize("attempt", job.Status.Failed))
	} else if job.Status.Succeeded == target {
		return fmt.Sprintf("%d/%d instances completed (%d failed %s)", job.Status.Succeeded, target, job.Status.Failed, pluralize("attempt", job.Status.Failed))
	}
	return ""
}

// failedTime returns a possible timestamp representing when the job run failed.
func failedTime(job *batchv1.Job) *time.Time {
	for _, cond := range job.Status.Conditions {
		if cond.Status == corev1.ConditionTrue && cond.Type == batchv1.JobFailed {
			return &cond.LastTransitionTime.Time
		}
	}
	return nil
}

// completionTarget is the number of successful runs we want to see based on parallelism and completions
func completionTarget(job *batchv1.Job) int32 {
	if job.Spec.Completions == nil && job.Spec.Parallelism == nil {
		return 1
	}
	if job.Spec.Completions != nil {
		return *job.Spec.Completions
	}
	return *job.Spec.Parallelism
}

func pluralize(s string, count int32) string {
	if count == 1 {
		return s
	}
	return s + "s"
}

type TeamInventoryCountJobs struct {
	Total     int       `json:"total"`
	Running   int       `json:"running"`
	Completed int       `json:"completed"`
	Failed    int       `json:"failed"`
	Unknown   int       `json:"unknown"`
	TeamSlug  slug.Slug `json:"-"`
}

type JobRunStatus struct {
	State   JobRunState `json:"state"`
	Message string      `json:"message"`
}

type TeamJobsFilter struct {
	Name         string               `json:"name"`
	Environments []string             `json:"environments"`
	States       []JobState           `json:"states"`
	Labels       []*model.LabelFilter `json:"labels,omitempty"`
}

type JobFacets struct {
	AllJobs []*Job
	Filter  *TeamJobsFilter

	filteredOnce sync.Once
	filteredJobs []*Job
}

type JobStateFacetItem struct {
	State JobState `json:"state"`
	Count int      `json:"count"`
}

type JobRunTrigger struct {
	// The type of trigger that started the job.
	Type JobRunTriggerType `json:"type"`
	// The actor/user who triggered the job run manually, if applicable.
	Actor *string `json:"actor,omitempty"`
}

type JobRunTriggerType string

const (
	JobRunTriggerTypeAutomatic JobRunTriggerType = "AUTOMATIC"
	JobRunTriggerTypeManual    JobRunTriggerType = "MANUAL"
)

var AllJobRunTriggerType = []JobRunTriggerType{
	JobRunTriggerTypeAutomatic,
	JobRunTriggerTypeManual,
}

func (e JobRunTriggerType) IsValid() bool {
	switch e {
	case JobRunTriggerTypeAutomatic, JobRunTriggerTypeManual:
		return true
	}
	return false
}

func (e JobRunTriggerType) String() string {
	return string(e)
}

func (e *JobRunTriggerType) UnmarshalGQL(v any) error {
	str, ok := v.(string)
	if !ok {
		return fmt.Errorf("enums must be strings")
	}

	*e = JobRunTriggerType(str)
	if !e.IsValid() {
		return fmt.Errorf("%s is not a valid JobRunTriggerType", str)
	}
	return nil
}

func (e JobRunTriggerType) MarshalGQL(w io.Writer) {
	fmt.Fprint(w, strconv.Quote(e.String()))
}

type JobState int

const (
	JobStateUnknown = iota
	JobStateCompleted
	JobStateRunning
	JobStateFailed
)

var AllJobState = []JobState{
	JobStateCompleted,
	JobStateRunning,
	JobStateFailed,
	JobStateUnknown,
}

func (e JobState) IsValid() bool {
	switch e {
	case JobStateCompleted, JobStateRunning, JobStateFailed, JobStateUnknown:
		return true
	}
	return false
}

func (e JobState) String() string {
	switch e {
	case JobStateCompleted:
		return "COMPLETED"
	case JobStateRunning:
		return "RUNNING"
	case JobStateFailed:
		return "FAILED"
	default:
		return "UNKNOWN"
	}
}

func (e *JobState) UnmarshalGQL(v any) error {
	str, ok := v.(string)
	if !ok {
		return fmt.Errorf("enums must be strings")
	}

	switch str {
	case "COMPLETED":
		*e = JobStateCompleted
	case "RUNNING":
		*e = JobStateRunning
	case "FAILED":
		*e = JobStateFailed
	case "UNKNOWN":
		*e = JobStateUnknown
	default:
		return fmt.Errorf("%s is not a valid state", str)
	}

	if !e.IsValid() {
		return fmt.Errorf("%s is not a valid state", str)
	}
	return nil
}

func (e JobState) MarshalGQL(w io.Writer) {
	fmt.Fprint(w, strconv.Quote(e.String()))
}

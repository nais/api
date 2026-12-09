package team

import (
	"context"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/nais/api/internal/graph/ident"
	"github.com/nais/api/internal/graph/model"
	"github.com/nais/api/internal/graph/pagination"
	"github.com/nais/api/internal/slug"
	"github.com/nais/api/internal/team/teamscope"
	"github.com/nais/api/internal/team/teamsql"
	"github.com/nais/api/internal/validate"
)

type (
	TeamConnection       = pagination.Connection[*Team]
	TeamEdge             = pagination.Edge[*Team]
	TeamMemberConnection = pagination.Connection[*TeamMember]
	TeamMemberEdge       = pagination.Edge[*TeamMember]
)

type Team struct {
	Slug                   slug.Slug  `json:"slug"`
	Purpose                string     `json:"purpose"`
	LastSuccessfulSync     *time.Time `json:"lastSuccessfulSync"`
	SlackChannel           string     `json:"slackChannel"`
	EntraIDGroupID         *string    `json:"-"`
	GitHubTeamSlug         *string    `json:"-"`
	GoogleGroupEmail       *string    `json:"-"`
	GoogleArtifactRegistry *string    `json:"-"`
	CdnBucket              *string    `json:"-"`
	DeleteKeyConfirmedAt   *time.Time `json:"-"`
}

type ExternalReferences struct {
	GoogleGroupEmail *string
	EntraIDGroupID   *uuid.UUID
	GithubTeamSlug   *string
	GarRepository    *string
	CdnBucket        *string
}

func (Team) IsNode()           {}
func (Team) IsSearchNode()     {}
func (Team) IsActivityLogger() {}

func (t Team) DeletionInProgress() bool {
	return t.DeleteKeyConfirmedAt != nil
}

func (t Team) ID() ident.Ident {
	return newTeamIdent(t.Slug)
}

func (t *Team) ExternalResources() *TeamExternalResources {
	return &TeamExternalResources{
		team: t,
	}
}

type TeamOrder struct {
	Field     TeamOrderField       `json:"field"`
	Direction model.OrderDirection `json:"direction"`
}

func (o *TeamOrder) String() string {
	if o == nil {
		return ""
	}

	return strings.ToLower(o.Field.String() + ":" + o.Direction.String())
}

type TeamOrderField string

const (
	TeamOrderFieldSlug                                TeamOrderField = "SLUG"
	TeamOrderFieldUniqueKnownExploitedVulnerabilities TeamOrderField = "UNIQUE_KNOWN_EXPLOITED_VULNERABILITIES"
)

var AllTeamOrderFields = []TeamOrderField{
	TeamOrderFieldSlug,
	TeamOrderFieldUniqueKnownExploitedVulnerabilities,
}

func (e TeamOrderField) IsValid() bool {
	return slices.Contains(AllTeamOrderFields, e)
}

func (e TeamOrderField) String() string {
	return string(e)
}

func (e *TeamOrderField) UnmarshalGQL(v any) error {
	str, ok := v.(string)
	if !ok {
		return fmt.Errorf("enums must be strings")
	}

	*e = TeamOrderField(str)
	if !e.IsValid() {
		return fmt.Errorf("%s is not a valid TeamOrderField", str)
	}
	return nil
}

func (e TeamOrderField) MarshalGQL(w io.Writer) {
	fmt.Fprint(w, strconv.Quote(e.String()))
}

func toGraphTeam(m *teamsql.Team) *Team {
	ret := &Team{
		Slug:                   m.Slug,
		Purpose:                m.Purpose,
		CdnBucket:              m.CdnBucket,
		SlackChannel:           m.SlackChannel,
		GitHubTeamSlug:         m.GithubTeamSlug,
		GoogleGroupEmail:       m.GoogleGroupEmail,
		GoogleArtifactRegistry: m.GarRepository,
	}

	if m.EntraIDGroupID != nil {
		entraIDGroupID := m.EntraIDGroupID.String()
		ret.EntraIDGroupID = &entraIDGroupID
	}

	if m.LastSuccessfulSync.Valid {
		ret.LastSuccessfulSync = &m.LastSuccessfulSync.Time
	}

	if m.DeleteKeyConfirmedAt.Valid {
		ret.DeleteKeyConfirmedAt = &m.DeleteKeyConfirmedAt.Time
	}

	return ret
}

func toGraphTeamMember(m *teamsql.ListMembersRow) *TeamMember {
	return &TeamMember{
		MembershipType: membershipTypeFromSQLRole(m.UserRole.RoleName),
		TeamSlug:       *m.UserRole.TargetTeamSlug,
		UserID:         m.User.ID,
	}
}

func toGraphUserTeam(m *teamsql.ListForUserRow) *TeamMember {
	return &TeamMember{
		MembershipType: membershipTypeFromSQLRole(m.UserRole.RoleName),
		TeamSlug:       *m.UserRole.TargetTeamSlug,
		UserID:         m.User.ID,
	}
}

type TeamMember struct {
	MembershipType TeamMembershipType
	TeamSlug       slug.Slug `json:"-"`
	UserID         uuid.UUID `json:"-"`
}

func (m TeamMember) Role() TeamMembershipType { return m.MembershipType }

type TeamMembershipType string

const (
	TeamMembershipTypeMember TeamMembershipType = "MEMBER"
	TeamMembershipTypeOwner  TeamMembershipType = "OWNER"
	TeamMembershipTypeViewer TeamMembershipType = "VIEWER"
)

func (e TeamMembershipType) IsValid() bool {
	switch e {
	case TeamMembershipTypeMember, TeamMembershipTypeOwner, TeamMembershipTypeViewer:
		return true
	}
	return false
}

func (e TeamMembershipType) sqlRole() string {
	switch e {
	case TeamMembershipTypeMember:
		return "Team member"
	case TeamMembershipTypeOwner:
		return "Team owner"
	case TeamMembershipTypeViewer:
		return "Team viewer"
	default:
		return ""
	}
}

func membershipTypeFromSQLRole(t string) TeamMembershipType {
	switch t {
	case "Team owner":
		return TeamMembershipTypeOwner
	case "Team viewer":
		return TeamMembershipTypeViewer
	default:
		return TeamMembershipTypeMember
	}
}

func (e TeamMembershipType) String() string {
	return string(e)
}

func (e *TeamMembershipType) UnmarshalGQL(v any) error {
	str, ok := v.(string)
	if !ok {
		return fmt.Errorf("enums must be strings")
	}

	*e = TeamMembershipType(str)
	if !e.IsValid() {
		return fmt.Errorf("%s is not a valid team membership type", str)
	}
	return nil
}

func (e TeamMembershipType) MarshalGQL(w io.Writer) {
	fmt.Fprint(w, strconv.Quote(e.String()))
}

type TeamMemberOrder struct {
	Field     TeamMemberOrderField `json:"field"`
	Direction model.OrderDirection `json:"direction"`
}

func (o *TeamMemberOrder) String() string {
	if o == nil {
		return ""
	}

	field := o.Field
	if field == TeamMemberOrderFieldMembershipType {
		field = TeamMemberOrderFieldRole
	}
	return strings.ToLower(field.String() + ":" + o.Direction.String())
}

type TeamMemberOrderField string

const (
	TeamMemberOrderFieldName           TeamMemberOrderField = "NAME"
	TeamMemberOrderFieldEmail          TeamMemberOrderField = "EMAIL"
	TeamMemberOrderFieldMembershipType TeamMemberOrderField = "MEMBERSHIP_TYPE"
	TeamMemberOrderFieldRole           TeamMemberOrderField = "ROLE"
)

func (e TeamMemberOrderField) IsValid() bool {
	switch e {
	case TeamMemberOrderFieldName, TeamMemberOrderFieldEmail, TeamMemberOrderFieldMembershipType, TeamMemberOrderFieldRole:
		return true
	}
	return false
}

func (e TeamMemberOrderField) String() string {
	return string(e)
}

func (e *TeamMemberOrderField) UnmarshalGQL(v any) error {
	str, ok := v.(string)
	if !ok {
		return fmt.Errorf("enums must be strings")
	}

	*e = TeamMemberOrderField(str)
	if !e.IsValid() {
		return fmt.Errorf("%s is not a valid TeamMemberOrderField", str)
	}
	return nil
}

func (e TeamMemberOrderField) MarshalGQL(w io.Writer) {
	fmt.Fprint(w, strconv.Quote(e.String()))
}

type TeamEnvironment struct {
	GCPProjectID       *string   `json:"gcpProjectID"`
	SlackAlertsChannel string    `json:"slackAlertsChannel"`
	TeamSlug           slug.Slug `json:"-"`
	EnvironmentName    string    `json:"-"`
}

func (TeamEnvironment) IsNode() {}

func (e TeamEnvironment) ID() ident.Ident {
	return newTeamEnvironmentIdent(e.TeamSlug, e.EnvironmentName)
}

// Name is a deprecated field in the graph, will be removed in the future
func (e TeamEnvironment) Name() string {
	return e.EnvironmentName
}

func toGraphTeamEnvironment(m *teamsql.TeamAllEnvironment) *TeamEnvironment {
	return &TeamEnvironment{
		EnvironmentName:    m.Environment,
		TeamSlug:           m.TeamSlug,
		GCPProjectID:       m.GcpProjectID,
		SlackAlertsChannel: m.SlackAlertsChannel,
	}
}

func toGraphTeamDeleteKey(key *teamsql.TeamDeleteKey) *TeamDeleteKey {
	var confirmedAt *time.Time
	if key.ConfirmedAt.Valid {
		confirmedAt = &key.ConfirmedAt.Time
	}
	return &TeamDeleteKey{
		KeyUUID:         key.Key,
		CreatedAt:       key.CreatedAt.Time,
		ConfirmedAt:     confirmedAt,
		CreatedByUserID: key.CreatedBy,
		TeamSlug:        key.TeamSlug,
	}
}

type UserTeamOrder struct {
	Field     UserTeamOrderField   `json:"field"`
	Direction model.OrderDirection `json:"direction"`
}

func (o *UserTeamOrder) String() string {
	if o == nil {
		return ""
	}

	return strings.ToLower(o.Field.String() + ":" + o.Direction.String())
}

type UserTeamOrderField string

const (
	UserTeamOrderFieldTeamSlug UserTeamOrderField = "TEAM_SLUG"
)

func (e UserTeamOrderField) IsValid() bool {
	switch e {
	case UserTeamOrderFieldTeamSlug:
		return true
	}
	return false
}

func (e UserTeamOrderField) String() string {
	return string(e)
}

func (e *UserTeamOrderField) UnmarshalGQL(v any) error {
	str, ok := v.(string)
	if !ok {
		return fmt.Errorf("enums must be strings")
	}

	*e = UserTeamOrderField(str)
	if !e.IsValid() {
		return fmt.Errorf("%s is not a valid UserTeamOrderField", str)
	}
	return nil
}

func (e UserTeamOrderField) MarshalGQL(w io.Writer) {
	fmt.Fprint(w, strconv.Quote(e.String()))
}

type TeamFilter struct {
	TeamScope    *teamscope.TeamScopeInput `json:"teamScope,omitempty"`
	HasWorkloads *bool                     `json:"hasWorkloads"`
}

type CreateTeamInput struct {
	Slug         slug.Slug `json:"slug"`
	Purpose      string    `json:"purpose"`
	SlackChannel string    `json:"slackChannel"`
}

// Rules can be found here: https://api.slack.com/methods/conversations.create#naming
var slackChannelNamePattern = regexp.MustCompile("^#[a-z0-9æøå_-]{2,80}$")

func (i *CreateTeamInput) Validate(ctx context.Context) error {
	verr := validate.New()
	i.Purpose = strings.TrimSpace(i.Purpose)
	i.SlackChannel = strings.TrimSpace(i.SlackChannel)

	if available, err := db(ctx).SlugAvailable(ctx, i.Slug); err != nil {
		return err
	} else if !available {
		verr.Add("slug", "Team slug is not available.")
	}

	if i.Purpose == "" {
		verr.Add("purpose", "This is not a valid purpose.")
	}

	if !slackChannelNamePattern.MatchString(i.SlackChannel) {
		verr.Add("slackChannel", "The Slack channel does not fit the requirements. The name must contain at least 2 characters and at most 80 characters. The name must consist of lowercase letters, numbers, hyphens and underscores, and it must be prefixed with a hash symbol.")
	}

	return verr.NilIfEmpty()
}

type UpdateTeamInput struct {
	Slug         slug.Slug `json:"slug"`
	Purpose      *string   `json:"purpose" `
	SlackChannel *string   `json:"slackChannel"`
}

func (i *UpdateTeamInput) Validate() error {
	verr := validate.New()

	if i.Purpose != nil {
		i.Purpose = new(strings.TrimSpace(*i.Purpose))
	}

	if i.SlackChannel != nil {
		i.SlackChannel = new(strings.TrimSpace(*i.SlackChannel))
	}

	if i.Purpose != nil && *i.Purpose == "" {
		verr.Add("purpose", "This is not a valid purpose.")
	}

	if i.SlackChannel != nil {
		if !slackChannelNamePattern.MatchString(*i.SlackChannel) {
			verr.Add("slackChannel", "The Slack channel does not fit the requirements. The name must contain at least 2 characters and at most 80 characters. The name must consist of lowercase letters, numbers, hyphens and underscores, and it must be prefixed with a hash symbol.")
		}
	}

	return verr.NilIfEmpty()
}

type CreateTeamPayload struct {
	Team *Team `json:"team"`
}

type UpdateTeamPayload struct {
	Team *Team `json:"team"`
}

type RequestTeamDeletionInput struct {
	Slug slug.Slug `json:"slug"`
}

type RequestTeamDeletionPayload struct {
	Key *TeamDeleteKey `json:"key"`
}

type TeamDeleteKey struct {
	KeyUUID         uuid.UUID  `json:"key"`
	CreatedAt       time.Time  `json:"createdAt"`
	ConfirmedAt     *time.Time `json:"-"`
	CreatedByUserID uuid.UUID  `json:"-"`
	TeamSlug        slug.Slug  `json:"-"`
}

func (t TeamDeleteKey) Key() string {
	return t.KeyUUID.String()
}

func (t *TeamDeleteKey) Expires() time.Time {
	return t.CreatedAt.Add(time.Hour)
}

func (t *TeamDeleteKey) HasExpired() bool {
	return time.Now().After(t.Expires())
}

type ConfirmTeamDeletionInput struct {
	Key  string    `json:"key"`
	Slug slug.Slug `json:"slug"`
}

type ConfirmTeamDeletionPayload struct {
	DeletionStarted bool `json:"deletionStarted"`
}

type AddTeamMemberInput struct {
	TeamSlug       slug.Slug           `json:"teamSlug"`
	UserEmail      string              `json:"userEmail"`
	MembershipType *TeamMembershipType `json:"membershipType"`
	Role           *TeamMembershipType `json:"role"`
}

type AddTeamMemberPayload struct {
	Member *TeamMember `json:"member"`
}

type RemoveTeamMemberInput struct {
	TeamSlug  slug.Slug `json:"teamSlug"`
	UserEmail string    `json:"userEmail"`
	UserID    uuid.UUID `json:"-"`
}

type RemoveTeamMemberPayload struct {
	UserID   uuid.UUID `json:"-"`
	TeamSlug slug.Slug `json:"-"`
}

type SetTeamMemberRoleInput struct {
	TeamSlug  slug.Slug          `json:"teamSlug"`
	UserEmail string             `json:"userEmail"`
	Role      TeamMembershipType `json:"role"`
}

type SetTeamMembershipTypeInput struct {
	TeamSlug       slug.Slug          `json:"teamSlug"`
	UserEmail      string             `json:"userEmail"`
	MembershipType TeamMembershipType `json:"membershipType"`
	UserID         uuid.UUID          `json:"-"`
}

type SetTeamMembershipTypePayload struct {
	Member *TeamMember `json:"member"`
}

type UpdateTeamEnvironmentInput struct {
	Slug               slug.Slug `json:"slug"`
	EnvironmentName    string    `json:"environmentName"`
	SlackAlertsChannel *string   `json:"slackAlertsChannel"`
	GCPProjectID       *string   `json:"-"`
}

func (i *UpdateTeamEnvironmentInput) Validate() error {
	verr := validate.New()

	if i.SlackAlertsChannel != nil {
		s := strings.TrimSpace(*i.SlackAlertsChannel)
		i.SlackAlertsChannel = new(s)
		if s != "" && (!strings.HasPrefix(s, "#") || len(s) < 3 || len(s) > 80) {
			verr.Add("slackAlertsChannel", "This is not a valid Slack channel name. A valid channel name starts with a '#' and is between 3 and 80 characters long.")
		}
	}

	return verr.NilIfEmpty()
}

type UpdateTeamEnvironmentPayload struct {
	TeamEnvironment *TeamEnvironment `json:"teamEnvironment"`
}

type TeamInventoryCounts struct {
	TeamSlug slug.Slug `json:"-"`
}

type TeamCDN struct {
	Bucket string `json:"bucket"`
}

type TeamEntraIDGroup struct {
	GroupID string `json:"groupID"`
}

type TeamGoogleGroup struct {
	Email string `json:"email"`
}

type TeamGitHubTeam struct {
	Slug string `json:"slug"`
}

type TeamGoogleArtifactRegistry struct {
	Repository string `json:"repository"`
}

type TeamExternalResources struct {
	team *Team
}

func (t *TeamExternalResources) CDN() *TeamCDN {
	if t.team.CdnBucket == nil {
		return nil
	}

	return &TeamCDN{
		Bucket: *t.team.CdnBucket,
	}
}

func (t *TeamExternalResources) EntraIDGroup() *TeamEntraIDGroup {
	if t.team.EntraIDGroupID == nil {
		return nil
	}

	return &TeamEntraIDGroup{
		GroupID: *t.team.EntraIDGroupID,
	}
}

func (t *TeamExternalResources) GoogleGroup() *TeamGoogleGroup {
	if t.team.GoogleGroupEmail == nil {
		return nil
	}

	return &TeamGoogleGroup{
		Email: *t.team.GoogleGroupEmail,
	}
}

func (t *TeamExternalResources) GitHubTeam() *TeamGitHubTeam {
	if t.team.GitHubTeamSlug == nil {
		return nil
	}

	return &TeamGitHubTeam{
		Slug: *t.team.GitHubTeamSlug,
	}
}

func (t *TeamExternalResources) GoogleArtifactRegistry() *TeamGoogleArtifactRegistry {
	if t.team.GoogleArtifactRegistry == nil {
		return nil
	}

	return &TeamGoogleArtifactRegistry{
		Repository: *t.team.GoogleArtifactRegistry,
	}
}

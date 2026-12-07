package webhook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/nais/api/internal/activitylog"
	"github.com/nais/api/internal/activitylog/webhook/webhooksql"
	"github.com/nais/api/internal/auth/authz"
	"github.com/nais/api/internal/auth/iam"
	"github.com/nais/api/internal/database"
	"github.com/nais/api/internal/graph/apierror"
	"github.com/nais/api/internal/graph/ident"
	"github.com/nais/api/internal/graph/pagination"
	"github.com/nais/api/internal/slug"
)

func GetSubscription(ctx context.Context, id uuid.UUID) (*WebhookSubscription, error) {
	sub, err := fromContext(ctx).subscriptionLoader.Load(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := iam.CheckScope(ctx, PermissionRead, sub.TeamSlug, sub.Name); err != nil {
		return nil, err
	}
	return sub, nil
}

func GetSubscriptionByIdent(ctx context.Context, id ident.Ident) (*WebhookSubscription, error) {
	uid, err := parseSubscriptionIdent(id)
	if err != nil {
		return nil, err
	}
	return GetSubscription(ctx, uid)
}

func GetDelivery(ctx context.Context, id uuid.UUID) (*WebhookDelivery, error) {
	delivery, err := fromContext(ctx).deliveryLoader.Load(ctx, id)
	if err != nil {
		return nil, err
	}
	if _, err := GetSubscription(ctx, delivery.SubscriptionID); err != nil {
		return nil, err
	}
	return delivery, nil
}

func GetDeliveryByIdent(ctx context.Context, id ident.Ident) (*WebhookDelivery, error) {
	uid, err := parseDeliveryIdent(id)
	if err != nil {
		return nil, err
	}
	return GetDelivery(ctx, uid)
}

func Create(ctx context.Context, input CreateWebhookInput) (*CreateWebhookPayload, error) {
	actor := authz.ActorFromContext(ctx)

	if err := iam.CheckScope(ctx, PermissionCreate, input.TeamSlug, input.Name); err != nil {
		return nil, err
	}

	name := strings.TrimSpace(input.Name)
	if name == "" {
		return nil, apierror.Errorf("Webhook name must not be empty.")
	}

	if utf8.RuneCountInString(input.Secret) < 8 {
		return nil, apierror.Errorf("Webhook secret must be at least 8 characters.")
	}

	if err := fromContext(ctx).dispatcher.validateURL(input.URL); err != nil {
		return nil, apierror.Errorf("%s", err)
	}

	allEvents, eventTypes, err := validateEventSelection(input.TeamSlug, input.Events)
	if err != nil {
		return nil, err
	}

	sourceTeamSlugs := input.SourceTeamSlugs
	if sourceTeamSlugs == nil && input.TeamSlug != nil {
		sourceTeamSlugs = []slug.Slug{*input.TeamSlug}
	}
	sourceTeamSlugs, err = validateSourceTeams(input.TeamSlug, sourceTeamSlugs)
	if err != nil {
		return nil, err
	}
	if err := validateSourceTeamsExist(ctx, sourceTeamSlugs); err != nil {
		return nil, err
	}

	var row *webhooksql.WebhookSubscription
	err = database.Transaction(ctx, func(ctx context.Context) error {
		var err error
		row, err = db(ctx).CreateSubscription(ctx, webhooksql.CreateSubscriptionParams{
			Name:            name,
			TeamSlug:        input.TeamSlug,
			SourceTeamSlugs: sourceTeamSlugs,
			Url:             input.URL,
			Secret:          input.Secret,
			EventTypes:      eventTypes,
			AllEvents:       allEvents,
		})
		if err != nil {
			return err
		}
		return activitylog.Create(ctx, activitylog.CreateInput{
			Action:       activitylog.ActivityLogEntryActionCreated,
			Actor:        actor.User,
			ResourceType: ActivityLogEntryResourceTypeWebhook,
			ResourceName: row.ID.String(),
			TeamSlug:     row.TeamSlug,
			Data:         &WebhookActivityLogEntryData{Name: row.Name},
		})
	})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "webhook_subscriptions_team_name_key" {
			return nil, apierror.Errorf("A webhook with this name already exists in the team.")
		}
		return nil, fmt.Errorf("creating webhook subscription: %w", err)
	}

	return &CreateWebhookPayload{
		Webhook: toGraphSubscription(row),
	}, nil
}

func TestWebhook(ctx context.Context, input TestWebhookInput) (*TestWebhookPayload, error) {
	uid, err := parseSubscriptionIdent(input.ID)
	if err != nil {
		return nil, err
	}
	sub, err := fromContext(ctx).subscriptionLoader.Load(ctx, uid)
	if err != nil {
		return nil, err
	}
	if err := iam.CheckScope(ctx, PermissionUpdate, sub.TeamSlug, sub.Name); err != nil {
		return nil, err
	}
	d := fromContext(ctx).dispatcher
	if d == nil {
		return nil, apierror.Errorf("Webhook delivery is not available.")
	}
	row, err := db(ctx).ReserveTestDelivery(ctx, sub.UUID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apierror.Errorf("Wait at least 30 seconds between webhook tests.")
	}
	if err != nil {
		return nil, err
	}
	attempt, err := d.SendTest(ctx, db(ctx), row, authz.ActorFromContext(ctx).User.Identity())
	if err != nil {
		return nil, fmt.Errorf("sending webhook test event: %w", err)
	}
	return &TestWebhookPayload{Delivery: toGraphDelivery(attempt)}, nil
}

func Update(ctx context.Context, input UpdateWebhookInput) (*UpdateWebhookPayload, error) {
	uid, err := parseSubscriptionIdent(input.ID)
	if err != nil {
		return nil, err
	}

	existing, err := fromContext(ctx).subscriptionLoader.Load(ctx, uid)
	if err != nil {
		return nil, err
	}

	if err := iam.CheckScope(ctx, PermissionUpdate, existing.TeamSlug, existing.Name); err != nil {
		return nil, err
	}

	if input.Name != nil {
		name := strings.TrimSpace(*input.Name)
		if name == "" {
			return nil, apierror.Errorf("Webhook name must not be empty.")
		}
		input.Name = &name
	}

	if input.Secret != nil && utf8.RuneCountInString(*input.Secret) < 8 {
		return nil, apierror.Errorf("Webhook secret must be at least 8 characters.")
	}

	if input.URL != nil {
		if err := fromContext(ctx).dispatcher.validateURL(*input.URL); err != nil {
			return nil, apierror.Errorf("%s", err)
		}
	}

	var allEvents *bool
	var eventTypes []string
	if input.Events != nil {
		selectedAll, selectedTypes, err := validateEventSelection(existing.TeamSlug, input.Events)
		if err != nil {
			return nil, err
		}
		allEvents = &selectedAll
		eventTypes = selectedTypes
	}

	var sourceTeamSlugs []slug.Slug
	if input.SourceTeamSlugs != nil {
		sourceTeamSlugs, err = validateSourceTeams(existing.TeamSlug, input.SourceTeamSlugs)
		if err != nil {
			return nil, err
		}
		if err := validateSourceTeamsExist(ctx, sourceTeamSlugs); err != nil {
			return nil, err
		}
	}

	var row *webhooksql.WebhookSubscription
	err = database.Transaction(ctx, func(ctx context.Context) error {
		before, err := db(ctx).GetSubscriptionForUpdate(ctx, uid)
		if err != nil {
			return err
		}
		row, err = db(ctx).UpdateSubscription(ctx, webhooksql.UpdateSubscriptionParams{
			ID:              uid,
			Name:            input.Name,
			SourceTeamSlugs: sourceTeamSlugs,
			Url:             input.URL,
			Secret:          input.Secret,
			EventTypes:      eventTypes,
			AllEvents:       allEvents,
			Enabled:         input.Enabled,
		})
		if err != nil {
			return err
		}
		return activitylog.Create(ctx, activitylog.CreateInput{
			Action:       activitylog.ActivityLogEntryActionUpdated,
			Actor:        authz.ActorFromContext(ctx).User,
			ResourceType: ActivityLogEntryResourceTypeWebhook,
			ResourceName: row.ID.String(),
			TeamSlug:     row.TeamSlug,
			Data: &WebhookUpdatedActivityLogEntryData{
				Name:          row.Name,
				UpdatedFields: webhookUpdatedFields(toGraphSubscription(before), toGraphSubscription(row)),
			},
		})
	})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "webhook_subscriptions_team_name_key" {
			return nil, apierror.Errorf("A webhook with this name already exists in the team.")
		}
		return nil, fmt.Errorf("updating webhook subscription: %w", err)
	}

	return &UpdateWebhookPayload{
		Webhook: toGraphSubscription(row),
	}, nil
}

func Delete(ctx context.Context, input DeleteWebhookInput) (*DeleteWebhookPayload, error) {
	uid, err := parseSubscriptionIdent(input.ID)
	if err != nil {
		return nil, err
	}

	existing, err := fromContext(ctx).subscriptionLoader.Load(ctx, uid)
	if err != nil {
		return nil, err
	}

	if err := iam.CheckScope(ctx, PermissionDelete, existing.TeamSlug, existing.Name); err != nil {
		return nil, err
	}

	if err := database.Transaction(ctx, func(ctx context.Context) error {
		before, err := db(ctx).GetSubscriptionForUpdate(ctx, uid)
		if err != nil {
			return err
		}
		if err := db(ctx).DeleteSubscription(ctx, uid); err != nil {
			return err
		}
		return activitylog.Create(ctx, activitylog.CreateInput{
			Action:       activitylog.ActivityLogEntryActionDeleted,
			Actor:        authz.ActorFromContext(ctx).User,
			ResourceType: ActivityLogEntryResourceTypeWebhook,
			ResourceName: existing.UUID.String(),
			TeamSlug:     existing.TeamSlug,
			Data:         &WebhookActivityLogEntryData{Name: before.Name},
		})
	}); err != nil {
		return nil, fmt.Errorf("deleting webhook subscription: %w", err)
	}

	return &DeleteWebhookPayload{
		WebhookID: input.ID,
	}, nil
}

func ListForTeam(ctx context.Context, teamSlug slug.Slug, page *pagination.Pagination) (*WebhookSubscriptionConnection, error) {
	if err := iam.CheckScope(ctx, PermissionRead, &teamSlug, ""); err != nil {
		return nil, err
	}
	q := db(ctx)

	rows, err := q.ListSubscriptionsForTeam(ctx, webhooksql.ListSubscriptionsForTeamParams{
		TeamSlug: &teamSlug,
		Offset:   page.Offset(),
		Limit:    page.Limit(),
	})
	if err != nil {
		return nil, err
	}

	var total int64
	if len(rows) > 0 {
		total = rows[0].TotalCount
	}

	return pagination.NewConvertConnection(rows, page, total, func(row *webhooksql.ListSubscriptionsForTeamRow) *WebhookSubscription {
		return toGraphSubscription(&row.WebhookSubscription)
	}), nil
}

func ListGlobal(ctx context.Context, page *pagination.Pagination) (*WebhookSubscriptionConnection, error) {
	if err := iam.CheckScope(ctx, PermissionRead, nil, ""); err != nil {
		return nil, err
	}
	q := db(ctx)

	rows, err := q.ListGlobalSubscriptions(ctx, webhooksql.ListGlobalSubscriptionsParams{
		Offset: page.Offset(),
		Limit:  page.Limit(),
	})
	if err != nil {
		return nil, err
	}

	var total int64
	if len(rows) > 0 {
		total = rows[0].TotalCount
	}

	return pagination.NewConvertConnection(rows, page, total, func(row *webhooksql.ListGlobalSubscriptionsRow) *WebhookSubscription {
		return toGraphSubscription(&row.WebhookSubscription)
	}), nil
}

func ListDeliveries(ctx context.Context, subscriptionID uuid.UUID, page *pagination.Pagination) (*WebhookDeliveryConnection, error) {
	if _, err := GetSubscription(ctx, subscriptionID); err != nil {
		return nil, err
	}
	q := db(ctx)

	rows, err := q.ListDeliveriesForSubscription(ctx, webhooksql.ListDeliveriesForSubscriptionParams{
		SubscriptionID: subscriptionID,
		Offset:         page.Offset(),
		Limit:          page.Limit(),
	})
	if err != nil {
		return nil, err
	}

	var total int64
	if len(rows) > 0 {
		total = rows[0].TotalCount
	}

	return pagination.NewConvertConnection(rows, page, total, func(row *webhooksql.ListDeliveriesForSubscriptionRow) *WebhookDelivery {
		return toGraphDelivery(&row.WebhookDelivery)
	}), nil
}

func toGraphSubscription(row *webhooksql.WebhookSubscription) *WebhookSubscription {
	var disabledAt *time.Time
	// Older rows can still carry a disable timestamp after being re-enabled.
	if !row.Enabled && row.DisabledAt.Valid {
		disabledAt = &row.DisabledAt.Time
	}

	sourceTeamSlugs := row.SourceTeamSlugs
	// Keep omitted sources distinct from an explicit empty list (all teams).
	if sourceTeamSlugs == nil {
		sourceTeamSlugs = []slug.Slug{}
		if row.TeamSlug != nil {
			sourceTeamSlugs = []slug.Slug{*row.TeamSlug}
		}
	}

	return &WebhookSubscription{
		UUID:                row.ID,
		Name:                row.Name,
		TeamSlug:            row.TeamSlug,
		SourceTeamSlugs:     sourceTeamSlugs,
		URL:                 row.Url,
		Secret:              row.Secret,
		EventTypes:          row.EventTypes,
		AllEvents:           row.AllEvents,
		Enabled:             row.Enabled,
		ConsecutiveFailures: int(row.ConsecutiveFailures),
		DisabledAt:          disabledAt,
		CreatedAt:           row.CreatedAt.Time,
		UpdatedAt:           row.UpdatedAt.Time,
	}
}

func validateSourceTeams(owner *slug.Slug, sourceTeamSlugs []slug.Slug) ([]slug.Slug, error) {
	if owner == nil {
		if len(sourceTeamSlugs) > 0 {
			return nil, apierror.Errorf("Global webhooks cannot select source teams.")
		}
		return []slug.Slug{}, nil
	}
	result := make([]slug.Slug, 0, len(sourceTeamSlugs))
	for _, s := range sourceTeamSlugs {
		if err := s.Validate(); err != nil {
			return nil, err
		}
		if !slices.Contains(result, s) {
			result = append(result, s)
		}
	}
	return result, nil
}

func validateSourceTeamsExist(ctx context.Context, sourceTeamSlugs []slug.Slug) error {
	if len(sourceTeamSlugs) == 0 {
		return nil
	}
	existing, err := db(ctx).ListExistingSourceTeams(ctx, sourceTeamSlugs)
	if err != nil {
		return fmt.Errorf("validating webhook source teams: %w", err)
	}
	for _, s := range sourceTeamSlugs {
		if !slices.Contains(existing, s) {
			return apierror.Errorf("Source team %q does not exist.", s)
		}
	}
	return nil
}

func toGraphDelivery(row *webhooksql.WebhookDelivery) *WebhookDelivery {
	body := string(row.RequestBody)

	var respStatus *int
	if row.ResponseStatus != nil {
		s := int(*row.ResponseStatus)
		respStatus = &s
	}

	var responseBody *string
	if row.ResponseBody != nil && utf8.Valid(row.ResponseBody) {
		responseBody = new(string(row.ResponseBody))
	}

	state := &WebhookDeliveryState{
		Status:       WebhookDeliveryStatusFailed,
		AttemptCount: int(row.AttemptCount),
	}
	if row.Success {
		state.Status = WebhookDeliveryStatusCompleted
	}
	if row.NextRetryAt.Valid {
		state.NextRetryAt = &row.NextRetryAt.Time
	}

	return &WebhookDelivery{
		UUID:                  row.ID,
		SubscriptionID:        row.SubscriptionID,
		DeliveryState:         state,
		EventType:             row.EventType,
		IsTest:                row.EventType == "WEBHOOK_TEST" && row.WebhookEventDeliveryID == nil,
		RequestBody:           body,
		RequestHeaders:        toGraphHeaders(row.RequestHeaders),
		ResponseStatus:        respStatus,
		ResponseBody:          responseBody,
		ResponseHeaders:       toGraphHeaders(row.ResponseHeaders),
		ResponseBodyTruncated: row.ResponseBodyTruncated,
		ErrorMessage:          row.ErrorMessage,
		DurationMs:            int(row.DurationMs),
		Success:               row.Success,
		CreatedAt:             row.CreatedAt.Time,
	}
}

func toGraphHeaders(data []byte) []*WebhookHeader {
	var headers http.Header
	if err := json.Unmarshal(data, &headers); err != nil {
		return []*WebhookHeader{}
	}
	names := make([]string, 0, len(headers))
	for name := range headers {
		names = append(names, name)
	}
	slices.Sort(names)
	result := make([]*WebhookHeader, 0, len(names))
	for _, name := range names {
		result = append(result, &WebhookHeader{Name: name, Values: headers[name]})
	}
	return result
}

func validateEventTypes(teamSlug *slug.Slug, eventTypes []string) error {
	for _, et := range eventTypes {
		if !activitylog.IsValidActivityType(et) {
			return apierror.Errorf("invalid event type: %q", et)
		}
		if activitylog.IsIgnoredForWebhook(activitylog.ActivityLogActivityType(et)) {
			return apierror.Errorf("event type %q is excluded from webhooks", et)
		}
		if teamSlug != nil {
			if !activitylog.IsTeamScoped(activitylog.ActivityLogActivityType(et)) {
				return apierror.Errorf("event type %q is global-only and cannot be subscribed to by a team-scoped webhook", et)
			}
		}
	}
	return nil
}

func validateEventSelection(teamSlug *slug.Slug, selection *WebhookEventSelection) (bool, []string, error) {
	if selection == nil || selection.AllEvents.IsSet() == selection.EventTypes.IsSet() {
		return false, nil, apierror.Errorf("Select exactly one of allEvents or eventTypes.")
	}
	if selection.AllEvents.IsSet() {
		if selection.AllEvents.Value() == nil || !*selection.AllEvents.Value() {
			return false, nil, apierror.Errorf("allEvents must be true.")
		}
		return true, []string{}, nil
	}
	eventTypes := selection.EventTypes.Value()
	if len(eventTypes) == 0 {
		return false, nil, apierror.Errorf("Select at least one event type.")
	}
	if err := validateEventTypes(teamSlug, eventTypes); err != nil {
		return false, nil, err
	}
	return false, eventTypes, nil
}

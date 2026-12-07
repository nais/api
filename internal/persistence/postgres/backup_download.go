package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"cloud.google.com/go/storage"
	"github.com/nais/api/internal/auth/iam"
	"github.com/nais/api/internal/graph/apierror"
	"github.com/nais/api/internal/kubernetes"
	"github.com/nais/api/internal/slug"
	naisv1 "github.com/nais/pgrator/pkg/api/v1"
	"golang.org/x/sync/errgroup"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	backupManifestFileName = "nais-backup.json"
	backupDownloadURLTTL   = time.Hour
	maxBackupManifestBytes = 16 << 20 // 16 MiB
	maxConcurrentURLSigns  = 8
	// Far above any realistic base backup plus its WAL range, but bounds the
	// number of signBlob calls a corrupted or tampered manifest can trigger.
	maxBackupManifestObjects = 10_000
	backupManifestSchemaV1   = 1
)

type CreatePostgresBackupDownloadInput struct {
	Name            string    `json:"name"`
	TeamSlug        slug.Slug `json:"teamSlug"`
	EnvironmentName string    `json:"environmentName"`
}

type PostgresBackupDownloadFile struct {
	Key       string `json:"key"`
	URL       string `json:"url"`
	SizeBytes int64  `json:"sizeBytes"`
	SHA256    string `json:"sha256"`
}

type CreatePostgresBackupDownloadPayload struct {
	Backup    *PostgresBackup               `json:"backup"`
	ExpiresAt time.Time                     `json:"expiresAt"`
	Files     []*PostgresBackupDownloadFile `json:"files"`
}

// BackupArchiveIdentity is the PostgresBackup metadata the archive manifest
// must match before any download URLs are signed.
type BackupArchiveIdentity struct {
	BackupName string
	SourceUID  string
	ServerName string
	BackupID   string
}

// BackupArchiveStore reads a backup manifest and produces short-lived signed
// download URLs for all verified archive objects.
type BackupArchiveStore interface {
	CreateDownloadFiles(ctx context.Context, bucket, prefix string, identity BackupArchiveIdentity, ttl time.Duration) (time.Time, []*PostgresBackupDownloadFile, error)
}

type backupManifest struct {
	SchemaVersion int                  `json:"schemaVersion"`
	BackupName    string               `json:"backupName"`
	SourceUID     string               `json:"sourceUID,omitempty"`
	ServerName    string               `json:"serverName"`
	BackupID      string               `json:"backupID"`
	Objects       []backupManifestItem `json:"objects"`
}

type backupManifestItem struct {
	Key    string `json:"key"`
	Size   int64  `json:"sizeBytes"`
	SHA256 string `json:"sha256"`
}

func CreatePostgresBackupDownload(ctx context.Context, input CreatePostgresBackupDownloadInput) (*CreatePostgresBackupDownloadPayload, error) {
	if err := iam.CheckCoordinates(ctx, PermissionBackupsDownload, input.TeamSlug, input.EnvironmentName, input.Name, nil); err != nil {
		return nil, err
	}
	if err := validateBackupTarget(input.TeamSlug, input.EnvironmentName, input.Name); err != nil {
		return nil, err
	}
	store := fromContext(ctx).backupArchiveStore
	if store == nil {
		return nil, apierror.Errorf("Backup download is not configured in this environment.")
	}

	c, err := postgresBackupClient(ctx, input.TeamSlug, input.EnvironmentName)
	if err != nil {
		return nil, err
	}
	raw, err := c.Get(ctx, input.Name, metav1.GetOptions{})
	if k8serrors.IsNotFound(err) {
		return nil, apierror.Errorf("Standalone backup %q not found in this team and environment.", input.Name)
	}
	if err != nil {
		return nil, err
	}
	backup, err := kubernetes.ToConcrete[naisv1.PostgresBackup](raw)
	if err != nil {
		return nil, err
	}
	if backup.UID == "" || !backup.DeletionTimestamp.IsZero() || backup.Status == nil || backup.Status.Phase != naisv1.PostgresBackupPhaseCompleted {
		return nil, apierror.Errorf("Standalone backup %q is not completed or is being deleted.", input.Name)
	}
	if backup.Status.ExpiresAt != nil && !time.Now().Before(backup.Status.ExpiresAt.Time) {
		return nil, apierror.Errorf("Standalone backup %q has expired.", input.Name)
	}
	if backup.Status.Location == nil || backup.Status.Location.BucketName == "" || backup.Status.Location.Prefix == "" {
		return nil, apierror.Errorf("Standalone backup %q has incomplete archive metadata.", input.Name)
	}
	// pgrator always stores a backup under a prefix named after the backup.
	if strings.Trim(backup.Status.Location.Prefix, "/") != backup.Name {
		return nil, apierror.Errorf("Standalone backup %q has an unexpected archive location.", input.Name)
	}

	identity := BackupArchiveIdentity{
		BackupName: backup.Name,
		SourceUID:  backup.Status.SourceUID,
		ServerName: backup.Status.ServerName,
		BackupID:   backup.Status.BackupID,
	}
	expiresAt, files, err := store.CreateDownloadFiles(ctx, backup.Status.Location.BucketName, backup.Status.Location.Prefix, identity, backupDownloadURLTTL)
	if err != nil {
		return nil, err
	}
	logData := &PostgresBackupDownloadCreatedActivityLogEntryData{FileCount: len(files), ExpiresAt: expiresAt}
	if err := logPostgresBackupChange(ctx, activityLogEntryActionDownloadCreated, input.TeamSlug, input.EnvironmentName, input.Name, logData); err != nil {
		return nil, err
	}
	model, err := toPostgresBackup(raw, input.EnvironmentName)
	if err != nil {
		return nil, err
	}
	return &CreatePostgresBackupDownloadPayload{
		Backup:    model,
		ExpiresAt: expiresAt,
		Files:     files,
	}, nil
}

type objectURLSignerFunc func(ctx context.Context, bucket, objectKey string, expiresAt time.Time) (string, error)

func buildBackupDownloadFiles(
	ctx context.Context,
	bucket, prefix string,
	manifestBytes []byte,
	identity BackupArchiveIdentity,
	expiresAt time.Time,
	signURL objectURLSignerFunc,
) ([]*PostgresBackupDownloadFile, error) {
	cleanBucket := strings.TrimSpace(bucket)
	if cleanBucket == "" || strings.Contains(cleanBucket, "/") {
		return nil, fmt.Errorf("invalid backup bucket name")
	}
	cleanPrefix, err := validateRelativeObjectPath(strings.Trim(prefix, "/"))
	if err != nil {
		return nil, fmt.Errorf("invalid backup prefix: %w", err)
	}

	var manifest backupManifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return nil, fmt.Errorf("parsing backup manifest: %w", err)
	}
	if manifest.SchemaVersion != backupManifestSchemaV1 {
		return nil, fmt.Errorf("unsupported backup manifest schema version %d", manifest.SchemaVersion)
	}
	if manifest.BackupName != identity.BackupName || manifest.SourceUID != identity.SourceUID ||
		manifest.ServerName != identity.ServerName || manifest.BackupID != identity.BackupID {
		return nil, fmt.Errorf("backup manifest does not belong to backup %q", identity.BackupName)
	}
	if len(manifest.Objects) == 0 {
		return nil, fmt.Errorf("backup manifest contains no archive objects")
	}
	if len(manifest.Objects) > maxBackupManifestObjects {
		return nil, fmt.Errorf("backup manifest lists %d objects, maximum is %d", len(manifest.Objects), maxBackupManifestObjects)
	}

	seen := make(map[string]struct{}, len(manifest.Objects)+1)
	items := make([]backupManifestItem, 0, len(manifest.Objects)+1)
	for _, item := range manifest.Objects {
		relKey, err := validateRelativeObjectPath(item.Key)
		if err != nil {
			return nil, fmt.Errorf("invalid object key in backup manifest: %w", err)
		}
		if relKey == backupManifestFileName {
			return nil, fmt.Errorf("backup manifest must not list %s inside objects", backupManifestFileName)
		}
		if _, duplicate := seen[relKey]; duplicate {
			return nil, fmt.Errorf("duplicate object key %q in backup manifest", relKey)
		}
		if item.Size < 0 {
			return nil, fmt.Errorf("negative object size for %q in backup manifest", relKey)
		}
		digest, err := normalizeSHA256Hex(item.SHA256)
		if err != nil {
			return nil, fmt.Errorf("invalid sha256 for %q in backup manifest: %w", relKey, err)
		}
		seen[relKey] = struct{}{}
		items = append(items, backupManifestItem{
			Key:    relKey,
			Size:   item.Size,
			SHA256: digest,
		})
	}

	manifestDigest := sha256.Sum256(manifestBytes)
	items = append(items, backupManifestItem{
		Key:    backupManifestFileName,
		Size:   int64(len(manifestBytes)),
		SHA256: hex.EncodeToString(manifestDigest[:]),
	})

	files := make([]*PostgresBackupDownloadFile, len(items))
	g, signCtx := errgroup.WithContext(ctx)
	g.SetLimit(maxConcurrentURLSigns)
	for i, item := range items {
		g.Go(func() error {
			// Stop scheduling IAM signing calls once the request is canceled or
			// another signature has failed.
			if err := signCtx.Err(); err != nil {
				return err
			}
			signed, err := signURL(signCtx, cleanBucket, cleanPrefix+"/"+item.Key, expiresAt)
			if err != nil {
				return err
			}
			files[i] = &PostgresBackupDownloadFile{
				Key:       item.Key,
				URL:       signed,
				SizeBytes: item.Size,
				SHA256:    item.SHA256,
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	return files, nil
}

func validateRelativeObjectPath(raw string) (string, error) {
	if raw == "" || strings.HasPrefix(raw, "/") || strings.HasSuffix(raw, "/") || strings.Contains(raw, "\\") {
		return "", fmt.Errorf("path %q must be a non-empty relative path", raw)
	}
	for seg := range strings.SplitSeq(raw, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("path %q contains disallowed segment %q", raw, seg)
		}
	}
	cleaned := path.Clean(raw)
	if cleaned != raw {
		return "", fmt.Errorf("path %q is not clean", raw)
	}
	return cleaned, nil
}

func normalizeSHA256Hex(raw string) (string, error) {
	lower := strings.ToLower(strings.TrimSpace(raw))
	if len(lower) != sha256.Size*2 {
		return "", fmt.Errorf("expected %d hex characters, got %d", sha256.Size*2, len(lower))
	}
	if _, err := hex.DecodeString(lower); err != nil {
		return "", err
	}
	return lower, nil
}

type gcsBackupArchiveStore struct {
	storage             *storage.Client
	serviceAccountEmail string
}

func NewGCSBackupArchiveStore(ctx context.Context, serviceAccountEmail string) (BackupArchiveStore, error) {
	email := strings.TrimSpace(serviceAccountEmail)
	if email == "" {
		return nil, fmt.Errorf("google service account email is required for backup downloads")
	}
	storageClient, err := storage.NewClient(ctx)
	if err != nil {
		return nil, fmt.Errorf("creating GCS client for backup downloads: %w", err)
	}
	return &gcsBackupArchiveStore{
		storage:             storageClient,
		serviceAccountEmail: email,
	}, nil
}

func (s *gcsBackupArchiveStore) CreateDownloadFiles(ctx context.Context, bucket, prefix string, identity BackupArchiveIdentity, ttl time.Duration) (time.Time, []*PostgresBackupDownloadFile, error) {
	cleanPrefix, err := validateRelativeObjectPath(strings.Trim(prefix, "/"))
	if err != nil {
		return time.Time{}, nil, fmt.Errorf("invalid backup archive prefix: %w", err)
	}
	rc, err := s.storage.Bucket(bucket).Object(cleanPrefix + "/" + backupManifestFileName).NewReader(ctx)
	if errors.Is(err, storage.ErrObjectNotExist) {
		return time.Time{}, nil, apierror.Errorf("Backup archive manifest is not available in object storage.")
	}
	if err != nil {
		return time.Time{}, nil, fmt.Errorf("opening backup manifest: %w", err)
	}
	manifestBytes, readErr := io.ReadAll(io.LimitReader(rc, maxBackupManifestBytes+1))
	closeErr := rc.Close()
	if readErr != nil {
		return time.Time{}, nil, fmt.Errorf("reading backup manifest: %w", readErr)
	}
	if closeErr != nil {
		return time.Time{}, nil, fmt.Errorf("closing backup manifest reader: %w", closeErr)
	}
	if len(manifestBytes) > maxBackupManifestBytes {
		return time.Time{}, nil, fmt.Errorf("backup manifest exceeds maximum size (%d bytes)", maxBackupManifestBytes)
	}

	expiresAt := time.Now().UTC().Add(ttl).Truncate(time.Second)
	files, err := buildBackupDownloadFiles(ctx, bucket, cleanPrefix, manifestBytes, identity, expiresAt, func(_ context.Context, bkt, objectKey string, exp time.Time) (string, error) {
		// BucketHandle.SignedURL signs through IAM signBlob without a context,
		// so cancellation is not propagated. A backup has at most a few hundred
		// files, which keeps uncancellable signing short.
		return s.storage.Bucket(bkt).SignedURL(objectKey, &storage.SignedURLOptions{
			Scheme:         storage.SigningSchemeV4,
			Method:         http.MethodGet,
			GoogleAccessID: s.serviceAccountEmail,
			Expires:        exp,
		})
	})
	if err != nil {
		return time.Time{}, nil, err
	}
	return expiresAt, files, nil
}

type fakeBackupArchiveStore struct{}

func NewFakeBackupArchiveStore() BackupArchiveStore {
	return &fakeBackupArchiveStore{}
}

func (f *fakeBackupArchiveStore) CreateDownloadFiles(ctx context.Context, bucket, prefix string, identity BackupArchiveIdentity, ttl time.Duration) (time.Time, []*PostgresBackupDownloadFile, error) {
	manifest, err := json.Marshal(backupManifest{
		SchemaVersion: backupManifestSchemaV1,
		BackupName:    identity.BackupName,
		SourceUID:     identity.SourceUID,
		ServerName:    identity.ServerName,
		BackupID:      identity.BackupID,
		Objects: []backupManifestItem{
			{
				Key:    "server/base/20261125T100000/backup.info",
				Size:   1024,
				SHA256: strings.Repeat("a", 64),
			},
			{
				Key:    "server/base/20261125T100000/data.tar.gz",
				Size:   5368700000,
				SHA256: strings.Repeat("b", 64),
			},
			{
				Key:    "server/wals/0000000100000000/000000010000000000000001.gz",
				Size:   8096,
				SHA256: strings.Repeat("c", 64),
			},
		},
	})
	if err != nil {
		return time.Time{}, nil, err
	}
	expiresAt := time.Now().UTC().Add(ttl).Truncate(time.Second)
	files, err := buildBackupDownloadFiles(ctx, bucket, prefix, manifest, identity, expiresAt, func(_ context.Context, bkt, objectKey string, exp time.Time) (string, error) {
		escaped := strings.Split(objectKey, "/")
		for i, part := range escaped {
			escaped[i] = url.PathEscape(part)
		}
		return fmt.Sprintf(
			"https://storage.googleapis.com/%s/%s?X-Goog-Algorithm=GOOG4-RSA-SHA256&X-Goog-Date=%s",
			url.PathEscape(bkt),
			strings.Join(escaped, "/"),
			exp.UTC().Format("20060102T150405Z"),
		), nil
	})
	if err != nil {
		return time.Time{}, nil, err
	}
	return expiresAt, files, nil
}

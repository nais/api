package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

var testBackupIdentity = BackupArchiveIdentity{
	BackupName: "orders-backup",
	SourceUID:  "source-uid",
	ServerName: "pg-orders-main",
	BackupID:   "20261125T100000",
}

func TestBuildBackupDownloadFiles(t *testing.T) {
	manifestBytes, err := json.Marshal(backupManifest{
		SchemaVersion: 1,
		BackupName:    testBackupIdentity.BackupName,
		SourceUID:     testBackupIdentity.SourceUID,
		ServerName:    testBackupIdentity.ServerName,
		BackupID:      testBackupIdentity.BackupID,
		Objects: []backupManifestItem{
			{
				Key:    "pg-orders-main/base/20261125T100000/backup.info",
				Size:   512,
				SHA256: strings.ToUpper(strings.Repeat("ab", 32)),
			},
			{
				Key:    "pg-orders-main/base/20261125T100000/data.tar.gz",
				Size:   6 << 30,
				SHA256: strings.Repeat("cd", 32),
			},
			{
				Key:    "pg-orders-main/wals/0000000100000000/000000010000000000000001.gz",
				Size:   16384,
				SHA256: strings.Repeat("ef", 32),
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	manifestSum := sha256.Sum256(manifestBytes)
	expires := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)

	got, err := buildBackupDownloadFiles(
		t.Context(),
		"nais-dr-bucket",
		"/orders-backup/",
		manifestBytes,
		testBackupIdentity,
		expires,
		func(_ context.Context, bucket, objectKey string, exp time.Time) (string, error) {
			return fmt.Sprintf("https://storage.googleapis.com/%s/%s?exp=%d", bucket, objectKey, exp.Unix()), nil
		},
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	want := []*PostgresBackupDownloadFile{
		{
			Key:       "pg-orders-main/base/20261125T100000/backup.info",
			URL:       fmt.Sprintf("https://storage.googleapis.com/nais-dr-bucket/orders-backup/pg-orders-main/base/20261125T100000/backup.info?exp=%d", expires.Unix()),
			SizeBytes: 512,
			SHA256:    strings.Repeat("ab", 32),
		},
		{
			Key:       "pg-orders-main/base/20261125T100000/data.tar.gz",
			URL:       fmt.Sprintf("https://storage.googleapis.com/nais-dr-bucket/orders-backup/pg-orders-main/base/20261125T100000/data.tar.gz?exp=%d", expires.Unix()),
			SizeBytes: 6 << 30,
			SHA256:    strings.Repeat("cd", 32),
		},
		{
			Key:       "pg-orders-main/wals/0000000100000000/000000010000000000000001.gz",
			URL:       fmt.Sprintf("https://storage.googleapis.com/nais-dr-bucket/orders-backup/pg-orders-main/wals/0000000100000000/000000010000000000000001.gz?exp=%d", expires.Unix()),
			SizeBytes: 16384,
			SHA256:    strings.Repeat("ef", 32),
		},
		{
			Key:       "nais-backup.json",
			URL:       fmt.Sprintf("https://storage.googleapis.com/nais-dr-bucket/orders-backup/nais-backup.json?exp=%d", expires.Unix()),
			SizeBytes: int64(len(manifestBytes)),
			SHA256:    hex.EncodeToString(manifestSum[:]),
		},
	}

	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("download files (-want +got):\n%s", diff)
	}
}

func TestBuildBackupDownloadFilesRejectsInvalidInput(t *testing.T) {
	validDigest := strings.Repeat("a", 64)
	expires := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	nopSign := func(_ context.Context, bucket, objectKey string, _ time.Time) (string, error) {
		return "https://storage.googleapis.com/" + bucket + "/" + objectKey, nil
	}

	validManifest := func(objects []backupManifestItem) backupManifest {
		return backupManifest{
			SchemaVersion: 1,
			BackupName:    testBackupIdentity.BackupName,
			SourceUID:     testBackupIdentity.SourceUID,
			ServerName:    testBackupIdentity.ServerName,
			BackupID:      testBackupIdentity.BackupID,
			Objects:       objects,
		}
	}
	validObjects := []backupManifestItem{{Key: "base/file", Size: 1, SHA256: validDigest}}
	tooManyObjects := make([]backupManifestItem, maxBackupManifestObjects+1)
	for i := range tooManyObjects {
		tooManyObjects[i] = backupManifestItem{Key: fmt.Sprintf("wals/%08d", i), Size: 1, SHA256: validDigest}
	}

	for _, tc := range []struct {
		name     string
		bucket   string
		prefix   string
		objects  []backupManifestItem
		manifest func(m *backupManifest)
	}{
		{
			name:     "unsupported schema version",
			bucket:   "bucket",
			prefix:   "backup",
			objects:  validObjects,
			manifest: func(m *backupManifest) { m.SchemaVersion = 2 },
		},
		{
			name:     "manifest for another backup",
			bucket:   "bucket",
			prefix:   "backup",
			objects:  validObjects,
			manifest: func(m *backupManifest) { m.BackupName = "other-backup" },
		},
		{
			name:     "manifest from another source database",
			bucket:   "bucket",
			prefix:   "backup",
			objects:  validObjects,
			manifest: func(m *backupManifest) { m.SourceUID = "other-uid" },
		},
		{
			name:     "manifest with another server name",
			bucket:   "bucket",
			prefix:   "backup",
			objects:  validObjects,
			manifest: func(m *backupManifest) { m.ServerName = "pg-other-main" },
		},
		{
			name:     "manifest with another backup ID",
			bucket:   "bucket",
			prefix:   "backup",
			objects:  validObjects,
			manifest: func(m *backupManifest) { m.BackupID = "20261126T100000" },
		},
		{
			name:    "too many objects",
			bucket:  "bucket",
			prefix:  "backup",
			objects: tooManyObjects,
		},
		{
			name:    "invalid bucket",
			bucket:  "bad/bucket",
			prefix:  "backup",
			objects: []backupManifestItem{{Key: "base/file", Size: 1, SHA256: validDigest}},
		},
		{
			name:    "path traversal in prefix",
			bucket:  "bucket",
			prefix:  "../other-backup",
			objects: []backupManifestItem{{Key: "base/file", Size: 1, SHA256: validDigest}},
		},
		{
			name:    "path traversal in object key",
			bucket:  "bucket",
			prefix:  "backup",
			objects: []backupManifestItem{{Key: "../other-backup/data.tar.gz", Size: 1, SHA256: validDigest}},
		},
		{
			name:    "leading slash in object key",
			bucket:  "bucket",
			prefix:  "backup",
			objects: []backupManifestItem{{Key: "/etc/passwd", Size: 1, SHA256: validDigest}},
		},
		{
			name:    "backslash in object key",
			bucket:  "bucket",
			prefix:  "backup",
			objects: []backupManifestItem{{Key: `base\file`, Size: 1, SHA256: validDigest}},
		},
		{
			name:    "manifest listed inside objects",
			bucket:  "bucket",
			prefix:  "backup",
			objects: []backupManifestItem{{Key: "nais-backup.json", Size: 1, SHA256: validDigest}},
		},
		{
			name:   "duplicate object key",
			bucket: "bucket",
			prefix: "backup",
			objects: []backupManifestItem{
				{Key: "base/file", Size: 1, SHA256: validDigest},
				{Key: "base/file", Size: 1, SHA256: validDigest},
			},
		},
		{
			name:    "negative size",
			bucket:  "bucket",
			prefix:  "backup",
			objects: []backupManifestItem{{Key: "base/file", Size: -1, SHA256: validDigest}},
		},
		{
			name:    "invalid sha256",
			bucket:  "bucket",
			prefix:  "backup",
			objects: []backupManifestItem{{Key: "base/file", Size: 1, SHA256: "not-hex"}},
		},
		{
			name:    "empty objects",
			bucket:  "bucket",
			prefix:  "backup",
			objects: nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manifest := validManifest(tc.objects)
			if tc.manifest != nil {
				tc.manifest(&manifest)
			}
			raw, err := json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := buildBackupDownloadFiles(t.Context(), tc.bucket, tc.prefix, raw, testBackupIdentity, expires, nopSign); err == nil {
				t.Fatal("expected validation error, got nil")
			}
		})
	}
}

func TestBuildBackupDownloadFilesStopsSigningAfterFailure(t *testing.T) {
	objects := make([]backupManifestItem, 100)
	for i := range objects {
		objects[i] = backupManifestItem{Key: fmt.Sprintf("wals/%08d", i), Size: 1, SHA256: strings.Repeat("a", 64)}
	}
	raw, err := json.Marshal(backupManifest{
		SchemaVersion: 1,
		BackupName:    testBackupIdentity.BackupName,
		SourceUID:     testBackupIdentity.SourceUID,
		ServerName:    testBackupIdentity.ServerName,
		BackupID:      testBackupIdentity.BackupID,
		Objects:       objects,
	})
	if err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	_, err = buildBackupDownloadFiles(t.Context(), "bucket", "backup", raw, testBackupIdentity, time.Now(), func(context.Context, string, string, time.Time) (string, error) {
		calls.Add(1)
		return "", fmt.Errorf("signBlob denied")
	})
	if err == nil {
		t.Fatal("expected signing error, got nil")
	}
	if got := calls.Load(); got > maxConcurrentURLSigns {
		t.Errorf("signer called %d times after the first failure, want at most %d", got, maxConcurrentURLSigns)
	}
}

func TestNewGCSBackupArchiveStoreRequiresServiceAccountEmail(t *testing.T) {
	if _, err := NewGCSBackupArchiveStore(t.Context(), "   "); err == nil {
		t.Fatal("expected error when serviceAccountEmail is empty, got nil")
	}
}

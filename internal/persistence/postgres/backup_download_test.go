package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

func TestBuildBackupDownloadFiles(t *testing.T) {
	manifestBytes, err := json.Marshal(backupManifest{
		SchemaVersion: 1,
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

	for _, tc := range []struct {
		name    string
		bucket  string
		prefix  string
		objects []backupManifestItem
	}{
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
			raw, err := json.Marshal(backupManifest{SchemaVersion: 1, Objects: tc.objects})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := buildBackupDownloadFiles(t.Context(), tc.bucket, tc.prefix, raw, expires, nopSign); err == nil {
				t.Fatal("expected validation error, got nil")
			}
		})
	}
}

func TestParseCredentialsIdentity(t *testing.T) {
	for _, tc := range []struct {
		name     string
		json     string
		wantID   string
		wantPriv string
	}{
		{
			name:     "service account key",
			json:     `{"type":"service_account","client_email":"nais-api@mgmt.iam.gserviceaccount.com","private_key":"PEM"}`,
			wantID:   "nais-api@mgmt.iam.gserviceaccount.com",
			wantPriv: "PEM",
		},
		{
			name:   "workload identity external account",
			json:   `{"type":"external_account","service_account_impersonation_url":"https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/nais-api@mgmt.iam.gserviceaccount.com:generateAccessToken"}`,
			wantID: "nais-api@mgmt.iam.gserviceaccount.com",
		},
		{
			name: "authorized user unsupported",
			json: `{"type":"authorized_user"}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gotID, gotPriv := parseCredentialsIdentity([]byte(tc.json))
			if gotID != tc.wantID || string(gotPriv) != tc.wantPriv {
				t.Errorf("parseCredentialsIdentity() = (%q, %q), want (%q, %q)", gotID, string(gotPriv), tc.wantID, tc.wantPriv)
			}
		})
	}
}

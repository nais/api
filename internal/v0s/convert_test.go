package v0s

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	protoapi "github.com/nais/v0s/api/v0s/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestCoverageFailureDetails(t *testing.T) {
	retryAt := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	image := func(status protoapi.ImageStatus, reason protoapi.ImageFailureReason, nextFetchAt *timestamppb.Timestamp) *protoapi.Workload {
		return &protoapi.Workload{Image: &protoapi.Image{
			Name: "registry.example/api", Digest: "sha256:abc", Status: status,
			Error: "failed", FailureReason: reason, NextFetchAt: nextFetchAt,
		}}
	}
	unresolved := func(reason protoapi.ResolveFailureReason, message string) *protoapi.Workload {
		return &protoapi.Workload{ResolveError: message, ResolveFailureReason: reason}
	}
	imageCoverage := func(status VulnerabilityCoverageStatus, reason *VulnerabilityCoverageFailureReason, nextFetchAt *time.Time) *VulnerabilityCoverage {
		return &VulnerabilityCoverage{
			Status: status, ImageName: new("registry.example/api"), ImageDigest: new("sha256:abc"),
			Error: new("failed"), FailureReason: reason, NextFetchAt: nextFetchAt,
		}
	}

	tests := []struct {
		name  string
		input *protoapi.Workload
		want  *VulnerabilityCoverage
	}{
		{
			name:  "invalid reference",
			input: unresolved(protoapi.ResolveFailureReason_RESOLVE_FAILURE_REASON_INVALID_REFERENCE, "bad reference"),
			want:  &VulnerabilityCoverage{Status: VulnerabilityCoverageStatusUnresolvedImage, Error: new("bad reference"), FailureReason: new(failureInvalidReference)},
		},
		{
			name:  "lookup timeout",
			input: unresolved(protoapi.ResolveFailureReason_RESOLVE_FAILURE_REASON_LOOKUP_TIMEOUT, "deadline exceeded"),
			want:  &VulnerabilityCoverage{Status: VulnerabilityCoverageStatusUnresolvedImage, Error: new("deadline exceeded"), FailureReason: new(failureLookupTimeout)},
		},
		{
			name:  "lookup failed without message",
			input: unresolved(protoapi.ResolveFailureReason_RESOLVE_FAILURE_REASON_LOOKUP_FAILED, ""),
			want:  &VulnerabilityCoverage{Status: VulnerabilityCoverageStatusUnresolvedImage, FailureReason: new(failureLookupFailed)},
		},
		{
			name:  "legacy resolve error",
			input: unresolved(protoapi.ResolveFailureReason_RESOLVE_FAILURE_REASON_UNSPECIFIED, "cannot resolve"),
			want:  &VulnerabilityCoverage{Status: VulnerabilityCoverageStatusUnresolvedImage, Error: new("cannot resolve")},
		},
		{
			name:  "not resolved yet",
			input: unresolved(protoapi.ResolveFailureReason_RESOLVE_FAILURE_REASON_UNSPECIFIED, ""),
			want:  &VulnerabilityCoverage{Status: VulnerabilityCoverageStatusPending},
		},
		{
			name:  "sbom fetch timeout",
			input: image(protoapi.ImageStatus_IMAGE_STATUS_FAILED, protoapi.ImageFailureReason_IMAGE_FAILURE_REASON_SBOM_FETCH_TIMEOUT, timestamppb.New(retryAt)),
			want:  imageCoverage(VulnerabilityCoverageStatusFailed, new(failureSBOMFetchTimeout), new(retryAt)),
		},
		{
			name:  "sbom fetch failed",
			input: image(protoapi.ImageStatus_IMAGE_STATUS_FAILED, protoapi.ImageFailureReason_IMAGE_FAILURE_REASON_SBOM_FETCH_FAILED, timestamppb.New(retryAt)),
			want:  imageCoverage(VulnerabilityCoverageStatusFailed, new(failureSBOMFetchFailed), new(retryAt)),
		},
		{
			name:  "scan failed",
			input: image(protoapi.ImageStatus_IMAGE_STATUS_SCANNED, protoapi.ImageFailureReason_IMAGE_FAILURE_REASON_SCAN_FAILED, nil),
			want:  imageCoverage(VulnerabilityCoverageStatusScanned, new(failureScanFailed), nil),
		},
		{
			name:  "no sbom without reason",
			input: image(protoapi.ImageStatus_IMAGE_STATUS_NO_SBOM, protoapi.ImageFailureReason_IMAGE_FAILURE_REASON_UNSPECIFIED, timestamppb.New(retryAt)),
			want:  imageCoverage(VulnerabilityCoverageStatusNoSbom, nil, new(retryAt)),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := coverage(tt.input)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("coverage() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

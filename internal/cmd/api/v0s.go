package api

import (
	"github.com/nais/api/internal/grpc/grpcworkload"
	"github.com/nais/api/internal/kubernetes/watchers"
	"github.com/nais/api/internal/v0s"
	"github.com/sirupsen/logrus"
)

func newV0sManager(cfg *Config, watchers *watchers.Watchers, log logrus.FieldLogger) (*v0s.Manager, error) {
	if cfg.V0s.Endpoint == "" {
		if cfg.Fakes.WithFakeKubernetes {
			return v0s.NewFakeManager(
				grpcworkload.NewServer(watchers.AppWatcher, watchers.JobWatcher),
			), nil
		}
		log.Warn("V0S_ENDPOINT is not configured; vulnerability operations are unavailable and MISSING_SBOM checks are skipped")
	}
	return v0s.NewManager(cfg.V0s.Endpoint)
}

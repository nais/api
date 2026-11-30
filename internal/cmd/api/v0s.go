package api

import (
	"fmt"

	"github.com/nais/api/internal/grpc/grpcworkload"
	"github.com/nais/api/internal/kubernetes/watchers"
	"github.com/nais/api/internal/v0s"
)

func newV0sManager(cfg *Config, watchers *watchers.Watchers) (*v0s.Manager, error) {
	var manager *v0s.Manager
	var err error
	if cfg.Fakes.WithFakeKubernetes && cfg.V0s.Endpoint == "" {
		if cfg.V0s.LiveSelectionEnabled {
			return nil, fmt.Errorf("V0S_LIVE_SELECTION_ENABLED requires a real v0s endpoint; the local fake uses positional pagination")
		}
		manager = v0s.NewFakeManager(
			grpcworkload.NewServer(watchers.AppWatcher, watchers.JobWatcher),
			cfg.V0s.SuppressionsEnabled,
		)
	} else {
		manager, err = v0s.NewManager(cfg.V0s.Endpoint, cfg.V0s.SuppressionsEnabled)
		if err != nil {
			return nil, err
		}
	}
	if cfg.V0s.LiveSelectionEnabled && manager.Vulnerabilities == nil {
		return nil, fmt.Errorf("V0S_LIVE_SELECTION_ENABLED requires a configured v0s client")
	}
	manager.LiveSelectionEnabled = cfg.V0s.LiveSelectionEnabled
	return manager, nil
}

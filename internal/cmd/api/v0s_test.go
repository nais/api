package api

import (
	"strings"
	"testing"

	"github.com/nais/api/internal/kubernetes/watchers"
	"github.com/nais/api/internal/v0s/fake"
	"github.com/sirupsen/logrus"
	logrustest "github.com/sirupsen/logrus/hooks/test"
)

func TestV0sManagerLocalFallback(t *testing.T) {
	for _, tt := range []struct {
		name        string
		fakeK8s     bool
		endpoint    string
		wantFake    bool
		wantEnabled bool
		liveEnabled bool
		wantWarning bool
	}{
		{name: "local without v0s", fakeK8s: true, wantFake: true, wantEnabled: true},
		{name: "explicit endpoint overrides local fake", fakeK8s: true, endpoint: "localhost:12345", wantEnabled: true, liveEnabled: true},
		{name: "production with endpoint", endpoint: "localhost:12345", wantEnabled: true, liveEnabled: true},
		{name: "production without endpoint continues without v0s", wantWarning: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &Config{
				Fakes: Fakes{WithFakeKubernetes: tt.fakeK8s},
				V0s:   v0sConfig{Endpoint: tt.endpoint},
			}
			log, hook := logrustest.NewNullLogger()
			manager, err := newV0sManager(cfg, &watchers.Watchers{}, log)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := manager.Close(); err != nil {
					t.Error(err)
				}
			})
			if _, fakeClient := manager.Vulnerabilities.(*fake.Client); fakeClient != tt.wantFake {
				t.Errorf("fake client = %v, want %v", fakeClient, tt.wantFake)
			}
			if enabled := manager.Vulnerabilities != nil && manager.Suppressions != nil; enabled != tt.wantEnabled {
				t.Errorf("v0s enabled = %v, want %v", enabled, tt.wantEnabled)
			}
			if manager.LiveSelectionEnabled != tt.liveEnabled {
				t.Errorf("live selection = %v, want %v", manager.LiveSelectionEnabled, tt.liveEnabled)
			}
			entries := hook.AllEntries()
			if tt.wantWarning {
				if len(entries) != 1 || entries[0].Level != logrus.WarnLevel || !strings.Contains(entries[0].Message, "V0S_ENDPOINT") {
					t.Errorf("startup log = %v, want a warning about V0S_ENDPOINT", entries)
				}
			} else if len(entries) != 0 {
				t.Errorf("unexpected startup log: %v", entries)
			}
		})
	}
}

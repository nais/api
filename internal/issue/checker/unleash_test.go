package checker

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/nais/bifrost/pkg/bifrostclient"
	"github.com/sirupsen/logrus"
	"github.com/sirupsen/logrus/hooks/test"
)

func TestUnleashBuildChannelMap(t *testing.T) {
	for _, tt := range []struct {
		name         string
		channels     []bifrostclient.ReleaseChannelResponse
		wantChannels map[string]channelInfo
		wantCurrent  int
		wantWarnings int
	}{
		{
			name: "unknown and empty versions are skipped without warning",
			channels: []bifrostclient.ReleaseChannelResponse{
				{Name: "unleash-v6", CurrentVersion: "unknown"},
				{Name: "unleash-v5", CurrentVersion: ""},
				{Name: "unleash-v7", CurrentVersion: "7.1.0"},
			},
			wantChannels: map[string]channelInfo{"unleash-v7": {name: "unleash-v7", majorVersion: 7}},
			wantCurrent:  7,
		},
		{
			name: "malformed version warns",
			channels: []bifrostclient.ReleaseChannelResponse{
				{Name: "broken", CurrentVersion: "garbage"},
				{Name: "unleash-v6", CurrentVersion: "6.5.2"},
			},
			wantChannels: map[string]channelInfo{"unleash-v6": {name: "unleash-v6", majorVersion: 6}},
			wantCurrent:  6,
			wantWarnings: 1,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			log, hook := test.NewNullLogger()
			log.SetLevel(logrus.DebugLevel)

			channels, current := Unleash{Log: log}.buildChannelMap(tt.channels)

			if diff := cmp.Diff(tt.wantChannels, channels, cmp.AllowUnexported(channelInfo{})); diff != "" {
				t.Errorf("channels mismatch (-want +got):\n%s", diff)
			}
			if current != tt.wantCurrent {
				t.Errorf("current major version = %d, want %d", current, tt.wantCurrent)
			}

			warnings := 0
			for _, e := range hook.AllEntries() {
				if e.Level <= logrus.WarnLevel {
					warnings++
				}
			}
			if warnings != tt.wantWarnings {
				t.Errorf("warnings = %d, want %d", warnings, tt.wantWarnings)
			}
		})
	}
}

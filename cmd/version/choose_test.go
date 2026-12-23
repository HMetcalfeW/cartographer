package version

import (
	"runtime/debug"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestChoose(t *testing.T) {
	const (
		revision = "93aec4a0000000000000000000000000000000ff"
		when     = "2026-12-22T10:00:00Z"
		pseudo   = "v0.6.1-0.20261222100000-93aec4a00000"
	)
	var (
		unset = stamp{version: "dev", commit: "unknown", date: "unknown"}
		vcs   = []debug.BuildSetting{
			{Key: "-buildmode", Value: "exe"},
			{Key: "vcs", Value: "git"},
			{Key: "vcs.revision", Value: revision},
			{Key: "vcs.time", Value: when},
			{Key: "vcs.modified", Value: "true"},
		}
	)
	info := func(version string, settings ...debug.BuildSetting) *debug.BuildInfo {
		return &debug.BuildInfo{Main: debug.Module{Version: version}, Settings: settings}
	}

	tests := []struct {
		name string
		set  stamp
		info *debug.BuildInfo
		want stamp
	}{
		{name: "no build info", set: unset, want: unset},
		{name: "no version", set: unset, info: info(""), want: unset},
		{name: "devel", set: unset, info: info("(devel)"), want: unset},
		{
			name: "devel with VCS settings", set: unset, info: info("(devel)", vcs...),
			want: stamp{version: "dev", commit: revision, date: when},
		},
		{
			name: "a tag, as go install records it", set: unset, info: info("v0.7.0"),
			want: stamp{version: "0.7.0", commit: "unknown", date: "unknown"},
		},
		{
			name: "a tag with VCS settings", set: unset, info: info("v0.7.0", vcs...),
			want: stamp{version: "0.7.0", commit: revision, date: when},
		},
		{
			name: "a pre-release tag", set: unset, info: info("v0.7.0-rc.1"),
			want: stamp{version: "0.7.0-rc.1", commit: "unknown", date: "unknown"},
		},
		{
			name: "a pseudo-version", set: unset, info: info(pseudo, vcs...),
			want: stamp{version: pseudo[1:], commit: revision, date: when},
		},
		{
			name: "a dirty tree", set: unset, info: info(pseudo+"+dirty", vcs...),
			want: stamp{version: pseudo[1:] + "+dirty", commit: revision, date: when},
		},
		{
			name: "ldflags win",
			set:  stamp{version: "1.2.3", commit: "abc", date: "today"}, info: info("v0.7.0", vcs...),
			want: stamp{version: "1.2.3", commit: "abc", date: "today"},
		},
		{
			name: "ldflags that set the version alone",
			set:  stamp{version: "1.2.3", commit: "unknown", date: "unknown"}, info: info("v0.7.0", vcs...),
			want: stamp{version: "1.2.3", commit: "unknown", date: "unknown"},
		},
		{
			name: "ldflags that set the commit alone",
			set:  stamp{version: "dev", commit: "abc", date: "unknown"}, info: info("v0.7.0", vcs...),
			want: stamp{version: "dev", commit: "abc", date: "unknown"},
		},
		{
			name: "ldflags that set the date alone",
			set:  stamp{version: "dev", commit: "unknown", date: "today"}, info: info("v0.7.0", vcs...),
			want: stamp{version: "dev", commit: "unknown", date: "today"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, choose(tt.set, tt.info))
		})
	}
}

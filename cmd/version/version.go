package version

import (
	"fmt"
	"runtime/debug"
	"strings"

	"github.com/spf13/cobra"
)

const (
	modulePath   = "github.com/HMetcalfeW/cartographer"
	unsetVersion = "dev"
	unsetStamp   = "unknown"
	// develVersion is what Go records for a build whose version it does not know.
	develVersion = "(devel)"
)

// Build-time variables set via -ldflags.
var (
	Version = unsetVersion
	Commit  = unsetStamp
	Date    = unsetStamp
)

var (
	// readBuildInfo is a variable so that a test can say what Go recorded.
	readBuildInfo = debug.ReadBuildInfo
)

// stamp is what the version command says about a binary.
type stamp struct{ version, commit, date string }

// choose returns set, which holds what -ldflags set, or what info knows when
// they set nothing. info may be nil. That of another program, which embeds this
// package, says nothing about Cartographer.
func choose(set stamp, info *debug.BuildInfo) stamp {
	if set != (stamp{unsetVersion, unsetStamp, unsetStamp}) || info == nil || info.Main.Path != modulePath {
		return set
	}
	if v := info.Main.Version; v != "" && v != develVersion {
		// Releases print the version without the v of its tag.
		set.version = strings.TrimPrefix(v, "v")
	}
	// `go install module@version` records no VCS settings.
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			set.commit = s.Value
		case "vcs.time":
			set.date = s.Value
		}
	}
	return set
}

// NewCommand returns the version subcommand.
func NewCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "version",
		Short:   "Print the version of Cartographer",
		Example: "  cartographer version",
		RunE: func(cmd *cobra.Command, _ []string) error {
			// info is nil for a binary that records none.
			info, _ := readBuildInfo()
			s := choose(stamp{Version, Commit, Date}, info)
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "cartographer %s (commit: %s, built: %s)\n", s.version, s.commit, s.date)
			return err
		},
	}
}

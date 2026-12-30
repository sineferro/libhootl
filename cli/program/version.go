// SPDX-License-Identifier: BSD-3-Clause

package program

import (
	"io"
	"path"
	"regexp"
	"runtime/debug"
	"strings"

	"github.com/spf13/cobra"
)

var stamped string // what Main was given

// Version returns the version of this program. It is the stamp that Main was given, if there is one. Otherwise it is made from
// Go's build information: the first seven characters of the commit, with the tag before them if the commit has one, and -dirty
// after them if the source was changed. A build without a commit has the version of its module, or "unknown".
func Version() string {
	if stamped != "" {
		return stamped
	}
	info, _ := debug.ReadBuildInfo()
	return versionOf(info)
}

const inside = "inside" // the annotation that names the module of Inside

// Inside makes the version command also print the version of module, on a second line, and returns root. The module must be a
// dependency of the program.
func Inside(root *cobra.Command, module string) *cobra.Command {
	root.Annotations = map[string]string{inside: module}
	return root
}

// versionIn returns the version of a dependency as go.mod names it. A dependency that is replaced by a directory has none.
func versionIn(info *debug.BuildInfo, module string) string {
	if info == nil {
		return "unknown"
	}
	for _, m := range info.Deps {
		if m.Path != module {
			continue
		}
		if m.Replace != nil {
			m = m.Replace
		}
		if m.Version != "" && m.Version != "(devel)" {
			return m.Version
		}
	}
	return "unknown"
}

func printVersion(c *cobra.Command, _ []string) error {
	text := Version() + "\n"
	if module := c.Root().Annotations[inside]; module != "" {
		info, _ := debug.ReadBuildInfo()
		text += path.Base(module) + " " + versionIn(info, module) + "\n"
	}
	_, err := io.WriteString(c.OutOrStdout(), text)
	return err
}

// between matches the end of the version that Go makes up for a commit without a tag.
var between = regexp.MustCompile(`[-.]\d{14}-[0-9a-f]{12}$`)

func versionOf(info *debug.BuildInfo) string {
	if info == nil {
		return "unknown"
	}
	tag := strings.TrimSuffix(info.Main.Version, "+dirty")
	if tag == "(devel)" {
		tag = ""
	}
	of := map[string]string{}
	for _, s := range info.Settings {
		of[s.Key] = s.Value
	}
	commit := of["vcs.revision"]
	switch {
	case len(commit) < 7 && tag == "":
		return "unknown"
	case len(commit) < 7:
		return tag
	case tag == "" || between.MatchString(tag):
		tag = commit[:7]
	default:
		tag += "-" + commit[:7]
	}
	if of["vcs.modified"] == "true" {
		tag += "-dirty"
	}
	return tag
}

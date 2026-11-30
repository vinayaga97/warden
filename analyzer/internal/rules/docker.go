package rules

import (
	"context"
	"fmt"
	"path"
	"strings"
)

func init() {
	MustRegister(ruleFunc{
		meta: Meta{
			ID:              "docker.pinned-base-image",
			Title:           "Docker base images are pinned to a tag or digest",
			Category:        "supply-chain",
			DefaultSeverity: SeverityWarning,
			Rationale:       "`latest` (or no tag) makes builds non-reproducible: the same commit can produce a different image tomorrow, and a compromised or broken upstream push flows straight into production.",
			Remediation:     "Pin to an explicit version tag (e.g. `golang:1.24-alpine`) or, better, a digest (`image@sha256:...`) and let a bot such as Renovate/Dependabot propose bumps.",
		},
		fn: checkDockerPinned,
	})
	MustRegister(ruleFunc{
		meta: Meta{
			ID:              "docker.non-root",
			Title:           "Containers do not run as root",
			Category:        "security",
			DefaultSeverity: SeverityWarning,
			Rationale:       "A process running as root inside a container turns any code-execution bug into root on the container and widens the blast radius of a container escape.",
			Remediation:     "Add `USER <non-root-uid>` in the final stage, or use a base image that defaults to a non-root user such as `gcr.io/distroless/static:nonroot`.",
		},
		fn: checkDockerNonRoot,
	})
}

func isDockerfile(p string) bool {
	b := path.Base(p)
	return b == "Dockerfile" || b == "Containerfile" || strings.HasPrefix(b, "Dockerfile.") || strings.HasSuffix(b, ".Dockerfile")
}

type dockerFrom struct {
	line  int
	image string
	alias string
}

type dockerUser struct {
	line int
	user string
}

// parseDockerfile extracts FROM and USER instructions per stage. It is not a
// full Dockerfile parser; it handles the forms that matter for these rules.
func parseDockerfile(data []byte) (froms []dockerFrom, usersByStage [][]dockerUser) {
	for i, raw := range strings.Split(string(data), "\n") {
		ln := strings.TrimSpace(raw)
		if ln == "" || strings.HasPrefix(ln, "#") {
			continue
		}
		fields := strings.Fields(ln)
		switch strings.ToUpper(fields[0]) {
		case "FROM":
			args := fields[1:]
			for len(args) > 0 && strings.HasPrefix(args[0], "--") {
				args = args[1:]
			}
			if len(args) == 0 {
				continue
			}
			f := dockerFrom{line: i + 1, image: args[0]}
			if len(args) >= 3 && strings.EqualFold(args[1], "AS") {
				f.alias = args[2]
			}
			froms = append(froms, f)
			usersByStage = append(usersByStage, nil)
		case "USER":
			if len(froms) > 0 && len(fields) > 1 {
				usersByStage[len(froms)-1] = append(usersByStage[len(froms)-1], dockerUser{line: i + 1, user: fields[1]})
			}
		}
	}
	return froms, usersByStage
}

func checkDockerPinned(_ context.Context, in *Input) ([]Finding, error) {
	var out []Finding
	for _, f := range in.Snap.Filter(isDockerfile) {
		froms, _ := parseDockerfile(f.Data)
		aliases := map[string]bool{}
		for _, fr := range froms {
			img := fr.image
			switch {
			case aliases[strings.ToLower(img)], img == "scratch", strings.Contains(img, "$"), strings.Contains(img, "@"):
				// earlier stage, empty image, build-arg (unknowable statically), or digest-pinned
			default:
				name := img[strings.LastIndex(img, "/")+1:]
				tag := ""
				if i := strings.LastIndex(name, ":"); i >= 0 {
					tag = name[i+1:]
				}
				msg := ""
				if tag == "" {
					msg = fmt.Sprintf("Base image %q has no tag (implicitly :latest)", img)
				} else if tag == "latest" {
					msg = fmt.Sprintf("Base image %q uses the mutable :latest tag", img)
				}
				if msg != "" {
					out = append(out, Finding{RuleID: "docker.pinned-base-image", Path: f.Path, Line: fr.line, Message: msg, Snippet: lineText(f.Data, fr.line)})
				}
			}
			if fr.alias != "" {
				aliases[strings.ToLower(fr.alias)] = true
			}
		}
	}
	return out, nil
}

func checkDockerNonRoot(_ context.Context, in *Input) ([]Finding, error) {
	var out []Finding
	for _, f := range in.Snap.Filter(isDockerfile) {
		froms, users := parseDockerfile(f.Data)
		if len(froms) == 0 {
			continue
		}
		last := froms[len(froms)-1]
		stageUsers := users[len(users)-1]
		if len(stageUsers) == 0 {
			if strings.Contains(last.image, "nonroot") {
				continue // e.g. distroless :nonroot defaults to uid 65532
			}
			out = append(out, Finding{RuleID: "docker.non-root", Path: f.Path, Line: last.line,
				Message: "Final stage sets no USER, so the container runs as root", Snippet: lineText(f.Data, last.line)})
			continue
		}
		u := stageUsers[len(stageUsers)-1]
		if name := strings.SplitN(u.user, ":", 2)[0]; name == "root" || name == "0" {
			out = append(out, Finding{RuleID: "docker.non-root", Path: f.Path, Line: u.line,
				Message: "Final stage explicitly runs as root", Snippet: lineText(f.Data, u.line)})
		}
	}
	return out, nil
}

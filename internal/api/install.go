package api

import (
	"strings"

	"github.com/18cygnus/hostwatch/deploy"
	"github.com/18cygnus/hostwatch/internal/store/readmodel"
	"github.com/18cygnus/hostwatch/internal/version"
)

func snippets(publicURL, secret string, group *readmodel.Group) installView {
	script := publicURL + "/install.sh"
	out := installView{HubURL: publicURL, InstallScriptURL: script,
		OneLiner:      "curl -fsSL '" + strings.ReplaceAll(script, "'", `'\''`) + "' | sudo sh -s -- --token " + secret,
		DockerCompose: deploy.AgentCompose(publicURL, version.Version, secret)}
	if strings.HasPrefix(publicURL, "http://") {
		out.OneLiner += " --allow-insecure-http"
	}
	if group != nil {
		out.Group = &group.Name
	}
	return out
}

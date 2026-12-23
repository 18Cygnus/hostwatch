package deploy

import (
	_ "embed"
	"strings"
)

//go:embed install.sh
var installScript string

//go:embed docker/compose.agent.yaml
var agentCompose string

func InstallScript(hubURL, version string) string {
	quoted := func(s string) string { return strings.ReplaceAll(s, "'", `'\''`) }
	return fill(installScript, quoted(hubURL), quoted(version), "")
}

func AgentCompose(hubURL, version, token string) string {
	quoted := func(s string) string { return strings.NewReplacer("'", "''", "$", "$$").Replace(s) }
	return fill(agentCompose, quoted(hubURL), quoted(version), quoted(token))
}

func fill(template, hubURL, version, token string) string {
	return strings.NewReplacer("__HOSTWATCH_HUB_URL__", hubURL, "__HOSTWATCH_VERSION__", version, "__HOSTWATCH_TOKEN__", token).Replace(template)
}
